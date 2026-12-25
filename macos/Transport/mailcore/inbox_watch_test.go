package mailcore

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

func TestIdleRenewal(t *testing.T) {
	if idleRenewal != 2*time.Minute {
		t.Fatal(idleRenewal)
	}
	for _, host := range []string{"imap.yandex.ru", "IMAP.YANDEX.COM.", "imap.ya.ru"} {
		if !probeIdleSocket(request{Action: "watchInbox", Endpoint: endpoint{Host: host}}) || probeIdleSocket(request{Action: "sync", Endpoint: endpoint{Host: host}}) {
			t.Fatal(host)
		}
	}
	for _, host := range []string{"imap.yandex.ru.example.org", "imap.gmail.com", "imap.beget.com"} {
		if probeIdleSocket(request{Action: "watchInbox", Endpoint: endpoint{Host: host}}) {
			t.Fatal(host)
		}
	}
}

func TestIdleSocketClosure(t *testing.T) {
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	roots := x509.NewCertPool()
	roots.AddCert(sample.Certificate())
	sample.Close()
	for _, want := range []string{"tlsNotify", "tcpEOF"} {
		t.Run(want, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			go func() {
				raw, err := listener.Accept()
				if err != nil {
					return
				}
				defer raw.Close()
				raw.SetDeadline(time.Now().Add(4 * time.Second))
				server := tls.Server(raw, cfg)
				fmt.Fprint(server, "* PREAUTH [CAPABILITY IMAP4rev1 IDLE] test\r\n")
				scanner := bufio.NewScanner(server)
				for scanner.Scan() {
					fields := strings.Fields(scanner.Text())
					if len(fields) < 2 {
						return
					}
					switch fields[1] {
					case "CAPABILITY":
						fmt.Fprintf(server, "* CAPABILITY IMAP4rev1 IDLE\r\n%s OK capabilities\r\n", fields[0])
					case "EXAMINE":
						fmt.Fprintf(server, "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] valid\r\n* OK [UIDNEXT 3] next\r\n%s OK [READ-ONLY] ready\r\n", fields[0])
					case "IDLE":
						fmt.Fprint(server, "+ idling\r\n")
						if want == "tlsNotify" {
							server.Close()
						}
						return
					default:
						return
					}
				}
			}()
			r := request{Action: "watchInbox", Endpoint: endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}}
			conn, _, err := connect(r, roots)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			wire := &fetchConn{Conn: conn}
			cl, err := client.New(wire)
			if err != nil {
				t.Fatal(err)
			}
			m := &mailbox{Client: cl, wire: wire}
			var changes int
			// A replacement message arrived during the gap. The count is unchanged.
			_, err = m.watchInbox(inboxCursor{1, 2, 1}, func(p progress) {
				if p.InboxChanged {
					changes++
				}
			}, time.Second)
			if err == nil || changes != 1 {
				t.Fatalf("missed or duplicate signal on reconnect: %d, %v", changes, err)
			}
			if d := detailFor(err); d.Transport != "eof" || d.Closure != want || d.Phase != "listening" {
				t.Fatalf("unexpected closure: %+v", d)
			}
		})
	}
}

