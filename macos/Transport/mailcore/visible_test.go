package mailcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	imapserver "github.com/emersion/go-imap/server"
)

func visibleOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVisibleInput(t *testing.T) {
	for turns, want := range []int{0, 1, 1} {
		cmd := ReadCommand(strings.NewReader("{\"action\":\"watchVisible\"}\n" + strings.Repeat("\n", turns)))
		if !cmd.Interruptible() {
			t.Fatal("not cancellable")
		}
		cmd.AwaitEOF()
		if len(cmd.req.wake) != want {
			t.Fatal(turns, len(cmd.req.wake))
		}
	}
	_, err := watchVisible(request{Root: t.TempDir(), Profile: "fixture", IDs: make([]int64, 129)}, nil)
	if err == nil {
		t.Fatal("overlong page accepted")
	}
}

// The test backend is scoped to a fresh loopback TLS listener. Only the
// clients in this test trust its certificate. There is no user configuration.
func visibleFixture(t *testing.T) (request, *store, *sql.Conn, *LiveView, *mailbox, uint32) {
	t.Helper()
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	pool := x509.NewCertPool()
	pool.AddCert(sample.Certificate())
	sample.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	visibleOK(t, err)
	backend := memory.New()
	u, err := backend.Login(nil, "username", "password")
	visibleOK(t, err)
	visibleOK(t, u.CreateMailbox("Filed"))
	box, err := u.GetMailbox("INBOX")
	visibleOK(t, err)
	visibleOK(t, box.CreateMessage(nil, time.Now(), strings.NewReader(raw(42))))
	srv := imapserver.New(backend)
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	r, s, _ := setup(t)
	r.Endpoint = endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}
	r.Secret = credential{Login: "username", Password: "password"}
	peer, err := imapLoginWithRoots(r, pool)
	visibleOK(t, err)
	t.Cleanup(func() { peer.Terminate() })
	list, err := peer.folders()
	visibleOK(t, err)
	for i := range list {
		list[i].Selected = true
	}
	visibleOK(t, s.catalog(list, true))
	visibleOK(t, s.synchronize(r, peer, func(progress) {}))
	var id int64
	var uid uint32
	visibleOK(t, s.QueryRow("SELECT id,uid FROM messages WHERE remote='INBOX' ORDER BY uid DESC LIMIT 1").Scan(&id, &uid))
	_, err = peer.Select("INBOX", false)
	visibleOK(t, err)
	r.Action = "watchVisible"
	r.IDs = []int64{id}
	r.wake = make(chan struct{}, 1)
	c, err := imapLoginWithRoots(r, pool)
	visibleOK(t, err)
	view := newLiveView(c)
	t.Cleanup(view.Close)
	second, err := openStore(r)
	visibleOK(t, err)
	t.Cleanup(func() { second.Close() })
	conn, err := second.Conn(t.Context())
	visibleOK(t, err)
	t.Cleanup(func() { conn.Close() })
	return r, s, conn, view, peer, uid
}

func TestVisibleTiming(t *testing.T) {
	for _, kind := range []string{"hint", "silent", "move", "folder"} {
		t.Run(kind, func(t *testing.T) {
			if kind != "hint" && os.Getenv("KOTLETTER_VISIBLE_TIMING") != "1" {
				t.Skip("KOTLETTER_VISIBLE_TIMING=1 to measure all foreground intervals")
			}
			t.Parallel()
			r, s, conn, view, peer, uid := visibleFixture(t)
			// First pass commits a known change. Mutate via a second IMAP
			// client immediately afterwards to measure one entire interval.
			_, err := s.Exec("UPDATE messages SET seen=1 WHERE id=?", r.IDs[0])
			visibleOK(t, err)
			set := new(imap.SeqSet)
			set.AddNum(uid)
			var cancel context.CancelFunc
			r.ctx, cancel = context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			var start time.Time
			n := 0
			full, err := followVisible(r, conn, view, func(p progress) {
				if !p.VisibleFlags {
					t.Fatal("missing flag event")
				}
				n++
				if n == 2 {
					if count(t, s, "SELECT count(*) FROM messages m JOIN importance i ON i.message=m.id WHERE m.id=? AND m.seen AND i.marked AND NOT i.dirty", r.IDs[0]) != 1 {
						t.Fatal("reported before commit")
					}
					cancel()
					return
				}
				if count(t, s, "SELECT seen FROM messages WHERE id=?", r.IDs[0]) != 0 {
					t.Fatal("first commit not visible")
				}
				start = time.Now()
				switch kind {
				case "folder":
					visibleOK(t, peer.Create("New"))
				case "move":
					// Memory IMAP advertises MOVE but lacks backend.MoveMailbox.
					// Use its isolated client's equivalent copy + remove sequence.
					visibleOK(t, peer.UidCopy(set, "Filed"))
					visibleOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil))
					visibleOK(t, peer.Expunge(nil))
				default:
					visibleOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.SeenFlag, imap.FlaggedFlag}, nil))
					if kind == "hint" {
						r.wake <- struct{}{}
					}
				}
			})
			elapsed := time.Since(start)
			if kind == "folder" || kind == "move" {
				if !full || err != nil || n != 1 {
					t.Fatal(full, err, n)
				}
				visibleOK(t, s.synchronize(r, peer, func(progress) {}))
				if kind == "move" && count(t, s, "SELECT count(*) FROM messages WHERE remote='Filed'") != 1 {
					t.Fatal("move not reconciled")
				}
				if kind == "folder" && count(t, s, "SELECT count(*) FROM folders WHERE remote='New' AND present AND NOT selected") != 1 {
					t.Fatal("new folder missing or selected automatically")
				}
				t.Logf("%s: detected %s, reconciled %s", kind, elapsed, time.Since(start))
			} else {
				if full || !errors.Is(err, context.Canceled) || n != 2 || (kind == "hint" && elapsed > 4*time.Second) {
					t.Fatal(full, err, n, elapsed)
				}
				t.Logf("%s: peer STORE to visible flags %s", kind, elapsed)
			}
		})
	}
}

