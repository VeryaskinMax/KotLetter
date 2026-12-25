//go:build integration

package bridge

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// This server lists other mailboxes but refuses any access to them. Hold a
// body fetch open at a known point to exercise cancellation during import.
type archiveServer struct {
	count                      atomic.Int32
	countRequests              atomic.Int32
	hold, forbidden, refetched atomic.Bool
	blocked                    chan struct{}
	resume                     chan struct{}
	committedAfter             atomic.Uint32
	oversize                   atomic.Uint32
	holdRestore                atomic.Bool
	restoring, release         chan struct{}
}

func (s *archiveServer) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	u, err := memory.New().Login(info, user, password)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Sent", "Trash", "Drafts", "Archive"} {
		if err := u.CreateMailbox(name); err != nil {
			return nil, err
		}
	}
	f, err := u.GetMailbox("INBOX")
	if err != nil {
		return nil, err
	}
	box := f.(*memory.Mailbox)
	box.Messages = nil
	for i := 1; i <= int(s.count.Load()); i++ {
		stamp := time.Unix(1_700_000_000+int64(i), 0).UTC()
		body := fmt.Sprintf("From: a@example.test\r\nTo: b@example.test\r\nSubject: Message %d\r\nDate: %s\r\nMessage-ID: <m%d@example.test>\r\n\r\nBody %d", i, stamp.Format(time.RFC1123Z), i, i)
		if err := box.CreateMessage(nil, stamp, strings.NewReader(body)); err != nil {
			return nil, err
		}
		if uint32(i) == s.oversize.Load() {
			box.Messages[i-1].Size = (128 << 20) + 1
		}
	}
	return archiveUser{u, s}, nil
}

type archiveUser struct {
	backend.User
	test *archiveServer
}

func (u archiveUser) GetMailbox(name string) (backend.Mailbox, error) {
	if name != "INBOX" {
		u.test.forbidden.Store(true)
		return nil, errors.New("unexpected mailbox")
	}
	box, err := u.User.GetMailbox(name)
	return archiveInbox{box, u.test}, err
}

type archiveInbox struct {
	backend.Mailbox
	test *archiveServer
}

func (b archiveInbox) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	// EXAMINE also calls Status, but only STATUS (MESSAGES) requests
	// a preliminary count without any UID or flag information.
	if len(items) == 1 && items[0] == imap.StatusMessages {
		b.test.countRequests.Add(1)
	}
	return b.Mailbox.Status(items)
}

func (b archiveInbox) UpdateMessagesFlags(bool, *imap.SeqSet, imap.FlagsOp, []string) error {
	b.test.forbidden.Store(true)
	return errors.New("unexpected write")
}

func (b archiveInbox) ListMessages(uid bool, ids *imap.SeqSet, items []imap.FetchItem, out chan<- *imap.Message) error {
	s := b.test
	for _, item := range items {
		if !strings.HasPrefix(string(item), "BODY") {
			continue
		}
		if !uid || !strings.HasPrefix(string(item), "BODY.PEEK") {
			s.forbidden.Store(true)
		}
		if saved := s.committedAfter.Load(); saved != 0 {
			for _, r := range ids.Set {
				if r.Stop > saved {
					s.refetched.Store(true)
				}
			}
		}
		if ids.Contains(115) && s.hold.CompareAndSwap(true, false) {
			close(s.blocked)
			<-s.resume
		}
		if ids.Contains(3) && s.holdRestore.CompareAndSwap(true, false) {
			close(s.restoring)
			<-s.release
		}
	}
	return b.Mailbox.ListMessages(uid, ids, items, out)
}

