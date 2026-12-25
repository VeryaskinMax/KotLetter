package mailcore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/mattn/go-sqlite3"
)

// Run the actual snapshot queries through go-imap, including the branch that
// previously returned only "Чтение состава папки IMAP · ошибка *errors.errorString".
func TestSyncSnapshotDiagnostic(t *testing.T) {
	for _, tc := range []struct{ verb, reply, command, reason, status, code string }{
		{"EXAMINE", "NO too many connections", "EXAMINE", "limit", "", ""},
		{"ALL", "NO [UNAVAILABLE] maintenance", "UID_SEARCH_ALL", "unavailable", "NO", "UNAVAILABLE"},
		{"UNSEEN", "NO [NOPERM] rejected", "UID_SEARCH_UNSEEN", "denied", "NO", "NOPERM"},
		{"FLAGGED", "BAD rejected", "UID_SEARCH_FLAGGED", "imap_bad", "BAD", ""},
		{"UNSEEN", "NO rejected", "UID_SEARCH_UNSEEN", "imap_no", "NO", ""},
		{"ALL", "NO [PRIVATE-MAILBOX] too many connections", "UID_SEARCH_ALL", "limit", "NO", ""},
		{"EXAMINE", "NO unrecognised error", "EXAMINE", "unknown", "", ""},
	} {
		t.Run(tc.command+"_"+tc.reason, func(t *testing.T) {
			r, s, base := setup(t)
			syncOK(t, r, s, base)
			r.InboxOnly = true
			worker, remote := net.Pipe()
			defer worker.Close()
			remote.SetDeadline(time.Now().Add(4 * time.Second))
			go func() {
				defer remote.Close()
				fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1] test\r\n")
				scanner := bufio.NewScanner(remote)
				for scanner.Scan() {
					fields := strings.Fields(scanner.Text())
					if len(fields) < 2 {
						return
					}
					tag, verb := fields[0], fields[1]
					if verb == "UID" {
						verb = fields[len(fields)-1]
					}
					if verb == "FLAGGED" && strings.Contains(scanner.Text(), "UTF-8") {
						// The normal go-imap fallback must still precede the final rejection.
						fmt.Fprintf(remote, "%s NO [BADCHARSET (US-ASCII)] retry with ASCII\r\n", tag)
						continue
					}
					if verb == "FLAGGED" && !strings.Contains(scanner.Text(), "US-ASCII") {
						return
					}
					if verb == tc.verb {
						fmt.Fprintf(remote, "%s %s private-mailbox secret@example.com UID 987654\r\n", tag, tc.reply)
						scanner.Scan() // Hold the session open until the client consumes the tagged status.
						return
					}
					switch verb {
					case "EXAMINE":
						fmt.Fprintf(remote, "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] valid\r\n%s OK [READ-ONLY] ready\r\n", tag)
					case "ALL", "UNSEEN", "FLAGGED":
						fmt.Fprintf(remote, "* SEARCH 1\r\n%s OK completed\r\n", tag)
					default:
						return
					}
				}
			}()
			cl, err := client.New(worker)
			if err != nil {
				t.Fatal(err)
			}
			defer cl.Logout()
			err = s.synchronize(r, &mailbox{Client: cl}, func(progress) {})
			var op operationError
			if !errors.As(err, &op) || op.step != "Чтение состава папки IMAP" {
				t.Fatal(err)
			}
			envelope := failureResponse("sync", err)
			want := syncDiagnostic{Stage: "snapshot", Command: tc.command, Reason: tc.reason, Folder: "inbox", Attempt: 1, Status: tc.status, Code: tc.code, State: "selected", Phase: "command"}
			if tc.verb == "EXAMINE" {
				want.State = "authenticated"
			}
			got := envelope["diagnostic"].(syncDiagnostic)
			want.CommandMs = got.CommandMs
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			raw, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"private-mailbox", "PRIVATE-MAILBOX", "secret@example.com", "987654", "errors.errorString", tc.reply} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatal("server response leaked")
				}
			}
		})
	}
}

