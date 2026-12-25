package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"kotletter/transport/mailcore"
)

// One extra read-only connection for the visible profile, regardless of
// the number of accounts or folders. IDLE connections remain independent.
type LiveFolder struct {
	m             *Mailbox
	ctx           context.Context
	cancel        context.CancelFunc
	signal        chan struct{}
	mu            sync.Mutex
	view          *mailcore.LiveView
	last, catalog time.Time
}

func (m *Mailbox) signalLocked() chan struct{} {
	if m.liveSignal == nil {
		m.liveSignal = make(chan struct{}, 1)
	}
	return m.liveSignal
}

func (m *Mailbox) NewLiveFolder() *LiveFolder {
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	defer m.mu.Unlock()
	return &LiveFolder{m: m, ctx: ctx, cancel: cancel, signal: m.signalLocked()}
}
func (l *LiveFolder) Wake() {
	select {
	case l.signal <- struct{}{}:
	default:
	}
}
func (l *LiveFolder) Cancel() { l.cancel() }
func (l *LiveFolder) Connect(host string, port int, login, password string) error {
	if !validConnection(host, port, login, password) {
		return errors.New("invalid")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view != nil || l.ctx.Err() != nil {
		return errors.New("cancelled")
	}
	v, err := mailcore.OpenLiveView(l.ctx, host, port, login, password)
	if err != nil {
		return errors.New("network")
	}
	l.view = v
	return nil
}

// Wait in Go so unsolicited IDLE activity interrupts the 6 s fallback.
// Coalesce bursts from bulk edits and never open a socket per message.
func (l *LiveFolder) AwaitTick() error {
	if l.ctx.Err() != nil {
		return errors.New("cancelled")
	}
	if l.last.IsZero() {
		return nil
	}
	select {
	case <-l.ctx.Done():
		return errors.New("cancelled")
	case <-l.signal:
	case <-time.After(time.Until(l.last.Add(6 * time.Second))):
	}
	select {
	case <-l.ctx.Done():
		return errors.New("cancelled")
	case <-time.After(time.Until(l.last.Add(450 * time.Millisecond))):
		return nil
	}
}

type liveBox struct {
	valid                uint32
	total                int
	delimiter            string
	selected, selectable bool
	uids                 []uint32
}
type liveRow struct {
	id         int64
	remote     string
	valid, uid uint32
	old, next  mailcore.LiveFlags
}

func (l *LiveFolder) read(local string, ids string) (map[string]*liveBox, []liveRow, error) {
	db, err := l.m.readOnlyDB()
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(l.ctx, `SELECT f.remote, f.valid, f.delimiter, f.selectable, f.selected,
 coalesce(i.history+i.incoming,-1),f.local FROM folders f LEFT JOIN inventory i USING(remote) WHERE f.present`)
	if err != nil {
		return nil, nil, err
	}
	boxes := map[string]*liveBox{}
	for rows.Next() {
		var name, path string
		var b liveBox
		if err := rows.Scan(&name, &b.valid, &b.delimiter, &b.selectable, &b.selected, &b.total, &path); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if b.selected && b.selectable && path == local && b.valid > 0 && b.total >= 0 {
			b.uids = []uint32{}
		}
		boxes[name] = &b
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()
	rows, err = db.QueryContext(l.ctx, `SELECT m.id,m.remote,m.valid,m.uid,m.seen,coalesce(i.marked,0)
 FROM json_each(?) j CROSS JOIN messages m ON m.id=j.value LEFT JOIN importance i ON i.message=m.id
 WHERE m.pending='' AND m.uid>0 AND coalesce(i.dirty,0)=0 AND NOT EXISTS (SELECT 1 FROM seen_queue WHERE message=m.id)`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var messages []liveRow
	for rows.Next() {
		var row liveRow
		if err := rows.Scan(&row.id, &row.remote, &row.valid, &row.uid, &row.old.Seen, &row.old.Important); err != nil {
			return nil, nil, err
		}
		box := boxes[row.remote]
		if box != nil && box.selected && box.selectable && box.valid == row.valid && box.total >= 0 {
			box.uids = append(box.uids, row.uid)
			messages = append(messages, row)
		}
	}
	return boxes, messages, rows.Err()
}

// 0 unchanged, 1 applied new flags, 2 reconcile membership or folder tree.
// A malformed or partial FETCH never means "read", "deleted" or "not starred".
func (l *LiveFolder) Check(local string, data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var ids []int64
	if l.view == nil || len(data) > 4096 || json.Unmarshal(data, &ids) != nil || len(ids) > 128 {
		return 0, errors.New("invalid")
	}
	boxes, messages, err := l.read(local, string(data))
	if err != nil {
		return 0, errors.New("storage")
	}
	defer func() { l.last = time.Now() }()
	if time.Since(l.catalog) >= 18*time.Second {
		status, err := l.view.Catalog()
		if err != nil {
			return 0, errors.New("network")
		}
		l.catalog = time.Now()
		if len(status) != len(boxes) {
			return 2, nil
		}
		for name, f := range status {
			b := boxes[name]
			if b == nil || b.delimiter != f.Delimiter || b.selectable != f.Selectable {
				return 2, nil
			}
			if b.selected && f.Selectable && f.Valid != 0 && (b.valid != f.Valid || int(f.Count) != b.total) {
				return 2, nil
			}
		}
	}
	changes := []liveRow{}
	for name, b := range boxes {
		if b.uids == nil {
			continue
		}
		result, err := l.view.Flags(name, b.valid, b.total, b.uids)
		if err != nil {
			// A rename or removal can make EXAMINE fail before the next LIST.
			// Confirm it by name and never infer disappearance from a timeout.
			if l.ctx.Err() == nil {
				if list, e := l.view.Catalog(); e == nil {
					if f, ok := list[name]; !ok || !f.Selectable {
						return 2, nil
					}
				}
			}
			return 0, errors.New("network")
		}
		if result == nil {
			return 2, nil
		}
		for _, row := range messages {
			if row.remote != name {
				continue
			}
			v, ok := result[row.uid]
			if ok && row.old != v {
				row.next = v
				changes = append(changes, row)
			}
		}
	}
	if len(changes) > 0 {
		return l.commit(changes)
	}
	return 0, nil
}

func (l *LiveFolder) commit(changes []liveRow) (int, error) {
	if !l.m.beginBatch() {
		return 0, nil
	}
	defer l.m.endBatch()
	if !l.m.beginEdit() {
		return 0, nil
	}
	defer l.m.endEdit()
	db, err := l.m.writeDB()
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(l.ctx, nil)
	if err != nil {
		return 0, errors.New("storage")
	}
	defer tx.Rollback()
	changed := false
	for _, r := range changes {
		// Revalidate both the remote identity and observed values after the
		// network wait. A local edit or mapping change always takes precedence.
		var ready bool
		err = tx.QueryRowContext(l.ctx, `SELECT EXISTS(SELECT 1 FROM messages m
  JOIN folders f ON m.remote=f.remote AND m.valid=f.valid LEFT JOIN importance i ON i.message=m.id
  WHERE m.id=? AND m.remote=? AND m.valid=? AND m.uid=? AND f.present AND f.selected AND f.selectable
  AND m.seen=? AND coalesce(i.marked,0)=? AND m.pending='' AND coalesce(i.dirty,0)=0
  AND NOT EXISTS(SELECT 1 FROM seen_queue WHERE message=m.id))`, r.id, r.remote, r.valid, r.uid, r.old.Seen, r.old.Important).Scan(&ready)
		if err != nil {
			return 0, errors.New("storage")
		}
		if !ready {
			continue
		}
		if r.next.Seen != r.old.Seen {
			if _, err = tx.ExecContext(l.ctx, "UPDATE messages SET seen=? WHERE id=?", r.next.Seen, r.id); err != nil {
				return 0, errors.New("storage")
			}
		}
		if r.next.Important != r.old.Important {
			if _, err = tx.ExecContext(l.ctx, `INSERT INTO importance(message,marked,dirty) VALUES(?,?,0)
   ON CONFLICT(message) DO UPDATE SET marked=excluded.marked`, r.id, r.next.Important); err != nil {
				return 0, errors.New("storage")
			}
		}
		changed = true
	}
	if tx.Commit() != nil {
		return 0, errors.New("storage")
	}
	if changed {
		return 1, nil
	}
	return 0, nil
}

// UnselectedFolders includes newly discovered sources. Discovering a server
// folder must not implicitly enable downloads or override an explicit exclusion.
func (m *Mailbox) UnselectedFolders() ([]byte, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT remote FROM folders WHERE present AND selectable AND NOT selected ORDER BY remote")
	if err != nil {
		return nil, errors.New("storage")
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, errors.New("storage")
		}
		names = append(names, name)
	}
	if rows.Err() != nil {
		return nil, errors.New("storage")
	}
	return json.Marshal(names)
}
