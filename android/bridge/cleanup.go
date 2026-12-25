package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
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
	switch folder {
	case "Корзина":
		data, err := execute(m.root, map[string]any{"action": "trashItems", "group": true})
		if err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			return nil, errors.New("storage")
		}
		plan.items, plan.count = data, len(items)
	case "Спам":
		db, err := m.readOnlyDB()
		if err != nil {
			return nil, err
		}
		defer db.Close()
		rows, err := db.Query(`SELECT m.id FROM messages m JOIN folders f ON f.remote=m.remote AND f.valid=m.valid
			WHERE f.present AND f.selected AND f.selectable AND f.local=? AND m.local_override IS NULL
			AND m.pending='' AND m.uid>0 AND m.valid>0`, folder)
		if err != nil {
			return nil, errors.New("storage")
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) != nil {
				return nil, errors.New("storage")
			}
			ids = append(ids, id)
		}
		if rows.Err() != nil {
			return nil, errors.New("storage")
		}
		plan.items, _ = json.Marshal(ids)
		plan.count = len(ids)
	default:
		return nil, errors.New("invalid")
	}
	return plan, nil
}

func (p *FolderCleanup) Count() int     { return p.count }
func (p *FolderCleanup) Deleted() int64 { return p.deleted.Load() }

func (p *FolderCleanup) QueueSpam() error {
	if p.folder != "Спам" || p.count == 0 {
		return errors.New("invalid")
	}
	return p.mailbox.BatchMove(p.folder, "Корзина", p.items)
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