func TestDiagnosticRetryAndPrivacy(t *testing.T) {
	attempts := 0
	var events []progress
	_, err := syncLogin(func() (*mailbox, error) {
		attempts++
		return nil, loginFailure(interruptedLogin, os.ErrDeadlineExceeded, "connect", "CONNECT")
	}, func(p progress) { events = append(events, p) }, func(time.Duration) {})
	if !errors.Is(err, interruptedLogin) || attempts != 3 || len(events) != 2 {
		t.Fatal(err, attempts, events)
	}
	for i, p := range events {
		if p.Diagnostic == nil || p.Diagnostic.Attempt != i+1 || p.Diagnostic.Reason != "timeout" || p.Status == "" {
			t.Fatal(p)
		}
		envelope := progressResponse(p)
		if envelope["progress"] == nil || envelope["diagnostic"] == nil {
			t.Fatal(envelope)
		}
	}
	e := atStage(io.ErrUnexpectedEOF, "snapshot", "EXAMINE", "private folder", nil)
	if !transient(e) {
		t.Fatal("original retry condition lost")
	}
	d := detailFor(e)
	if d.Folder != "custom" || d.Reason != "disconnected" {
		t.Fatal(d)
	}
	if _, ok := progressResponse(progress{Diagnostic: &d})["progress"]; ok {
		t.Fatal("empty progress would reset counters")
	}
	if _, ok := failureResponse("smtp", e)["diagnostic"]; ok {
		t.Fatal("unexpected diagnostic for SMTP")
	}
	if detailFor(sqlite3.Error{Code: sqlite3.ErrBusy}).Reason != "sqlite" {
		t.Fatal("sqlite error not identified")
	}
}

// Exercise both dispatch paths with a rejected local endpoint. The address
// must be rejected before dialing or waiting for the first retry.
func TestWorkerFailureDiagnostic(t *testing.T) {
	for _, action := range []string{"sync", "watchInbox"} {
		t.Run(action, func(t *testing.T) {
			r, _, _ := setup(t)
			r.Action = action
			r.Inbox = &inboxCursor{Valid: 1}
			r.Endpoint = endpoint{Host: "private@example.invalid", Port: 993, Security: "TLS"}
			_, err := run(r, func(progress) { t.Fatal("unexpected progress or retry") })
			if !errors.Is(err, connectionError) {
				t.Fatalf("expected local connection error, got %v", err)
			}
			raw, e := json.Marshal(failureResponse(r.Action, err))
			if e != nil {
				t.Fatal(e)
			}
			var event struct {
				Error      string         `json:"error"`
				Diagnostic syncDiagnostic `json:"diagnostic"`
			}
			if e = json.Unmarshal(raw, &event); e != nil {
				t.Fatal(e)
			}
			want := syncDiagnostic{Stage: "connect", Command: "CONNECT", Reason: "connection", Attempt: 1}
			if event.Error != string(connectionError) || event.Diagnostic != want || strings.Contains(string(raw), "private") {
				t.Fatal("wrong worker failure envelope")
			}
		})
	}
}

