//go:build integration

package bridge

import (
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

type editServer struct {
	backend.Backend
	deny *atomic.Bool
}
type editAccount struct {
	backend.User
	deny *atomic.Bool
}
type editMailbox struct {
	backend.Mailbox
	deny *atomic.Bool
}

func (s editServer) Login(info *imap.ConnInfo, login, password string) (backend.User, error) {
	u, err := s.Backend.Login(info, login, password)
	return editAccount{u, s.deny}, err
}
func (u editAccount) GetMailbox(name string) (backend.Mailbox, error) {
	m, err := u.User.GetMailbox(name)
	return editMailbox{m, u.deny}, err
}
func (m editMailbox) MoveMessages(uid bool, ids *imap.SeqSet, dest string) error {
	if m.deny.Load() {
		return errors.New("test failure after staging")
	}
	if !uid {
		return errors.New("expected UID MOVE")
	}
	if err := m.CopyMessages(true, ids, dest); err != nil {
		return err
	}
	box := m.Mailbox.(*memory.Mailbox)
	box.Messages = slices.DeleteFunc(box.Messages, func(msg *memory.Message) bool { return ids.Contains(msg.Uid) })
	return nil
}

func TestFolderEditServer(t *testing.T) {
	listener := importListener(t)
	if listener == nil {
		return
	}
	port := listener.Addr().(*net.TCPAddr).Port
	const host, user, password = "127.0.0.1", "username", "password"
	be := memory.New()
	u, err := be.Login(nil, user, password)
	moveOK(t, err)
	moveOK(t, u.CreateMailbox("Trash"))
	b, err := u.GetMailbox("INBOX")
	moveOK(t, err)
	b.(*memory.Mailbox).Messages[0].Flags = nil
	var deny atomic.Bool
	srv := server.New(editServer{be, &deny})
	go srv.Serve(listener)
	defer srv.Close()
	raw, err := CheckFolders(host, port, user, password)
	moveOK(t, err)
	var list []folder
	moveOK(t, json.Unmarshal(raw, &list))
	for i := range list {
		list[i].Selected = true
	}
	raw, err = json.Marshal(list)
	moveOK(t, err)
	m, _ := summaryFixture(t)
	moveOK(t, m.ConfigureFolders(raw))
	sync := func() { t.Helper(); moveOK(t, m.SyncAll(host, port, user, password)) }
	sync()
	edit := func(action, path, value string) {
		t.Helper()
		paths, _ := json.Marshal([]string{path})
		moveOK(t, m.EditFolder(host, port, user, password, action, path, value, true, paths))
	}
	edit("create", sourceBox, "Счета")
	const child = "Входящие/Счета"
	inbox := moveRows(t, m, sourceBox)
	moveOK(t, m.BatchMove(sourceBox, child, moveIDs(inbox[0].ID)))
	sync()
	edit("rename", child, "Bills")
	edit("move", "Входящие/Bills", "")
	if rows := moveRows(t, m, "Bills"); len(rows) != 1 || rows[0].Subject != inbox[0].Subject {
		t.Fatal(rows)
	}
	edit("seen", "Bills", "")
	sync()
	// Interrupt the transfer after the original box has been renamed.
	// A normal sync may import the changed catalog, but cannot resume
	// deletion automatically. Only the exact confirmed branch is reusable.
	deny.Store(true)
	raw = []byte(`["Bills"]`)
	checkError(t, m.EditFolder(host, port, user, password, "delete", "Bills", targetBox, true, raw), "move_pending")
	deny.Store(false)
	sync()
	data, err := m.Counters()
	moveOK(t, err)
	var state inboxSummary
	moveOK(t, json.Unmarshal(data, &state))
	if !slices.ContainsFunc(state.Folders, func(f folderSummary) bool { return f.Local == "Bills" }) ||
		len(moveRows(t, m, targetBox)) != 0 {
		t.Fatal(state)
	}
	checkError(t, m.EditFolder(host, port, user, password, "delete", "Bills", sourceBox, true, raw), "move_pending")
	edit("delete", "Bills", targetBox)
	sync()
	if rows := moveRows(t, m, targetBox); len(rows) != 1 || rows[0].Subject != inbox[0].Subject || !rows[0].Seen {
		t.Fatal(rows)
	}
	if rows := moveRows(t, m, sourceBox); len(rows) != len(inbox)-1 {
		t.Fatal(rows)
	}
	list, err = savedFolders(m.root)
	moveOK(t, err)
	for _, f := range list {
		if f.Local == "Bills" || f.Local == child {
			t.Fatal(f)
		}
	}
}