// Use the actual go-imap parser and IDLE continuation over a local connection.
// Only read-only verbs are accepted; no credentials or real mailbox are involved.
func TestInboxWatch(t *testing.T) {
	for _, tc := range []struct {
		name                string
		previous            inboxCursor
		unsupported, reject bool
	}{
		{"android changes", inboxCursor{1, 8, 2}, false, false},
		{"delivery and renewal", inboxCursor{1, 8, 2}, false, false},
		{"delivery during login", inboxCursor{1, 7, 2}, false, false},
		{"replaced inbox", inboxCursor{2, 8, 2}, false, false},
		{"no IDLE", inboxCursor{}, true, false},
		{"idle refused", inboxCursor{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker, remote := net.Pipe()
			defer worker.Close()
			remote.SetDeadline(time.Now().Add(4 * time.Second))
			done := make(chan error, 1)
			go func() {
				defer remote.Close()
				caps := "IMAP4rev1"
				if !tc.unsupported {
					caps += " IDLE"
				}
				fmt.Fprintf(remote, "* PREAUTH [CAPABILITY %s] fixture\r\n", caps)
				reader := bufio.NewScanner(remote)
				idles := 0
				for reader.Scan() {
					words := strings.Fields(reader.Text())
					if len(words) < 2 {
						done <- fmt.Errorf("unexpected line %q", reader.Text())
						return
					}
					switch strings.ToUpper(words[1]) {
					case "CAPABILITY":
						fmt.Fprintf(remote, "* CAPABILITY %s\r\n%s OK capabilities\r\n", caps, words[0])
					case "EXAMINE":
						if tc.unsupported || len(words) != 3 || strings.Trim(words[2], "\"") != "INBOX" {
							done <- fmt.Errorf("unexpected mailbox %v", words)
							return
						}
						fmt.Fprintf(remote, "* 2 EXISTS\r\n* OK [UIDVALIDITY 1] valid\r\n* OK [UIDNEXT 8] next\r\n%s OK [READ-ONLY] ready\r\n", words[0])
					case "IDLE":
						idles++
						if tc.reject {
							fmt.Fprintf(remote, "%s NO denied\r\n", words[0])
							reader.Scan() // Wait for the worker to process NO before closing.
							done <- nil
							return
						}
						fmt.Fprint(remote, "+ idling\r\n")
						if idles == 2 {
							fmt.Fprint(remote, "* 4 EXISTS\r\n* BYE test disconnect\r\n")
							done <- nil
							return
						}
						fmt.Fprint(remote, "* 2 EXISTS\r\n* 1 RECENT\r\n* 1 FETCH (FLAGS (\\Seen))\r\n* 3 EXISTS\r\n* 3 EXISTS\r\n* 2 EXPUNGE\r\n* 3 EXISTS\r\n")
						if !reader.Scan() || reader.Text() != "DONE" {
							done <- fmt.Errorf("missing DONE")
							return
						}
						fmt.Fprintf(remote, "%s OK renewed\r\n", words[0])
					default:
						done <- fmt.Errorf("unexpected command %v", words)
						return
					}
				}
				if tc.unsupported {
					done <- nil
				} else {
					done <- io.ErrUnexpectedEOF
				}
			}()
			cl, err := client.New(worker)
			if err != nil {
				t.Fatal(err)
			}
			var events []progress
			supported, err := (&mailbox{Client: cl, watchFlags: tc.name == "android changes"}).watchInbox(tc.previous, func(p progress) { events = append(events, p) }, 80*time.Millisecond)
			worker.Close()
			if e := <-done; e != nil {
				t.Fatal(e)
			}
			if tc.unsupported {
				if supported || err != nil || len(events) != 0 {
					t.Fatal(supported, err, events)
				}
				return
			}
			if err == nil {
				t.Fatal("did not detect disconnect or rejection")
			}
			if tc.reject {
				want := syncDiagnostic{Stage: "idle", Command: "IDLE", Folder: "inbox", Reason: "imap_no", Status: "NO", Attempt: 1, Phase: "handshake", State: "selected", CommandMs: detailFor(err).CommandMs}
				if got := failureResponse("watchInbox", err)["diagnostic"]; got != want {
					t.Fatalf("got %+v, want %+v", got, want)
				}
				if len(events) > 0 {
					t.Fatal("polling disabled before IDLE acknowledgement")
				}
				return
			}
			if d := detailFor(err); d.Status != "BYE" || d.Phase != "listening" || d.State != "logout" || d.Reason != "disconnected" {
				t.Fatalf("lost untagged BYE details: %+v", d)
			}
			want := []progress{{InboxReady: true, InboxChanged: tc.previous != (inboxCursor{1, 8, 2})}, {InboxChanged: true}, {InboxChanged: true}, {InboxReady: true}, {InboxChanged: true}}
			if tc.name == "android changes" {
				want = []progress{want[0], {InboxActivity: true}, want[1], {InboxActivity: true}, want[2], want[3], want[4]}
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("events %#v", events)
			}
		})
	}
}

type inboxProbe struct {
	*fixture
	snapshots []string
}

func (p *inboxProbe) folders() ([]folder, error) {
	return nil, fmt.Errorf("unexpected full catalog request")
}
func (p *inboxProbe) snapshot(name string) (snapshot, error) {
	p.snapshots = append(p.snapshots, name)
	return p.fixture.snapshot(name)
}

