//go:build integration

package bridge

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

type folderServer struct{ *archiveServer }

func (s folderServer) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	u, err := memory.New().Login(info, user, password)
	if err != nil {
		return nil, err
	}
	sizes := map[string]int{"INBOX": 2, "INBOX.Junk": 3, "INBOX.Заказы.Магазин": int(s.count.Load()), "INBOX.Sent": 1, "INBOX.Drafts": 1, "INBOX.Trash": 0, "Disabled": 2}
	for name, n := range sizes {
		if name != "INBOX" {
			if err := u.CreateMailbox(name); err != nil {
				return nil, err
			}
		}
		box, err := u.GetMailbox(name)
		if err != nil {
			return nil, err
		}
		box.(*memory.Mailbox).Messages = nil
		for i := 1; i <= n; i++ {
			stamp := time.Unix(1_700_000_000+int64(i), 0).UTC()
			body := fmt.Sprintf("From: A <a@example.test>\r\nSubject: Letter %d\r\nDate: %s\r\n\r\nBody %s #%d", i, stamp.Format(time.RFC1123Z), name, i)
			var flags []string
			if i == 1 {
				flags = []string{imap.FlaggedFlag}
			} else if name != "INBOX.Junk" {
				flags = []string{imap.SeenFlag}
			}
			if err := box.CreateMessage(flags, stamp, strings.NewReader(body)); err != nil {
				return nil, err
			}
		}
	}
	return folderUser{u, s.archiveServer}, nil
}

type folderUser struct {
	backend.User
	test *archiveServer
}

func (u folderUser) GetMailbox(name string) (backend.Mailbox, error) {
	if name == "Disabled" {
		u.test.forbidden.Store(true)
		return nil, errors.New("disabled mailbox")
	}
	box, err := u.User.GetMailbox(name)
	return archiveInbox{box, u.test}, err
}