func importListener(t *testing.T) net.Listener {
	t.Helper()
	// Install a temporary test root in this subprocess only.
	if os.Getenv("KOTLETTER_ARCHIVE_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_ARCHIVE_CHILD=1", "GODEBUG=x509usefallbackroots=1")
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

func TestCombinedFolderSync(t *testing.T) {
	listener := importListener(t)
	if listener == nil {
		return
	}
	memory.Delimiter = "."
	fixture := &archiveServer{}
	fixture.count.Store(208)
	srv := server.New(folderServer{fixture})
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()
	const host, login, password = "127.0.0.1", "username", "password"
	port := listener.Addr().(*net.TCPAddr).Port
	data, err := CheckFolders(host, port, login, password)
	var catalog []folder
	if err != nil || json.Unmarshal(data, &catalog) != nil || len(catalog) != 7 {
		t.Fatal("missing mailbox", err)
	}
	for i := range catalog {
		switch catalog[i].Remote {
		case "INBOX.Заказы.Магазин":
			catalog[i].Local = sourceBox
		case "Disabled":
			catalog[i].Selected = false
		}
	}
	dir := t.TempDir()
	m := account(t, dir)
	selection, _ := json.Marshal(catalog)
	if err := m.ConfigureFolders(selection); err != nil {
		t.Fatal(err)
	}
	for _, count := range []int64{208, 210} {
		fixture.count.Store(int32(count))
		m = account(t, dir)
		if err := m.SyncAll(host, port, login, password); err != nil {
			t.Fatal(err)
		}
		s, err := m.readSummary(true)
		if err != nil || s.Server != count+7 || s.Loaded != s.Server || s.importing || fixture.forbidden.Load() {
			t.Fatal("unexpected sync", s, err)
		}
		sources := 0
		for _, f := range s.Folders {
			if f.Local != sourceBox {
				continue
			}
			sources++
			if f.LocalLoaded != count+2 || f.LocalUnread != 2 || f.Loaded != f.Server || f.Unread != 1 || f.IDDigest == "" {
				t.Fatal(f)
			}
		}
		if sources != 2 {
			t.Fatal("missing source", sources)
		}
		raw, err := m.FolderPage(sourceBox, "", false, false, 2)
		var page struct {
			Page struct {
				Total int64
				Items []searchLetter
			}
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Page.Total != count+2 || int64(len(page.Page.Items)) != count+2-extendedSize {
			t.Fatal("unexpected combined page", err, len(page.Page.Items), page.Page.Total)
		}
	}
}

func TestFullImportAndRestart(t *testing.T) {
	listener := importListener(t)
	if listener == nil {
		return
	}
	const count = 263
	test := &archiveServer{blocked: make(chan struct{}), resume: make(chan struct{}),
		restoring: make(chan struct{}), release: make(chan struct{})}
	test.count.Store(count)
	test.hold.Store(true)
	s := server.New(test)
	s.ErrorLog = log.New(io.Discard, "", 0)
	go s.Serve(listener)
	defer s.Close()
	defer close(test.resume)
	const host, login, password = "127.0.0.1", "username", "password"
	port := listener.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	m := account(t, dir)
	if err := m.SyncInbox(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, 100, 100, 100, count, true)
	complete := make(chan error, 1)
	go func() { complete <- m.SyncAll(host, port, login, password) }()
	select {
	case err := <-complete:
		t.Fatalf("import returned before pause: %v / %s", err, m.Progress())
	case <-time.After(10 * time.Second):
		m.CancelSync()
		t.Fatal("no body request to pause")
	case <-test.blocked:
	}
	if p := progressSnapshot(t, m); !p.Running || p.Loaded <= 100 || p.Loaded >= count || p.Server != count {
		t.Fatalf("live progress %s", m.Progress())
	}
	m.CancelSync()
	select {
	case err := <-complete:
		checkError(t, err, "cancelled")
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not close in-flight connection")
	}
	paused := progressSnapshot(t, m)
	m = account(t, dir)
	snapshot, err := m.readSummary(false)
	if err != nil || !snapshot.importing || paused.Loaded != int(snapshot.Loaded) || paused.Server != count {
		t.Fatalf("restart lost partial import: %+v, %+v, %v", paused, snapshot, err)
	}
	// A routine startup refresh cannot override a persisted pause.
	checkError(t, m.SyncInbox(host, port, login, password), "busy")
	test.committedAfter.Store(uint32(count - paused.Loaded))
	if err := m.SyncAll(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, count-paused.Loaded, count, count, true)
	if test.refetched.Load() {
		t.Fatal("requested a body already committed before pause")
	}
	test.committedAfter.Store(0)
	m = account(t, dir)
	if err := m.SyncAll(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 0, count, count, true)
	for page, n := range []int{200, 63, 0} {
		raw, err := m.InboxPage("", false, false, page+1)
		if err != nil {
			t.Fatal(err)
		}
		var view struct {
			Page struct {
				Items []demoItem
				Total int
			}
		}
		if err := json.Unmarshal(raw, &view); err != nil || view.Page.Total != count || len(view.Page.Items) != n {
			t.Fatalf("wrong page %d: %d of %d (%v)", page+1, len(view.Page.Items), view.Page.Total, err)
		}
		for i, item := range view.Page.Items {
			if item.Subject != fmt.Sprintf("Message %d", count-page*200-i) {
				t.Fatalf("wrong item %d on page %d", i, page+1)
			}
		}
	}
	_, err = m.InboxPage("", false, false, 0)
	checkError(t, err, "invalid")
	// Check that a later full reconciliation is not limited to one page.
	test.count.Store(count + 201)
	if err := m.SyncAll(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 201, count+201, count+201, true)
	t.Run("ExplicitLargeRestore", func(t *testing.T) { testLargeRestore(t, m, test, port) })
	if test.forbidden.Load() {
		t.Fatal("unexpected write, non-PEEK fetch or access outside INBOX")
	}
}

func testLargeRestore(t *testing.T, m *Mailbox, test *archiveServer, port int) {
	const host, login, password = "127.0.0.1", "username", "password"
	count := int(test.count.Load())
	original, err := m.readSummary(true)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(m.root, "mail", testProfile+".sqlite")+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Mark three small fixture rows as headers-only. This uses the actual
	// IMAPS SIZE and ranged BODY.PEEK protocol without a 128 MiB fixture.
	if _, err := db.Exec(`UPDATE messages SET content=json_set(content,'$.NeedsDownload',json('true'),'$.Body','') WHERE uid<=3`); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncAll(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	headers, err := m.readSummary(true)
	if err != nil || headers.HeadersOnly != 3 || headers.ContentDigest == original.ContentDigest {
		t.Fatal("normal sync must leave headers alone", err)
	}
	test.holdRestore.Store(true)
	complete := make(chan error, 1)
	go func() { complete <- m.SyncLarge(host, port, login, password) }()
	select {
	case err := <-complete:
		t.Fatalf("unexpected early restore: %v", err)
	case <-time.After(5 * time.Second):
		m.CancelSync()
		close(test.release)
		t.Fatal("no restore request")
	case <-test.restoring:
	}
	live := progressSnapshot(t, m)
	checkError(t, m.SyncAll(host, port, login, password), "busy")
	m.CancelSync()
	close(test.release)
	checkError(t, <-complete, "cancelled")
	if !live.Running || live.Limit != 3 || live.Processed != 0 || live.Loaded != count || live.Server != count {
		t.Fatalf("bad large progress %+v", live)
	}
	assertProgress(t, m, 3, 1, count, count, false)
	test.oversize.Store(2)
	checkError(t, m.SyncLarge(host, port, login, password), "restore")
	assertProgress(t, m, 2, 1, count, count, false)
	headers, err = m.readSummary(true)
	if err != nil || headers.HeadersOnly != 1 {
		t.Fatal("oversize should leave only the rejected UID", err)
	}
	test.oversize.Store(0)
	if err := m.SyncLarge(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, 1, 1, count, count, true)
	if got, err := m.readSummary(true); err != nil || !reflect.DeepEqual(got, original) {
		t.Fatalf("content or flags changed after restore: %+v, %+v, %v", got, original, err)
	}
	// No remaining body means no network work.
	if err := m.SyncLarge(host, 1, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, 0, 0, count, count, true)
	if _, err := db.Exec(`UPDATE folders SET valid=2 WHERE remote='INBOX';
		UPDATE messages SET valid=2, content=json_set(content,'$.NeedsDownload',json('true'),'$.Body','') WHERE uid=1`); err != nil {
		t.Fatal(err)
	}
	checkError(t, m.SyncLarge(host, port, login, password), "restore")
	headers, err = m.readSummary(true)
	if err != nil || headers.HeadersOnly != 1 {
		t.Fatal("generation mismatch must not overwrite a header", err)
	}
}
