package main

import (
	"database/sql"
	"encoding/json"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"
)

// Capture remote identities before showing a destructive confirmation. New arrivals
// and replacement mailboxes cannot become targets while the dialog is open.
type trashItem struct {
	ID         int64
	Remote     string
	Valid, UID uint32
}

// A queued move out of Trash takes precedence even before the next IMAP sync.
const trashSource = ` FROM messages m JOIN folders f ON m.remote=f.remote
	WHERE f.present=1 AND f.selected=1 AND f.local=? AND coalesce(m.local_override,f.local)=?
	AND m.pending='' AND m.valid>0 AND m.uid>0`

func (s *store) trashItems(r request) ([]trashItem, error) {
	rows, e := s.Query("SELECT m.id,m.remote,m.valid,m.uid"+trashSource, systemFolders[4], systemFolders[4])
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	selected := map[int64]bool{}
	for _, id := range r.IDs {
		selected[id] = true
	}
	items := []trashItem{}
	for rows.Next() {
		var item trashItem
		if err := rows.Scan(&item.ID, &item.Remote, &item.Valid, &item.UID); err != nil {
			return nil, err
		}
		if r.Group || selected[item.ID] {
			items = append(items, item)
		}
	}
	return items, rows.Err()
}
func (s *store) purge(r request, c *mailbox) error {
	supported, err := c.Support("UIDPLUS")
	if err != nil {
		return err
	}
	if !supported {
		return notice("Сервер не поддерживает выборочное удаление по UID.")
	}
	type box struct {
		remote string
		valid  uint32
	}
	groups := map[box][]uint32{}
	for _, item := range r.Trash {
		var present bool
		err := s.QueryRow("SELECT EXISTS(SELECT 1"+trashSource+" AND m.id=? AND m.remote=? AND m.valid=? AND m.uid=?)", systemFolders[4], systemFolders[4], item.ID, item.Remote, item.Valid, item.UID).Scan(&present)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		key := box{item.Remote, item.Valid}
		groups[key] = append(groups[key], item.UID)
	}
	for key, uids := range groups {
		set := new(imap.SeqSet)
		set.AddNum(uids...)
		box, err := c.Select(key.remote, false)
		if err != nil {
			return err
		}
		if box.UidValidity != key.valid {
			return notice("UIDVALIDITY изменился. Обновите почту перед удалением.")
		}
		if box.ReadOnly {
			return notice("Сервер открыл корзину только для чтения.")
		}
		if err := c.expungeUIDs(set); err != nil {
			return err
		}
		// Commit only after UID EXPUNGE succeeds, including when polling is paused.
		encoded, err := json.Marshal(uids)
		if err != nil {
			return err
		}
		if err = transaction(s.DB, func(tx *sql.Tx) error {
			result, err := tx.Exec("DELETE FROM messages WHERE remote=? AND valid=? AND uid IN (SELECT value FROM json_each(?))", key.remote, key.valid, string(encoded))
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			_, err = tx.Exec("UPDATE inventory SET history=max(0,history-?) WHERE remote=?", n, key.remote)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// Caller verified UIDPLUS, the selected mailbox, write access and UIDVALIDITY.
func (c *mailbox) expungeUIDs(set *imap.SeqSet) error {
	if err := c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); err != nil {
		return err
	}
	cmd := &commands.Uid{Cmd: &imap.Command{Name: "EXPUNGE", Arguments: []interface{}{set}}}
	status, err := c.Execute(cmd, nil)
	if err != nil {
		return err
	}
	return status.Err()
}