// A real go-imap reader over a local pipe. The connection is never writable
// at the IMAP level. A retry must re-open the folder before any new SEARCH.
func snapshotPeer(t *testing.T, valid int, outcome string) *mailbox {
	t.Helper()
	local, remote := net.Pipe()
	t.Cleanup(func() { local.Close(); remote.Close() })
	remote.SetDeadline(time.Now().Add(4 * time.Second))
	go func() {
		defer remote.Close()
		fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1] test\r\n")
		scanner := bufio.NewScanner(remote)
		examined := false
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 2 {
				return
			}
			tag := fields[0]
			if fields[1] == "EXAMINE" && outcome == "hang" {
				// The peer accepts this command, but never sends the response.
				scanner.Scan()
				return
			}
			switch fields[1] {
			case "EXAMINE":
				if len(fields) != 3 || strings.Trim(fields[2], "\"") != "INBOX" {
					return
				}
				examined = true
				fmt.Fprintf(remote, "* 1 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n%s OK [READ-ONLY] ready\r\n", valid, tag)
			case "UID":
				if !examined {
					return
				}
				if fields[2] == "FETCH" {
					switch outcome {
					case "partial":
						fmt.Fprintf(remote, "* 1 FETCH (UID 1)\r\n%s OK done\r\n", tag)
					case "unsupported":
						fmt.Fprintf(remote, "%s BAD unsupported\r\n", tag)
					case "eof":
						return
					default:
						fmt.Fprintf(remote, "* 1 FETCH (UID 1 FLAGS (\\Seen \\Flagged))\r\n%s OK done\r\n", tag)
					}
					continue
				}
				switch fields[len(fields)-1] {
				case "ALL":
					fmt.Fprintf(remote, "* SEARCH 1\r\n%s OK done\r\n", tag)
				case "UNSEEN":
					if outcome == "ok" {
						fmt.Fprintf(remote, "* SEARCH\r\n%s OK done\r\n", tag)
					} else {
						fmt.Fprintf(remote, "* SEARCH 1\r\n%s OK done\r\n", tag)
					}
				case "FLAGGED":
					switch outcome {
					case "eof":
						return
					case "bye":
						fmt.Fprint(remote, "* BYE server closed private@example.test\r\n")
						return
					case "expired":
						fmt.Fprintf(remote, "%s NO [EXPIRED] private@example.test\r\n", tag)
					case "denied":
						fmt.Fprintf(remote, "%s NO [NOPERM] session expired\r\n", tag)
					case "ok", "partial", "unsupported":
						fmt.Fprintf(remote, "* SEARCH 1\r\n%s OK done\r\n", tag)
					}
				}
			default:
				return
			}
		}
	}()
	wire := &fetchConn{Conn: local}
	cl, err := client.New(wire)
	if err != nil {
		t.Fatal(err)
	}
	cl.Timeout = time.Second
	return &mailbox{Client: cl, wire: wire}
}

func TestSnapshotLostStateBeforeSearch(t *testing.T) {
	m := snapshotPeer(t, 1, "ok")
	if _, err := m.Select("INBOX", true); err != nil {
		t.Fatal(err)
	}
	// Model the small window between go-imap processing BYE and the reader
	// closing LoggedOut. No wire error or tagged response is available yet.
	m.SetState(imap.LogoutState, nil)
	_, err := m.snapshotSearch("INBOX", "UID_SEARCH_UNSEEN", imap.NewSearchCriteria())
	d := detailFor(err)
	if !errors.Is(err, client.ErrNoMailboxSelected) || transient(err) || !lostSnapshotSession(err, d) ||
		d.Phase != "before" || d.State != "logout" || d.Status != "" || d.Reason != "session" {
		t.Fatal(err, d)
	}
}

func TestSnapshotReopensAfterSessionLoss(t *testing.T) {
	for _, tc := range []struct {
		first, second       string
		generation, retries int
		success             bool
	}{
		{"bye", "ok", 1, 1, true}, {"expired", "ok", 1, 1, true}, {"eof", "ok", 1, 1, true},
		{"denied", "ok", 1, 0, false}, {"bye", "bye", 1, 1, false}, {"eof", "ok", 2, 1, false},
	} {
		t.Run(fmt.Sprintf("%s_%s_%d", tc.first, tc.second, tc.generation), func(t *testing.T) {
			_, s, _ := setup(t)
			m := snapshotPeer(t, 1, tc.first)
			reconnects := 0
			m.reconnect = func() (*mailbox, error) {
				reconnects++
				return snapshotPeer(t, tc.generation, tc.second), nil
			}
			var events []syncDiagnostic
			snap, err := s.syncSnapshot(m, "INBOX", checkpoint{}, func(p progress) { events = append(events, *p.Diagnostic) })
			if reconnects != tc.retries || len(events) != tc.retries || (err == nil) != tc.success {
				t.Fatalf("reconnects %d, events %+v, error %v", reconnects, events, err)
			}
			if tc.success && (snap.valid != 1 || len(snap.ids) != 1 || !snap.flagged[1] || len(snap.unread) != 0) {
				t.Fatalf("merged a partial snapshot: %+v", snap)
			}
			if tc.retries > 0 && events[0].Command != "UID_SEARCH_FLAGGED" {
				t.Fatal(events)
			}
			if tc.first == "eof" && events[0].Transport != "eof" {
				t.Fatal(events)
			}
			if tc.first == "bye" && events[0].State != "logout" {
				t.Fatal(events)
			}
			if tc.generation == 2 && detailFor(err).Reason != "invalid_response" {
				t.Fatal(err)
			}
		})
	}
}
