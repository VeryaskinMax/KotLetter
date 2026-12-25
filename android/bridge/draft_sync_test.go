//go:build integration

package bridge

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// Minimal UIDPLUS peer. The unrelated UID 9 must never be touched, even
// when a disconnect interrupts removal of a superseded version.
type draftPeer struct {
	beforeAck   func()
	uidPlus     bool
	uids        []string
	appends     []string
	expunges    []string
	failExpunge bool
}

func (s *draftPeer) serve(conn net.Conn) error {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	c := textproto.NewConn(conn)
	c.PrintfLine("* OK ready")
	for {
		line, err := c.ReadLine()
		if err != nil {
			return err
		}
		tag, cmd, _ := strings.Cut(line, " ")
		cmd = strings.ReplaceAll(cmd, `"`, "")
		switch {
		case cmd == "CAPABILITY":
			flags := "IMAP4rev1"
			if s.uidPlus {
				flags += " UIDPLUS"
			}
			c.PrintfLine("* CAPABILITY %s", flags)
		case cmd == "LOGIN user secret":
		case cmd == "SELECT Drafts" || cmd == "EXAMINE Drafts" || cmd == "SELECT Trash":
			c.PrintfLine("* %d EXISTS", len(s.uids))
			c.PrintfLine("* OK [UIDVALIDITY 71] valid")
			c.PrintfLine("* OK [UIDNEXT %d] next", 20+len(s.appends))
		case cmd == "UID SEARCH ALL" || cmd == "UID SEARCH CHARSET UTF-8 ALL":
			c.PrintfLine("* SEARCH %s", strings.Join(s.uids, " "))
		case strings.HasPrefix(cmd, "APPEND Drafts "):
			var size int
			_, literal, ok := strings.Cut(cmd, "{")
			if !ok || !strings.Contains(cmd, `\Draft`) || !strings.Contains(cmd, `\Seen`) {
				return fmt.Errorf("APPEND flags %s", cmd)
			}
			if _, err = fmt.Sscanf(literal, "%d}", &size); err != nil || size < 1 || size > 1<<20 {
				return fmt.Errorf("bad literal %q", literal)
			}
			c.PrintfLine("+ ready")
			wire := make([]byte, size)
			if _, err := io.ReadFull(c.R, wire); err != nil {
				return err
			}
			if end, err := c.ReadLine(); err != nil || end != "" {
				return fmt.Errorf("bad APPEND terminator")
			}
			uid := fmt.Sprint(20 + len(s.appends))
			s.appends = append(s.appends, string(wire))
			if s.beforeAck != nil {
				s.beforeAck()
			}
			s.uids = append(s.uids, uid)
			c.PrintfLine("%s OK [APPENDUID 71 %s] appended", tag, uid)
			continue
		case strings.HasPrefix(cmd, "UID STORE "):
			if len(s.uids) < 2 || cmd != `UID STORE `+s.uids[1]+` +FLAGS.SILENT (\Deleted)` {
				return fmt.Errorf("unsafe STORE %s", cmd)
			}
		case strings.HasPrefix(cmd, "UID EXPUNGE "):
			if len(s.uids) < 2 || cmd != "UID EXPUNGE "+s.uids[1] {
				return fmt.Errorf("unsafe EXPUNGE %s", cmd)
			}
			if s.failExpunge {
				s.failExpunge = false
				return nil
			}
			s.expunges = append(s.expunges, s.uids[1])
			s.uids = slices.Delete(s.uids, 1, 2)
			c.PrintfLine("* 2 EXPUNGE")
		case cmd == "LOGOUT":
			c.PrintfLine("* BYE logout")
			c.PrintfLine("%s OK bye", tag)
			return nil
		default:
			return fmt.Errorf("unexpected command %q", cmd)
		}
		c.PrintfLine("%s OK done", tag)
	}
}

