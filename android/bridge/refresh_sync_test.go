//go:build integration

package bridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

const refreshSource = "INBOX.Заказы.Магазин"

type refreshServer struct {
	folderServer
	swapFlags, replaceSent atomic.Bool
	logins                 atomic.Int32
}

func (s *refreshServer) Login(info *imap.ConnInfo, login, password string) (backend.User, error) {
	s.logins.Add(1)
	u, err := s.folderServer.Login(info, login, password)
	if err != nil {
		return nil, err
	}
	// Change only the fresh server fixture. The client still gets the
	// read-only wrapper that rejects STORE and non-PEEK body fetches.
	raw := u.(folderUser).User
	if s.swapFlags.Load() {
		box, err := raw.GetMailbox(refreshSource)
		if err != nil {
			return nil, err
		}
		rows := box.(*memory.Mailbox).Messages
		rows[0].Flags, rows[100].Flags = rows[100].Flags, rows[0].Flags
	}
	if s.replaceSent.Load() {
		box, err := raw.GetMailbox("INBOX.Sent")
		if err != nil {
			return nil, err
		}
		body := "From: A <a@example.test>\r\nSubject: Replacement\r\n\r\nNew body"
		if err := box.CreateMessage(nil, time.Unix(1700000010, 0), strings.NewReader(body)); err != nil {
			return nil, err
		}
		sent := box.(*memory.Mailbox)
		sent.Messages = sent.Messages[1:] // Expunge UID 1 after delivering UID 2.
	}
	return u, nil
}

func TestSyncAllRefreshMergedFolders(t *testing.T) {
	listener := importListener(t)
	if listener == nil {
		return
	}
	memory.Delimiter = "."
	fixture := &refreshServer{folderServer: folderServer{&archiveServer{}}}
	fixture.count.Store(101)
	srv := server.New(fixture)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()

	dir := t.TempDir()
	m := account(t, dir)
	selection, _ := json.Marshal([]folder{
		{"INBOX", sourceBox, ".", true, true},
		{refreshSource, sourceBox, ".", true, true},
		{"INBOX.Sent", "Отправленные", ".", true, true},
	})
	if err := m.ConfigureFolders(selection); err != nil {
		t.Fatal(err)
	}
	// The in-memory IMAP server does not implement LIST-STATUS. Supply a
	// separate read-only response; all normal syncs still go through TLS.
	var status map[string]gmailFolder
	probe := func(context.Context) *gmailCheck {
		if status == nil {
			t.Fatal("probe during initial import")
		}
		return &gmailCheck{at: time.Now(), folders: maps.Clone(status)}
	}
	refresh := func(processed, total int) {
		t.Helper()
		if err := m.syncPage("127.0.0.1", listener.Addr().(*net.TCPAddr).Port, "username", "password", fullInbox, probe); err != nil {
			t.Fatal(err)
		}
		assertProgress(t, m, fullInbox, processed, total, total, true)
		if fixture.forbidden.Load() {
			t.Fatal("unexpected write, non-PEEK fetch or disabled mailbox access")
		}
	}
	refresh(104, 104)
	status = make(map[string]gmailFolder)
	list, err := savedFolders(m.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		status[f.Remote] = gmailFolder{Delimiter: f.Delimiter, Selectable: f.Selectable}
	}
	summary, err := m.readSummary(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range summary.Folders {
		status[f.Remote] = gmailFolder{Delimiter: ".", Selectable: true, Valid: uint32(f.Validity), Next: uint32(f.Loaded + 1),
			Count: uint32(f.Loaded), Unseen: uint32(f.Unread), ModSeq: 17}
	}
	first := demoView(t, m, "Letter 101", false, false, 1, 2)[0]
	requireFlags(t, m, first.ID, true, false, 0)
	m = account(t, dir) // First regular check after the initial import.
	refresh(0, 104)
	logins := fixture.logins.Load()
	if _, reason := m.readGmailCheckpoint(); reason != "" || m.stats.GmailCheck != "missing" {
		t.Fatal("no usable checkpoint after reconciliation")
	}
	// Model a v1 marker left by an earlier app version. Recompute the
	// timestamp-bound digest instead of changing the system clock.
	for _, age := range []time.Duration{time.Minute, 30 * time.Minute, 7 * 24 * time.Hour} {
		saved, reason := m.readGmailCheckpoint()
		if reason != "" {
			t.Fatal(reason)
		}
		older := m.gmailFingerprint(probe(context.Background()), time.Now().Add(-age).UnixMilli())
		older.Local = saved.Local
		data, err := binary.Append(nil, binary.BigEndian, older)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.root, gmailCheckpointName), data, 0600); err != nil {
			t.Fatal(err)
		}
		m = account(t, dir) // Only the on-disk marker survives a restart.
		refresh(0, 104)
		if fixture.logins.Load() != logins || m.stats.GmailCheck != "unchanged" {
			t.Fatalf("unnecessary full sync after %s: %s, extra logins: %d", age, m.stats.GmailCheck, fixture.logins.Load()-logins)
		}
		if got, reason := m.readGmailCheckpoint(); reason != "" || got != older {
			t.Fatal("a fast check must preserve the original revision and timestamp")
		}
	}
	requireFlags(t, m, first.ID, true, false, 0)

	// Even UNSEEN and the number of flagged messages stay constant.
	fixture.swapFlags.Store(true)
	label := status[refreshSource]
	label.ModSeq++
	status[refreshSource] = label
	m = account(t, dir)
	refresh(0, 104)
	if m.stats.GmailCheck != "revision" {
		t.Fatal("flag change not explained", m.stats.GmailCheck)
	}
	requireFlags(t, m, first.ID, false, true, 0)

	fixture.replaceSent.Store(true)
	sent := status["INBOX.Sent"]
	sent.Next++
	sent.ModSeq++
	status["INBOX.Sent"] = sent
	refresh(1, 104)
	if sent := moveRows(t, m, "Отправленные"); len(sent) != 1 || sent[0].Subject != "Replacement" {
		t.Fatalf("stale secondary folder after UID replacement: %+v", sent)
	}

	// A delivery after the probe exceeds the merged page. Even a cold
	// regular pass must drain the remaining UID in this same call.
	m = account(t, dir)
	m.discardGmailCheckpoint()
	fixture.count.Add(201)
	refresh(201, 305)
	if _, reason := m.readGmailCheckpoint(); reason != "missing" || !m.stats.GmailUncached {
		t.Fatal("cached an out-of-date server reply")
	}
	demoView(t, m, "Letter 302", false, false, 1, 2)
	label.ModSeq++
	label.Count += 201
	label.Next += 201
	status[refreshSource] = label
	refresh(0, 305)
	if _, reason := m.readGmailCheckpoint(); reason != "" {
		t.Fatal("checkpoint not rebuilt")
	}
	cancelled := func(ctx context.Context) *gmailCheck {
		m.CancelSync()
		return probe(ctx)
	}
	checkError(t, m.syncPage("127.0.0.1", listener.Addr().(*net.TCPAddr).Port, "username", "password", fullInbox, cancelled), "cancelled")
	if _, reason := m.readGmailCheckpoint(); reason != "missing" {
		t.Fatal("reused cancelled check")
	}
}
