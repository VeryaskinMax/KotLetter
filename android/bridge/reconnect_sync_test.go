//go:build integration

package bridge

import (
	"io"
	"log"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/server"
)

const reconnectCount = 801

// Exhaust mailcore's two per-UID reconnects, then expire four more
// sessions. A productive import must be able to survive the fifth loss.
type reconnectArchive struct {
	archiveServer
	server        *server.Server
	logins, drops atomic.Int32
	expired       atomic.Bool
}

func (s *reconnectArchive) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	u, err := s.archiveServer.Login(info, user, password)
	if err != nil {
		return nil, err
	}
	return reconnectUser{u, s, s.logins.Add(1)}, nil
}

type reconnectUser struct {
	backend.User
	archive *reconnectArchive
	session int32
}

func (u reconnectUser) GetMailbox(name string) (backend.Mailbox, error) {
	box, err := u.User.GetMailbox(name)
	if err != nil {
		return nil, err
	}
	return reconnectInbox{box, u}, nil
}

type reconnectInbox struct {
	backend.Mailbox
	user reconnectUser
}

func (b reconnectInbox) ListMessages(uid bool, ids *imap.SeqSet, items []imap.FetchItem, out chan<- *imap.Message) error {
	s := b.user.archive
	for _, item := range items {
		if !strings.HasPrefix(string(item), "BODY.PEEK") {
			continue
		}
		// The first UID is committed before mailcore starts batching.
		if b.user.session <= 3 && ids.Contains(reconnectCount-1) {
			s.committedAfter.Store(reconnectCount - 1)
			s.drops.Add(1)
			s.server.ForEachConn(func(c server.Conn) { c.Close() })
			close(out)
			return io.ErrUnexpectedEOF
		}
		// Fail both a batched FETCH and the single-UID fallback for the
		// lifetime of this connection. The next login succeeds.
		cutoff := uint32(reconnectCount - 2 - (b.user.session-4)*250)
		if b.user.session >= 4 && b.user.session <= 7 && ids.Contains(cutoff) {
			if len(ids.Set) == 1 && ids.Set[0].Start == cutoff && ids.Set[0].Stop == cutoff {
				s.committedAfter.Store(cutoff)
			}
			s.expired.Store(true)
			close(out)
			return &imap.ErrStatusResp{Resp: &imap.StatusResp{Type: imap.StatusRespNo, Code: "EXPIRED", Info: "Session expired"}}
		}
	}
	return b.Mailbox.ListMessages(uid, ids, items, out)
}

func TestSyncAllReconnectsDuringArchive(t *testing.T) {
	listener := importListener(t)
	if listener == nil {
		return
	}
	fixture := &reconnectArchive{}
	fixture.count.Store(reconnectCount)
	srv := server.New(fixture)
	fixture.server = srv
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()

	m := account(t, t.TempDir())
	port := listener.Addr().(*net.TCPAddr).Port
	if err := m.SyncAll("127.0.0.1", port, "username", "password"); err != nil {
		t.Fatalf("SyncAll after %d dropped connections, expired=%t: %v, %s", fixture.drops.Load(), fixture.expired.Load(), err, m.Progress())
	}
	if fixture.drops.Load() != 3 || !fixture.expired.Load() || fixture.logins.Load() != 8 {
		t.Fatalf("unexpected reconnects: drops=%d expired=%t logins=%d", fixture.drops.Load(), fixture.expired.Load(), fixture.logins.Load())
	}
	if fixture.forbidden.Load() || fixture.refetched.Load() {
		t.Fatal("wrote to the server, read a disabled mailbox or fetched an already committed body")
	}
	assertProgress(t, m, fullInbox, reconnectCount, reconnectCount, reconnectCount, true)
	s, err := m.readSummary(true)
	if err != nil || s.importing || s.Loaded != reconnectCount || s.Server != s.Loaded || s.Skipped != 0 || s.HeadersOnly != 0 || len(s.Folders) != 1 || s.Folders[0].Unread != reconnectCount {
		t.Fatalf("unexpected final snapshot: %+v (%v)", s, err)
	}
	// Check that the resumed archive spans the exact UID interval and every
	// body still belongs to its original UID across the page boundary.
	db, err := m.readOnlyDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var valid int
	err = db.QueryRow(`SELECT count(DISTINCT uid) FROM messages
        WHERE remote='INBOX' AND valid=? AND uid BETWEEN 1 AND ?
        AND json_extract(content,'$.Body')='Body '||uid`, s.Validity, reconnectCount).Scan(&valid)
	if err != nil || valid != reconnectCount {
		t.Fatalf("correct unique bodies: %d (%v)", valid, err)
	}
}
