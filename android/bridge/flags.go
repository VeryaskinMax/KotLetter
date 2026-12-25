package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Local commands have no IMAP endpoint, so mailcore cannot infer Gmail
// from the host as it does on the desktop. Use the same durable indicator
// as Android search. Only read flags propagate between matching labels.
func (m *Mailbox) readFlagIDs(ids []int64, seen bool) ([]int64, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, errors.New("storage")
	}
	defer tx.Rollback()
	gmail, err := hasGmailLabels(context.Background(), tx)
	if err != nil {
		return nil, errors.New("storage")
	}
	if !gmail {
		return ids, nil
	}
	// Mirror mailcore.gmailCopy, but do not write to a disabled label, an
	// obsolete UID generation, a draft, or a copy staged for MOVE.
	raw, _ := json.Marshal(ids)
	rows, err := tx.Query(`SELECT id FROM messages WHERE seen<>?2 AND id IN (
		SELECT value FROM json_each(?1)
		UNION SELECT x.id FROM json_each(?1) j
		JOIN messages m ON m.id=j.value JOIN folders f ON f.remote=m.remote
		JOIN messages x INDEXED BY gmail_identity ON x.thread=m.thread AND x.stamp=m.stamp
		JOIN folders xf ON xf.remote=x.remote
		WHERE x.remote<>m.remote AND x.sender=m.sender AND x.subject=m.subject
		AND coalesce(x.local_override,xf.local)=coalesce(m.local_override,f.local)
		AND json_extract(x.content,'$.MessageID')=nullif(json_extract(m.content,'$.MessageID'),'')
		AND x.pending='' AND `+currentMessage("m", "f")+` AND `+currentMessage("x", "xf")+`
		AND NOT EXISTS(SELECT 1 FROM draft_links d WHERE d.remote=x.remote AND d.valid=x.valid
			AND (d.uid=x.uid OR d.pending_uid=x.uid OR
			(d.pending_mid<>'' AND d.pending_mid=json_extract(x.content,'$.MessageID')))))`, string(raw), seen)
	if err != nil {
		return nil, errors.New("storage")
	}
	defer rows.Close()
	var result []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			return nil, errors.New("storage")
		}
		result = append(result, id)
	}
	if rows.Err() != nil {
		return nil, errors.New("storage")
	}
	return result, nil
}

type messageFlags struct {
	Seen, Flagged bool
	Pending       string `json:",omitempty"`
}

// MessageFlags refreshes the reader without fetching or decoding message bodies.
func (m *Mailbox) MessageFlags(id int64) ([]byte, error) {
	f, err := m.currentFlags(id)
	if err != nil {
		return nil, err
	}
	return json.Marshal(f)
}

func (m *Mailbox) currentFlags(id int64) (messageFlags, error) {
	var f messageFlags
	db, err := m.readOnlyDB()
	if err != nil {
		return f, err
	}
	defer db.Close()
	err = db.QueryRow(`SELECT m.seen, coalesce(i.marked,0), m.pending FROM messages m
		JOIN folders f ON f.remote=m.remote AND f.valid=m.valid
		LEFT JOIN importance i ON i.message=m.id
		WHERE m.id=? AND f.selected AND f.present AND f.selectable
		  AND m.uid>0 AND m.valid>0`, id).Scan(&f.Seen, &f.Flagged, &f.Pending)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errors.New("stale")
	}
	if err != nil {
		return f, errors.New("storage")
	}
	return f, nil
}

// SetImportant sets an explicit value so replaying an action cannot invert it.
func (m *Mailbox) SetImportant(id int64, flagged bool) error {
	return m.setFlag(id, "setImportant", flagged)
}

// SetSeen updates the local read flag and the core's persistent change queue.
func (m *Mailbox) SetSeen(id int64, seen bool) error {
	return m.setFlag(id, "batchSeen", seen)
}

func (m *Mailbox) setFlag(id int64, action string, value bool) error {
	// Serialize local edits and configuration on the UI handle. A sync uses its
	// own handle. The core commits the value and its queue entry atomically and
	// derives IDs from remote, UIDVALIDITY and UID, so a stale action can never
	// target a replacement message on the same server UID.
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.demo() {
		f, err := m.currentFlags(id)
		if err != nil {
			return err
		}
		if f.Pending != "" {
			return errors.New("move_pending")
		}
		if action == "setImportant" && f.Flagged == value {
			return nil
		}
	}
	fields := map[string]any{"action": action, "ids": []int64{id}}
	if action == "batchSeen" {
		fields["seen"] = value
		if !m.demo() {
			ids, err := m.readFlagIDs([]int64{id}, value)
			if err != nil || len(ids) == 0 {
				return err
			}
			fields["ids"] = ids
		}
	} else {
		fields["flagged"] = value
	}
	if _, err := execute(m.root, fields); err != nil {
		return err
	}
	// A simultaneous server snapshot may have removed the row. The core's
	// batch operations deliberately ignore missing IDs, unlike UI actions.
	if !m.demo() {
		_, err := m.currentFlags(id)
		return err
	}
	return nil
}

// Count messages, not operations. A single mail can have both flags queued.
const pendingMessages = `SELECT message FROM seen_queue
	UNION SELECT message FROM importance WHERE dirty=1`

func (m *Mailbox) hasPendingFlags() (bool, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return false, err
	}
	defer db.Close()
	var pending bool
	if db.QueryRow(`SELECT EXISTS(SELECT 1 FROM seen_queue)
		OR EXISTS(SELECT 1 FROM importance WHERE dirty=1)`).Scan(&pending) != nil {
		return false, errors.New("storage")
	}
	return pending, nil
}

// The core flushes queued writes independently of folder selection. Don't
// silently keep writing to a folder the user has explicitly disabled.
func (m *Mailbox) checkPendingFolders(list []folder) error {
	db, err := m.readOnlyDB()
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT DISTINCT m.remote FROM messages m
		JOIN (` + pendingMessages + `) p ON p.message=m.id`)
	if err != nil {
		return errors.New("storage")
	}
	defer rows.Close()
	selected := make(map[string]string, len(list))
	active := make(map[string]int)
	for _, f := range list {
		if f.Selected && f.Selectable {
			selected[f.Remote] = strings.TrimSpace(f.Local)
			active[selected[f.Remote]]++
		}
	}
	for rows.Next() {
		var remote string
		if rows.Scan(&remote) != nil {
			return errors.New("storage")
		}
		if selected[remote] == "" {
			return errors.New("flags_pending")
		}
	}
	if rows.Err() != nil {
		return errors.New("storage")
	}
	// MOVE persists a local destination, unlike flag writes, which only
	// require the source UID. Never allow a remap to redirect a queued MOVE.
	moves, err := db.Query(`SELECT DISTINCT m.remote,src.local,m.pending,coalesce(dest.remote,'')
		FROM messages m JOIN folders src ON m.remote=src.remote
		LEFT JOIN folders dest ON dest.local=m.pending AND dest.selected AND dest.selectable AND dest.present
		WHERE m.pending<>''`)
	if err != nil {
		return errors.New("storage")
	}
	defer moves.Close()
	for moves.Next() {
		var remote, source, target, dest string
		if moves.Scan(&remote, &source, &target, &dest) != nil {
			return errors.New("storage")
		}
		if selected[remote] != source || selected[dest] != target || active[target] != 1 {
			return errors.New("move_pending")
		}
	}
	if moves.Err() != nil {
		return errors.New("storage")
	}
	return m.checkPendingSentFolder(db, list)
}