func TestInboxSignalFetchesOnlyNewMail(t *testing.T) {
	r, s, c := setup(t)
	r.InboxOnly = true
	// An interrupted first import always completes in full.
	syncOK(t, r, s, c)
	if count(t, s, "SELECT count(*) FROM messages") != 6 {
		t.Fatal("partial first import")
	}
	c.boxes["INBOX"].data[6] = raw(6)
	c.boxes["Filed"].data[2] = raw(8)
	c.fetches = nil
	p := &inboxProbe{fixture: c}
	r.Folder = "Filed"
	var result progress
	for i := 0; i < 2; i++ {
		if err := s.synchronize(r, p, func(v progress) { result = v }); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(p.snapshots, []string{"INBOX", "INBOX"}) || !reflect.DeepEqual(c.fetches, []string{"INBOX:6"}) {
		t.Fatal(p.snapshots, c.fetches)
	}
	if result.Inbox == nil || *result.Inbox != (inboxCursor{1, 7, 6}) || result.Loaded != 7 || result.Total != 7 {
		t.Fatal(result)
	}
	r.InboxOnly = false
	syncOK(t, r, s, c)
	if count(t, s, "SELECT count(*) FROM messages") != 8 {
		t.Fatal("scheduled sync did not catch up")
	}
}

func TestInboxSignalRespectsMappingAndRules(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.InboxOnly = true
	r.Rules = []rule{{Enabled: true, Field: "sender", Op: "equals", Value: "sender@example.test", Target: "Filed"}}
	c.boxes["INBOX"].data[6] = raw(6)
	syncOK(t, r, s, c)
	if len(c.boxes["Filed"].data) != 2 || len(c.boxes["INBOX"].data) != 5 {
		t.Fatal("new message not routed")
	}
	if _, err := s.Exec("UPDATE folders SET selected=0 WHERE remote='INBOX'"); err != nil {
		t.Fatal(err)
	}
	p := &inboxProbe{fixture: c}
	var result progress
	if err := s.synchronize(r, p, func(v progress) { result = v }); err != nil {
		t.Fatal(err)
	}
	if result.Inbox != nil || len(p.snapshots) != 0 {
		t.Fatal("unselected INBOX was monitored")
	}
}

func TestIdleClosureDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, reply, reason, status, code, transport string
	}{
		{"socket_eof", "", "disconnected", "", "", "eof"},
		{"server_limit", "* BYE [LIMIT] private@example.test\r\n", "limit", "BYE", "LIMIT", ""},
		{"server_unknown", "* BYE [PRIVATE] private@example.test\r\n", "disconnected", "BYE", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, remote := net.Pipe()
			defer local.Close()
			defer remote.Close()
			remote.SetDeadline(time.Now().Add(3 * time.Second))
			go func() {
				defer remote.Close()
				fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1 IDLE] fixture\r\n")
				scanner := bufio.NewScanner(remote)
				for scanner.Scan() {
					fields := strings.Fields(scanner.Text())
					if len(fields) < 2 {
						return
					}
					switch fields[1] {
					case "CAPABILITY":
						fmt.Fprintf(remote, "* CAPABILITY IMAP4rev1 IDLE\r\n%s OK capability\r\n", fields[0])
					case "EXAMINE":
						fmt.Fprintf(remote, "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] valid\r\n* OK [UIDNEXT 2] next\r\n%s OK [READ-ONLY] ready\r\n", fields[0])
					case "IDLE":
						fmt.Fprint(remote, "+ idling\r\n", tc.reply)
						return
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
			m := &mailbox{Client: cl, wire: wire}
			_, err = m.watchInbox(inboxCursor{1, 2, 1}, func(progress) {}, time.Second)
			if err == nil {
				t.Fatal("missing disconnect")
			}
			d := detailFor(err)
			if d.Reason != tc.reason || d.Status != tc.status || d.Code != tc.code || d.Transport != tc.transport || d.Phase != "listening" {
				t.Fatalf("unexpected diagnostics %+v", d)
			}
			if raw := fmt.Sprintf("%+v", failureResponse("watchInbox", err)); strings.Contains(strings.ToLower(raw), "private") {
				t.Fatal("leaked IMAP status details")
			}
		})
	}
}