func TestVisibleRevalidate(t *testing.T) {
	r, s, conn, view, peer, uid := visibleFixture(t)
	id := r.IDs[0]
	ids, _ := json.Marshal(r.IDs)
	read := func() visiblePage {
		page, err := readVisible(t.Context(), conn, r.Folder, string(ids))
		visibleOK(t, err)
		return page
	}
	check := func(page visiblePage) []visibleChange {
		changes, full, err := page.check(view, false)
		visibleOK(t, err)
		if full {
			t.Fatal("unexpected membership refresh")
		}
		return changes
	}
	apply := func(want bool) {
		page := read()
		changed, err := page.commit(t.Context(), conn, check(page))
		visibleOK(t, err)
		if changed != want {
			t.Fatal("changed", changed, "want", want)
		}
	}
	write := func(query string) {
		_, err := s.Exec(query, id)
		visibleOK(t, err)
	}
	set := new(imap.SeqSet)
	set.AddNum(uid)
	write("UPDATE messages SET seen=1 WHERE id=?")
	write("INSERT INTO seen_queue VALUES(?)")
	write("INSERT INTO importance VALUES(?,1,1)")
	apply(false) // Both server flags disagree with pending edits.
	visibleOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.SeenFlag}, nil))
	apply(true)
	if count(t, s, "SELECT count(*) FROM seen_queue") != 0 || count(t, s, "SELECT dirty FROM importance WHERE message=?", id) != 1 {
		t.Fatal("independent confirmations lost")
	}
	visibleOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.FlaggedFlag}, nil))
	apply(true)
	if count(t, s, "SELECT dirty FROM importance WHERE message=?", id) != 0 {
		t.Fatal("star never confirmed")
	}
	visibleOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.RemoveFlags, true), []interface{}{imap.SeenFlag, imap.FlaggedFlag}, nil))
	page := read()
	changes := check(page)
	if len(changes) != 1 || !changes[0].seen || !changes[0].important {
		t.Fatal("expected both changes")
	}
	write("UPDATE messages SET pending='Filed' WHERE id=?")
	changed, err := page.commit(t.Context(), conn, changes)
	visibleOK(t, err)
	if changed || len(read().messages) != 0 || count(t, s, "SELECT seen FROM messages WHERE id=?", id) != 1 {
		t.Fatal("racing MOVE overwritten")
	}
	write("UPDATE messages SET pending='' WHERE id=?")
	apply(true)
	if count(t, s, "SELECT seen FROM messages WHERE id=?", id) != 0 || count(t, s, "SELECT count(*) FROM importance WHERE message=?", id) != 0 {
		t.Fatal("remote unmark not applied")
	}
	page = read()
	_, err = s.Exec("UPDATE folders SET valid=99 WHERE remote='INBOX'")
	visibleOK(t, err)
	changed, err = page.commit(t.Context(), conn, []visibleChange{{id: id, flags: LiveFlags{Seen: true}, seen: true}})
	visibleOK(t, err)
	if changed || len(read().messages) != 0 {
		t.Fatal("stale UID applied")
	}
	_, full, err := read().check(view, false)
	if err != nil || !full {
		t.Fatal("changed validity not reconciled", err)
	}
}

func TestVisibleRemovedSource(t *testing.T) {
	_, s, conn, view, peer, _ := visibleFixture(t)
	visibleOK(t, peer.Rename("Filed", "Elsewhere"))
	page, err := readVisible(t.Context(), conn, "Filed", "[]")
	visibleOK(t, err)
	_, full, err := page.check(view, false)
	if err != nil || !full {
		t.Fatal("rename during EXAMINE not reconciled", err)
	}
	if count(t, s, "SELECT count(*) FROM folders WHERE remote='Filed' AND present") != 1 {
		t.Fatal("probe rewrote catalog")
	}
}

// The foreground Swift retry policy relies on classified failures. The
// diagnostic must distinguish rejected credentials and untrusted certificates
// from a disconnected session, without exposing provider text.
func TestVisibleDiagnostics(t *testing.T) {
	check := func(err error, stage, reason string) {
		t.Helper()
		if err == nil {
			t.Fatal("expected failure")
		}
		result := failureResponse("watchVisible", err)
		d, ok := result["diagnostic"].(syncDiagnostic)
		if !ok || d.Stage != stage || d.Reason != reason {
			t.Fatal(d, stage, reason)
		}
		data, err := json.Marshal(result)
		visibleOK(t, err)
		if strings.Contains(string(data), "private") {
			t.Fatal("leaked private data")
		}
	}
	for _, mode := range []string{"TLS", "STARTTLS"} {
		r, _, _ := authService(t, "IMAP", mode)
		r.Action = "watchVisible"
		_, err := openLiveView(r)
		check(err, "connect", "tls")
	}
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	pool := x509.NewCertPool()
	pool.AddCert(sample.Certificate())
	sample.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	visibleOK(t, err)
	srv := imapserver.New(memory.New())
	defer srv.Close()
	go srv.Serve(listener)
	r := request{Action: "watchVisible", Endpoint: endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}, Secret: credential{Login: "private", Password: "private"}}
	_, err = imapLoginWithRoots(r, pool)
	check(err, "login", "authentication")
	check(atStage(io.ErrUnexpectedEOF, "snapshot", "EXAMINE", "private", nil), "snapshot", "disconnected")
	check(loginFailure(interruptedLogin, os.ErrDeadlineExceeded, "connect", "CONNECT"), "connect", "timeout")
}
