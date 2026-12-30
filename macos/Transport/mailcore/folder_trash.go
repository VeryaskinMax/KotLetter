package mailcore

import (
	"database/sql"
	"encoding/json"
	"strings"
)

const (
	trashMapping = notice("В настройках профиля свяжите «Корзину» ровно с одной серверной папкой.")
	trashChanged = notice("Состав писем изменился. Проверьте папку и повторите перемещение.")
	trashFlags   = notice("Сначала синхронизируйте изменения отметок писем в этой папке.")
)

// Only active, movable copies at this exact path. A thread preview can belong
// to another folder. A cached, disabled mailbox can share the same local path.
const folderTrashSource = ` FROM messages m JOIN folders f ON f.remote=m.remote AND f.valid=m.valid
	WHERE f.present AND f.selected AND f.selectable AND f.local<>'Черновики'
	AND coalesce(m.local_override,f.local)=? AND m.pending=''
	AND m.id<>0 AND m.uid BETWEEN 1 AND 4294967295 AND m.valid BETWEEN 1 AND 4294967295
	AND NOT EXISTS (SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
		AND (d.uid=m.uid OR d.pending_uid=m.uid OR
			(d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID'))))`

func checkTrashMapping(tx *sql.Tx, r request) error {
	if strings.TrimSpace(r.Folder) == "" || r.Folder == systemFolders[2] || r.Folder == systemFolders[4] {
		return trashChanged
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM folders WHERE local=? AND selected AND selectable AND present
		AND local NOT IN (SELECT source FROM folder_routes)`, systemFolders[4]).Scan(&n); err != nil {
		return err
	}
	if n != 1 || contains(r.LocalOnly, systemFolders[4]) {
		return trashMapping
	}
	return nil
}

// Snapshot before confirmation. Filters, paging and the current list selection
// never change the scope of a folder command.
func (s *store) folderTrashIDs(r request) ([]int64, error) {
	tx, err := s.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = checkTrashMapping(tx, r); err != nil {
		return nil, err
	}
	where := folderTrashSource
	// Embedded Android requests have no endpoint. Like the Android list, use
	// the account's Gmail identity index to detect duplicate label copies.
	var gmail bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='index' AND name='gmail_identity')").Scan(&gmail); err != nil {
		return nil, err
	}
	if gmail {
		where += " AND " + gmailVisible(` AND xf.present AND xf.selected AND xf.selectable AND xf.valid=x.valid AND xf.local<>'Черновики'`)
	}
	rows, err := tx.Query("SELECT m.id"+where, r.Folder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *store) queueFolderTrash(r request) error {
	if len(r.IDs) == 0 || r.Target != systemFolders[4] {
		return trashChanged
	}
	data, err := json.Marshal(r.IDs)
	if err != nil {
		return err
	}
	ids := string(data)
	return transaction(s.DB, func(tx *sql.Tx) error {
		if err := checkTrashMapping(tx, r); err != nil {
			return err
		}
		// Recheck only confirmed IDs, then enqueue in the same transaction.
		// A new arrival cannot join the batch or invalidate the confirmation.
		var n int
		var dirty bool
		if err := tx.QueryRow(`SELECT count(*), count(*) FILTER (WHERE
			EXISTS(SELECT 1 FROM seen_queue q WHERE q.message=m.id) OR
			EXISTS(SELECT 1 FROM importance i WHERE i.message=m.id AND i.dirty))>0`+
			folderTrashSource+" AND m.id IN (SELECT value FROM json_each(?))", r.Folder, ids).Scan(&n, &dirty); err != nil {
			return err
		}
		if n != len(r.IDs) {
			return trashChanged
		}
		if dirty {
			return trashFlags
		}
		return moveSelection(tx, ids, systemFolders[4], nil)
	})
}
