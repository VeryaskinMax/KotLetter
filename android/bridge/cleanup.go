package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Keep the selection inside the profile handle. IDs and UIDVALIDITY values
// never cross the UI boundary, and arrivals after confirmation are excluded.
type FolderCleanup struct {
	mailbox *Mailbox
	folder  string
	items   []byte
	count   int
	deleted atomic.Int64
}

func (m *Mailbox) PrepareCleanup(folder string) (*FolderCleanup, error) {
	if !accountID.MatchString(filepath.Base(m.root)) {
		return nil, errors.New("invalid")
	}
	plan := &FolderCleanup{mailbox: m, folder: folder}
	if strings.TrimSpace(folder) == "" || folder == "Черновики" {
		return nil, errors.New("invalid")
	}
	fields := map[string]any{"action": "folderTrashIDs", "folder": folder}
	if folder == "Корзина" {
		fields = map[string]any{"action": "trashItems", "group": true}
	}
	data, err := execute(m.root, fields)
	if err != nil {
		return nil, err
	}
	var items []json.RawMessage
	if json.Unmarshal(data, &items) != nil {
		return nil, errors.New("storage")
	}
	plan.items, plan.count = data, len(items)
	return plan, nil
}

func (p *FolderCleanup) Count() int     { return p.count }
func (p *FolderCleanup) Deleted() int64 { return p.deleted.Load() }

func (p *FolderCleanup) QueueToTrash() error {
	if p.folder == "Корзина" || p.folder == "Черновики" || p.count == 0 {
		return errors.New("invalid")
	}
	m := p.mailbox
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := execute(m.root, map[string]any{"action": "folderTrash", "folder": p.folder, "target": "Корзина", "ids": json.RawMessage(p.items)})
	return err
}

func (p *FolderCleanup) PurgeTrash(host string, port int, login, password string) error {
	if p.folder != "Корзина" || p.count == 0 || !validConnection(host, port, login, password) {
		return errors.New("invalid")
	}
	m := p.mailbox
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	fields := connection(host, port, login, password)
	fields["action"], fields["trash"] = "purge", json.RawMessage(p.items)
	_, err := executeContext(context.Background(), m.root, fields, func(line []byte) {
		var event struct {
			Progress struct{ Purge *struct{ Deleted int64 } }
		}
		if json.Unmarshal(line, &event) == nil && event.Progress.Purge != nil {
			p.deleted.Store(event.Progress.Purge.Deleted)
		}
	})
	return err
}
