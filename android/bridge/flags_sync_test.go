//go:build integration

package bridge

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// Each login returns an independent IMAP session with the previous session's
// committed state. Both folders reuse UID 6, which differs from sequence no. 1.
type flagsServer struct {
	seen, flagged, reject, ignore, unexpected atomic.Bool
	generation, writes                        atomic.Uint32
	hold                                      atomic.Bool
	entered, release                          chan struct{}
}

func (s *flagsServer) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	u, err := memory.New().Login(info, user, password)
	if err != nil {
		return nil, err
	}
	if err = u.CreateMailbox("Archive"); err != nil {
		return nil, err
	}
	f, err := u.GetMailbox("Archive")
	if err != nil {
		return nil, err
	}
	flags := []string{imap.AnsweredFlag, "$Custom"}
	if s.seen.Load() {
		flags = append(flags, imap.SeenFlag)
	}
	if s.flagged.Load() {
		flags = append(flags, imap.FlaggedFlag)
	}
	body := "From: A <a@example.test>\r\nSubject: Archive\r\n\r\nBody"
	if err = f.CreateMessage(flags, time.Unix(1700000000, 0).UTC(), strings.NewReader(body)); err != nil {
		return nil, err
	}
	f.(*memory.Mailbox).Messages[0].Uid = 6
	return flagsUser{u, s}, nil
}

type flagsUser struct {
	backend.User
	state *flagsServer
}

func (u flagsUser) GetMailbox(name string) (backend.Mailbox, error) {
	box, err := u.User.GetMailbox(name)
	if err != nil {
		return nil, err
	}
	return flagsMailbox{box.(*memory.Mailbox), u.state}, nil
}

type flagsMailbox struct {
	*memory.Mailbox
	state *flagsServer
}

func (b flagsMailbox) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	status, err := b.Mailbox.Status(items)
	if err == nil && b.Name() == "Archive" {
		status.UidValidity = b.state.generation.Load()
	}
	return status, err
}
func (b flagsMailbox) UpdateMessagesFlags(uid bool, set *imap.SeqSet, op imap.FlagsOp, flags []string) error {
	s := b.state
	if !uid || set.String() != "6" || b.Name() != "Archive" || (op != imap.AddFlags && op != imap.RemoveFlags) ||
		len(flags) != 1 || (flags[0] != imap.SeenFlag && flags[0] != imap.FlaggedFlag) {
		s.unexpected.Store(true)
		return errors.New("unexpected flags operation")
	}
	s.writes.Add(1)
	if s.reject.Load() {
		return errors.New("fixture must not leak")
	}
	if s.ignore.Load() {
		return nil
	}
	if s.hold.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	if err := b.Mailbox.UpdateMessagesFlags(uid, set, op, flags); err != nil {
		return err
	}
	actual := b.Messages[0].Flags
	if !slices.Contains(actual, imap.AnsweredFlag) || !slices.Contains(actual, "$Custom") {
		s.unexpected.Store(true)
	}
	s.seen.Store(slices.Contains(actual, imap.SeenFlag))
	s.flagged.Store(slices.Contains(actual, imap.FlaggedFlag))
	return nil
}

func TestFlagSync(t *testing.T) {
	// Restrict temporary TLS trust to a child process running this test.
	if os.Getenv("KOTLETTER_FLAGS_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFlagSync$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_FLAGS_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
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
	defer listener.Close()
	test := &flagsServer{entered: make(chan struct{}), release: make(chan struct{})}
	test.generation.Store(11)
	srv := server.New(test)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	m := account(t, dir)
	syncAll := func() error { return m.SyncAll("127.0.0.1", port, "username", "password") }
	syncOK := func() {
		t.Helper()
		if err := syncAll(); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := json.Marshal([]folder{{"INBOX", "Входящие", "/", true, true}, {"Archive", "Входящие/Работа", "/", true, true}})
	if err := m.ConfigureFolders(list); err != nil {
		t.Fatal(err)
	}
	syncOK()
	idFor := func(local string) int64 {
		t.Helper()
		raw, err := m.FolderPage(local, "", false, false, 1)
		var view struct{ Page struct{ Items []demoItem } }
		if err != nil || json.Unmarshal(raw, &view) != nil || len(view.Page.Items) != 1 {
			t.Fatalf("missing %s, err=%v", local, err)
		}
		return view.Page.Items[0].ID
	}
	id, inbox := idFor("Входящие/Работа"), idFor("Входящие")
	requireFlags(t, m, id, false, false, 0)
	requireFlags(t, m, inbox, true, false, 0)

	// Local edits survive a rejected STORE and process restart.
	if err := m.SetSeen(id, true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetImportant(id, true); err != nil {
		t.Fatal(err)
	}
	test.reject.Store(true)
	if err := syncAll(); err == nil || strings.Contains(err.Error(), "fixture") {
		t.Fatalf("unexpected result %v", err)
	}
	m = account(t, dir)
	requireFlags(t, m, id, true, true, 1)
	test.reject.Store(false)
	syncOK()
	requireFlags(t, m, id, true, true, 0)
	requireFlags(t, m, inbox, true, false, 0)
	if !test.seen.Load() || !test.flagged.Load() {
		t.Fatal("missing STORE")
	}

	// A fresh remote change must win after confirmation, without another write.
	writes := test.writes.Load()
	test.seen.Store(false)
	test.flagged.Store(false)
	syncOK()
	requireFlags(t, m, id, false, false, 0)
	if test.writes.Load() != writes {
		t.Fatal("overwrote external flags")
	}

	// Even an OK response must not clear the queue until a snapshot confirms it.
	test.ignore.Store(true)
	if err := m.SetImportant(id, true); err != nil {
		t.Fatal(err)
	}
	syncOK()
	requireFlags(t, m, id, false, true, 1)
	if test.writes.Load() != writes+2 {
		t.Fatal("expected exactly one verification pass")
	}
	test.ignore.Store(false)
	syncOK()
	requireFlags(t, m, id, false, true, 0)
	if err := m.SetImportant(id, false); err != nil {
		t.Fatal(err)
	}
	syncOK()
	requireFlags(t, m, id, false, false, 0)
	if test.flagged.Load() {
		t.Fatal("missing -FLAGS")
	}

	// Reverse a pending edit on the UI handle while the background handle
	// is blocked sending the original request. The second edit must survive.
	ui := account(t, dir)
	if err := ui.SetSeen(id, true); err != nil {
		t.Fatal(err)
	}
	test.hold.Store(true)
	done := make(chan error, 1)
	go func() { done <- syncAll() }()
	select {
	case <-test.entered:
	case <-time.After(5 * time.Second):
		close(test.release)
		t.Fatal("no STORE")
	}
	err = ui.SetSeen(id, false)
	close(test.release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	requireFlags(t, ui, id, false, false, 1)
	syncOK()
	requireFlags(t, ui, id, false, false, 0)
	if test.seen.Load() {
		t.Fatal("lost concurrent edit")
	}

	// Same remote + UID under a different UIDVALIDITY denotes a new message.
	writes = test.writes.Load()
	if err := m.SetImportant(id, true); err != nil {
		t.Fatal(err)
	}
	test.generation.Add(1)
	syncOK()
	replacement := idFor("Входящие/Работа")
	if replacement == id || test.writes.Load() != writes || test.unexpected.Load() {
		t.Fatal("unsafe target or flags")
	}
	checkError(t, m.SetSeen(id, true), "stale")
	requireFlags(t, m, replacement, false, false, 0)
}
