package bridge

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// The foreground and background services use separate handles. Keep the
// source selection and destination mapping stable until the core commits its
// single batch transaction. In particular, don't cancel a pending move after
// the sync has already read its UID and before it has sent the MOVE command.
// The existing single-flag path can still edit during a long-running import.
var activeBatches sync.Map

// Keep the flag check and the MOVE enqueue in order even across two UI
// handles for the same account. Network sync must not hold this local gate.
var activeEdits sync.Map

func (m *Mailbox) beginEdit() bool {
	_, busy := activeEdits.LoadOrStore(m.root, struct{}{})
	return !busy
}

func (m *Mailbox) endEdit() { activeEdits.Delete(m.root) }

func (m *Mailbox) beginBatch() bool {
	_, busy := activeBatches.LoadOrStore(m.root, struct{}{})
	return !busy
}

func (m *Mailbox) endBatch() { activeBatches.Delete(m.root) }

// BatchMove stages exact message IDs in the shared core's durable UID MOVE
// queue. Moving to Корзина is the only delete action; no EXPUNGE fallback.
func (m *Mailbox) BatchMove(source, target string, ids []byte) error {
	if strings.TrimSpace(target) == "" || target == source || target == "Черновики" {
		return errors.New("move_target")
	}
	return m.applyBatch(source, target, ids, "batchMove", false)
}

// CancelMoves clears local requests only. It never tries to reverse a move
// on the server, which might have already accepted it before disconnection.
func (m *Mailbox) CancelMoves(source string, ids []byte) error {
	return m.applyBatch(source, source, ids, "batchMove", false)
}

// BatchSeen changes only the selected messages, not their entire threads.
func (m *Mailbox) BatchSeen(source string, ids []byte, seen bool) error {
	return m.applyBatch(source, "", ids, "batchSeen", seen)
}

// BatchImportant uses explicit values so retries cannot invert a flag.
func (m *Mailbox) BatchImportant(source string, ids []byte, flagged bool) error {
	return m.applyBatch(source, "", ids, "setImportant", flagged)
}

func (m *Mailbox) applyBatch(source, target string, data []byte, action string, value bool) error {
	var ids []int64
	if strings.TrimSpace(source) == "" || source == "Черновики" ||
		json.Unmarshal(data, &ids) != nil || len(ids) == 0 {
		return errors.New("invalid")
	}
	keys := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id == 0 || keys[id] {
			return errors.New("invalid")
		}
		keys[id] = true
	}
	// A flag edit uses the same durable SQLite queues as SetSeen and
	// SetImportant. Only MOVE and its cancellation require network exclusion.
	if action == "batchMove" {
		if !m.beginBatch() {
			return errors.New("busy")
		}
		defer m.endBatch()
	}
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	m.mu.Lock()
	defer m.mu.Unlock()
	db, err := m.readOnlyDB()
	if err != nil {
		return err
	}
	defer db.Close()
	cancel := action == "batchMove" && source == target
	var locals []string
	local, err := hasLocalFolders(db)
	if err != nil {
		return errors.New("storage")
	}
	var targetCount int
	if action == "batchMove" {
		err = db.QueryRow(`SELECT count(*) FROM folders
			WHERE selected AND present AND selectable AND local=? AND local NOT IN (SELECT source FROM folder_routes)`, target).Scan(&targetCount)
		if err != nil {
			return errors.New("storage")
		}
		if targetCount == 0 && !cancel {
			var available bool
			if local {
				if db.QueryRow("SELECT EXISTS(SELECT 1 FROM android_local_folders WHERE path=?)", target).Scan(&available) != nil {
					return errors.New("storage")
				}
			}
			if available {
				locals = []string{target}
			}
		}
		if targetCount != 1 && !cancel && len(locals) == 0 {
			return errors.New("move_target")
		}
	}
	// Never submit a partial selection when a stale row disappeared, a
	// mapping changed or a linked draft moved outside its original folder.
	// The core explicitly pins new, unrouted INBOX mail to Входящие.
	placement := `m.local_override IS NULL OR (m.remote='INBOX' AND f.local='Входящие' AND m.local_override=f.local)`
	if local {
		placement += ` OR EXISTS(SELECT 1 FROM android_local_folders WHERE path=m.local_override)
			OR EXISTS(SELECT 1 FROM folder_routes WHERE target=m.local_override)
			OR (m.local_override<>f.local AND EXISTS(SELECT 1 FROM folders t
				WHERE t.local=m.local_override AND t.selected AND t.present AND t.selectable))`
	}
	rows, err := db.Query(`SELECT m.id,m.pending,coalesce(i.marked,0),
		coalesce(i.dirty,0) OR EXISTS (SELECT 1 FROM seen_queue q WHERE q.message=m.id)
		FROM json_each(?) j CROSS JOIN messages m ON m.id=j.value
		JOIN folders f ON f.remote=m.remote AND m.valid=f.valid
		LEFT JOIN importance i ON i.message=m.id
		WHERE coalesce(m.local_override,f.local)=? AND f.local<>'Черновики' AND f.selected AND f.present AND f.selectable
		AND m.uid BETWEEN 1 AND 4294967295 AND m.valid BETWEEN 1 AND 4294967295
		AND (`+placement+`)
		AND NOT EXISTS (SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
			AND (d.uid=m.uid OR d.pending_uid=m.uid OR
			(d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID'))))`, string(data), source)
	if err != nil {
		return errors.New("storage")
	}
	defer rows.Close()
	changes := ids[:0]
	for rows.Next() {
		var id int64
		var pending string
		var important, dirty bool
		if rows.Scan(&id, &pending, &important, &dirty) != nil {
			return errors.New("storage")
		}
		if pending != "" && !cancel {
			return errors.New("move_pending")
		}
		if cancel && pending == "" {
			return errors.New("stale")
		}
		// STORE may return OK without applying a flag. A MOVE gives the
		// letter a new UID, discarding any unconfirmed source flag edits.
		if action == "batchMove" && !cancel && dirty {
			return errors.New("flags_pending")
		}
		delete(keys, id)
		if action == "setImportant" && important == value {
			continue
		}
		changes = append(changes, id)
	}
	if rows.Err() != nil {
		return errors.New("storage")
	}
	if len(keys) != 0 {
		return errors.New("stale")
	}
	if len(changes) == 0 {
		return nil
	}
	if cancel {
		// Returning a queued UID to its own source is a local cancellation.
		// Never assign a different server destination to a routed UID.
		return m.cancelPendingMoves(data, len(changes))
	}
	if action == "batchSeen" {
		changes, err = m.readFlagIDs(changes, value)
		if err != nil || len(changes) == 0 {
			return err
		}
	}
	_, err = execute(m.root, map[string]any{
		"action": action, "ids": changes, "localOnly": locals, "target": target, "seen": value, "flagged": value,
	})
	return err
}

func (m *Mailbox) cancelPendingMoves(ids []byte, expected int) error {
	db, err := m.writeDB()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return errors.New("storage")
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE messages SET pending=''
		WHERE pending<>'' AND id IN (SELECT value FROM json_each(?))`, string(ids))
	if err != nil {
		return errors.New("storage")
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(expected) {
		return errors.New("stale")
	}
	if tx.Commit() != nil {
		return errors.New("storage")
	}
	return nil
}