func draftTLS(t *testing.T) net.Listener {
	t.Helper()
	if os.Getenv("KOTLETTER_DRAFT_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_DRAFT_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return nil
	}
	certs := httptest.NewTLSServer(nil)
	certs.Close()
	pool := x509.NewCertPool()
	pool.AddCert(certs.Certificate())
	x509.SetFallbackRoots(pool)
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestDraftSyncIMAPS(t *testing.T) {
	listener := draftTLS(t)
	if listener == nil {
		return
	}
	port := listener.Addr().(*net.TCPAddr).Port
	m, db := draftFixture(t)
	peer := draftPeer{uids: []string{"9"}}
	// Saving the unmodified editor snapshot for a send attempt must not
	// cause this server UID to be replaced, even when unrelated edits
	// cause a full sync and the client restarts.
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(99,'Drafts',71,9,'t',100,'a','Original',1,
		json_object('Subject','Original','Address',?,'To','user@example.test','HTML','<b>original</b>'))`, composeFrom)
	original := saveOutgoing(t, m, openDraftForTest(t, m, "server-99"))
	if m.HasDraftWork() {
		t.Fatal("queued an unedited server draft for replacement")
	}
	sync := func(wantError bool) {
		t.Helper()
		if !m.HasDraftWork() {
			t.Fatal("missing queued draft work")
		}
		done := make(chan error, 1)
		go func() {
			c, err := listener.Accept()
			if err == nil {
				err = peer.serve(c)
			}
			done <- err
		}()
		err := m.SyncDrafts("127.0.0.1", port, "user", "secret", composeFrom)
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no IMAP exchange: %v", err)
		}
		if (err != nil) != wantError || m.HasDraftWork() != wantError {
			t.Fatalf("unexpected sync state: err=%v work=%t", err, m.HasDraftWork())
		}
	}

	d := mobileDraft{Key: newDraftKey(), From: composeFrom, To: "unfinished@", Subject: "first", Body: "text"}
	d.Files = []draftPart{uploadPart(t, m, "example.txt", []byte("file-content"))}
	d = saveOutgoing(t, m, d)
	sync(true)
	if len(peer.appends) != 0 {
		t.Fatal("wrote without UIDPLUS")
	}
	peer.uidPlus = true
	sync(false)
	if len(peer.appends) != 1 || !strings.Contains(peer.appends[0], "example.txt") || !strings.Contains(peer.appends[0], "ZmlsZS1jb250ZW50") {
		t.Fatal("draft did not include attachment")
	}
	if !listDrafts(t, m, "first", 1)[0].Synced {
		t.Fatal("missing confirmed revision")
	}
	d.Subject = "second"
	d = saveOutgoing(t, m, d)
	peer.failExpunge = true
	sync(true)
	var uid, pending int
	if err := db.QueryRow("SELECT uid,pending_uid FROM draft_links WHERE key=?", d.Key).Scan(&uid, &pending); err != nil || uid != 20 || pending != 21 {
		t.Fatal("lost recovery record", err)
	}
	m = &Mailbox{root: m.root}
	sync(false)
	if len(peer.appends) != 2 || !slices.Equal(peer.expunges, []string{"20"}) {
		t.Fatal("repeated APPEND or wrong expunge")
	}
	if err := m.DeleteDraft(d.Key, d.Revision); err != nil {
		t.Fatal(err)
	}
	sync(false)
	if len(peer.appends) != 2 || !slices.Equal(peer.expunges, []string{"20", "21"}) || !slices.Equal(peer.uids, []string{"9"}) {
		t.Fatal("retired unrelated draft")
	}
	left := listDrafts(t, m, "", 1)[0]
	if left.Key != original.Key || left.Revision != original.Revision || !left.Synced {
		t.Fatal("lost unedited server copy")
	}
}

// Both sources contain UID 7. Never remove its namesake in the template
// folder, and never use the upload path to retire a remote draft.
func TestCleanupIMAPS(t *testing.T) {
	listener := draftTLS(t)
	if listener == nil {
		return
	}
	port := listener.Addr().(*net.TCPAddr).Port
	run := func(apply func() error) {
		t.Helper()
		peer := draftPeer{uids: []string{"9", "7"}, uidPlus: true}
		done := make(chan error, 1)
		go func() {
			conn, err := listener.Accept()
			if err == nil {
				err = peer.serve(conn)
			}
			done <- err
		}()
		err := apply()
		select {
		case peerErr := <-done:
			if peerErr != nil {
				t.Fatal(peerErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no IMAP exchange: %v", err)
		}
		if err != nil || !slices.Equal(peer.expunges, []string{"7"}) || !slices.Equal(peer.uids, []string{"9"}) || len(peer.appends) != 0 {
			t.Fatalf("invalid deletion: %v, %v", err, peer)
		}
	}
	m, db := draftFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
	    VALUES ('Template','Черновики','/',1,1,71), ('Trash','Корзина','/',1,1,71);
	    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
	    (100,'Drafts',71,7,'t',100,'a','Same',0,'{}'),
	    (101,'Template',71,7,'t',100,'a','Same',0,'{}'),
	    (102,'Trash',71,7,'t',100,'a','Same',0,'{}')`)
	moveOK(t, m.DeleteDrafts([]byte(`{"server-100":""}`)))
	run(func() error { return m.SyncDrafts("127.0.0.1", port, "user", "secret", composeFrom) })
	if remaining := listDrafts(t, m, "", 1)[0]; remaining.Key != "server-101" || m.HasDraftWork() {
		t.Fatal(remaining)
	}
	plan, err := m.PrepareCleanup("Корзина")
	moveOK(t, err)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(103,'Trash',71,9,'t',102,'a','New',0,'{}')`)
	run(func() error { return plan.PurgeTrash("127.0.0.1", port, "user", "secret") })
	next, err := m.PrepareCleanup("Корзина")
	moveOK(t, err)
	if plan.Deleted() != 1 || next.Count() != 1 {
		t.Fatal(plan.Deleted(), next.Count())
	}
}