func TestFolderMappingSync(t *testing.T) {
	// Limit the test trust anchor and hierarchy delimiter to this subprocess.
	if os.Getenv("KOTLETTER_FOLDERS_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFolderMappingSync$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_FOLDERS_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	memory.Delimiter = "."
	certs := httptest.NewTLSServer(nil)
	certs.Close()
	pool := x509.NewCertPool()
	pool.AddCert(certs.Certificate())
	x509.SetFallbackRoots(pool)
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	fixture := &archiveServer{blocked: make(chan struct{}), resume: make(chan struct{})}
	fixture.count.Store(210)
	fixture.hold.Store(true)
	srv := server.New(folderServer{fixture})
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()
	defer close(fixture.resume)
	const host, login, password = "127.0.0.1", "username", "password"
	port := listener.Addr().(*net.TCPAddr).Port
	data, err := CheckFolders(host, port, login, password)
	if err != nil {
		t.Fatal(err)
	}
	var catalog []folder
	if json.Unmarshal(data, &catalog) != nil || len(catalog) != 7 {
		t.Fatal("missing mailbox")
	}
	for i := range catalog {
		f := &catalog[i]
		switch f.Remote {
		case "INBOX.Junk":
			if f.Local != "Спам" {
				t.Fatal(f.Local)
			}
		case "INBOX.Заказы.Магазин":
			if f.Local != "Входящие/Заказы/Магазин" {
				t.Fatal(f.Local)
			}
			f.Local = "Входящие/Покупки"
		case "Disabled":
			f.Selected = false
		}
	}
	dir := t.TempDir()
	m := account(t, dir)
	syncAll := func() error { return m.SyncAll(host, port, login, password) }
	// Start from the old INBOX-only account.
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	original, err := m.readSummary(true)
	if err != nil || original.Loaded != 2 {
		t.Fatal("wrong original INBOX", err)
	}
	selection, _ := json.Marshal(catalog)
	if err := m.ConfigureFolders(selection); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- syncAll() }()
	select {
	case err := <-done:
		t.Fatalf("unexpected end of download %v", err)
	case <-time.After(time.Second * 10):
		m.CancelSync()
		t.Fatal("no secondary folder transfer")
	case <-fixture.blocked:
	}
	live := progressSnapshot(t, m)
	checkError(t, m.ConfigureFolders(selection), "busy")
	m.CancelSync()
	checkError(t, <-done, "cancelled")
	if live.Server != 217 || live.Loaded <= 7 || live.Loaded >= 217 || live.Folder != "Входящие/Покупки" {
		t.Fatalf("progress %+v", live)
	}
	m = account(t, dir)
	paused, err := m.readSummary(false)
	if err != nil || !paused.importing || len(paused.Folders) != 6 {
		t.Fatalf("wrong pause %+v %v", paused, err)
	}
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 217-int(paused.Loaded), 217, 217, true)
	result, err := m.readSummary(true)
	if err != nil || result.Loaded != 217 || result.Server != 217 || result.importing || result.Folders[0] != original.Folders[0] {
		t.Fatalf("incomplete archive %+v %v", result, err)
	}
	for _, f := range result.Folders {
		if f.Validity != 1 || f.Loaded != f.Server || f.HeadersOnly != 0 || f.Skipped != 0 || f.ContentDigest == "" {
			t.Fatalf("bad folder %+v", f)
		}
		if f.Remote == "INBOX.Junk" && f.Unread != 3 {
			t.Fatal("spam count", f)
		}
	}
	checkPage := func(path, query string, unread, important bool, page, total, size, badge int) {
		t.Helper()
		raw, err := m.FolderPage(path, query, unread, important, page)
		var view struct {
			Page struct {
				Total int
				Items []demoItem
			}
			Counts struct{ Unread map[string]int }
		}
		if err != nil || json.Unmarshal(raw, &view) != nil || view.Page.Total != total || len(view.Page.Items) != size || view.Counts.Unread[path] != badge {
			t.Fatalf("wrong page %q %d: %d/%d unread %d, %v", path, page, len(view.Page.Items), view.Page.Total, view.Counts.Unread[path], err)
		}
	}
	checkPage("Входящие", "", true, false, 1, 1, 1, 1)
	checkPage("Спам", "", true, false, 1, 3, 3, 3)
	checkPage("Спам", "", true, true, 1, 1, 1, 3)
	checkPage("Входящие/Покупки", "маГАзИН", false, false, 2, 210, 10, 1)
	checkPage("Черновики", "", false, false, 1, 1, 1, 1)
	checkPage("Корзина", "", false, false, 1, 0, 0, 0)
	if fixture.countRequests.Swap(0) == 0 {
		t.Fatal("initial import did not request folder totals")
	}
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 0, 217, 217, true)
	if n := fixture.countRequests.Load(); n != 0 {
		t.Fatalf("completed archive issued %d redundant STATUS (MESSAGES) requests", n)
	}
	if got, err := m.readSummary(true); err != nil || !reflect.DeepEqual(got, result) {
		t.Fatalf("changed on repeated sync: %v", err)
	}
	// New mail above one page must not be capped at 200 outside INBOX.
	fixture.count.Store(411)
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 201, 418, 418, true)
	for i := range catalog {
		catalog[i].Selected = catalog[i].Remote == "INBOX"
	}
	onlyInbox, _ := json.Marshal(catalog)
	if err := m.ConfigureFolders(onlyInbox); err != nil {
		t.Fatal(err)
	}
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 0, 2, 2, true)
	checkPage("Спам", "", false, false, 1, 0, 0, 0)
	if err := m.ConfigureFolders(selection); err != nil {
		t.Fatal(err)
	}
	if err := syncAll(); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, m, fullInbox, 0, 418, 418, true)
	if fixture.forbidden.Load() {
		t.Fatal("unexpected flag change, non-PEEK fetch, or access to disabled folder")
	}
}
