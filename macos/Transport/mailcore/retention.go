package mailcore

import (
	"database/sql"
	"slices"
	"strings"
	"time"
)

// Each setting has its own generation (Unix milliseconds). A change on one
// device must not reuse an observation made under a different policy.
type CleanupPolicy struct {
	TrashDays, SpamDays   int
	TrashSince, SpamSince int64
}

func validPeriod(days int, epoch, now int64) bool {
	return days > 0 && days <= 3650 && epoch > 0 && epoch <= now
}

const eligible = ` FROM messages m JOIN folders f ON m.remote=f.remote AND m.valid=f.valid
 WHERE f.present AND f.selected AND f.selectable AND upper(f.remote)<>'INBOX'
 AND f.local=? AND coalesce(m.local_override,f.local)=f.local
 AND m.pending='' AND m.valid>0 AND m.uid>0`
const dayMillis = int64(86400000)

type cleanupRule struct {
	role  string
	days  int
	epoch int64
}

func (p CleanupPolicy) rules() []cleanupRule {
	return []cleanupRule{{systemFolders[4], p.TrashDays, p.TrashSince}, {systemFolders[3], p.SpamDays, p.SpamSince}}
}

// A server revision alone cannot establish whether a local deadline has passed.
func (p CleanupPolicy) NeedsSync(db *sql.DB, now int64) bool {
	for _, rule := range p.rules() {
		if !validPeriod(rule.days, rule.epoch, now) {
			continue
		}
		var work bool
		err := db.QueryRow("SELECT EXISTS(SELECT 1"+eligible+` AND NOT EXISTS(SELECT 1 FROM cleanup_clock k
 WHERE k.message=m.id AND k.role=f.local AND k.remote=m.remote AND k.valid=m.valid AND k.uid=m.uid AND k.epoch=? AND k.observed>?))`, rule.role, rule.epoch, now-int64(rule.days)*dayMillis).Scan(&work)
		if err != nil || work {
			return true
		}
	}
	return false
}

// Never infer time in a folder from Date or INTERNALDATE. Even ancient mail
// gets a full grace period on arrival, remapping, or re-enabling the option.
func (s *store) expired(rule cleanupRule, now int64) ([]trashItem, error) {
	if !validPeriod(rule.days, rule.epoch, now) {
		return nil, nil
	}
	var out []trashItem
	err := transaction(s.DB, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS cleanup_clock(message INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
 role TEXT NOT NULL, remote TEXT NOT NULL, valid INTEGER NOT NULL, uid INTEGER NOT NULL, epoch INTEGER NOT NULL, observed INTEGER NOT NULL)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM cleanup_clock WHERE role=? AND NOT EXISTS(SELECT 1`+eligible+` AND m.id=cleanup_clock.message)`, rule.role, rule.role); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO cleanup_clock SELECT m.id,f.local,m.remote,m.valid,m.uid,?,?`+eligible+`
 ON CONFLICT(message) DO UPDATE SET role=excluded.role,remote=excluded.remote,valid=excluded.valid,uid=excluded.uid,epoch=excluded.epoch,observed=excluded.observed
 WHERE role<>excluded.role OR remote<>excluded.remote OR valid<>excluded.valid OR uid<>excluded.uid OR epoch<>excluded.epoch OR observed>excluded.observed`, rule.epoch, now, rule.role); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT message,remote,valid,uid FROM cleanup_clock WHERE role=? AND epoch=? AND observed BETWEEN ? AND ? ORDER BY remote,uid`, rule.role, rule.epoch, rule.epoch, now-int64(rule.days)*dayMillis)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x trashItem
			if err := rows.Scan(&x.ID, &x.Remote, &x.Valid, &x.UID); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

func (s *store) cleanup(r request, c *mailbox, list []folder) error {
	now := time.Now().UnixMilli()
	for _, rule := range r.Cleanup.rules() {
		items, err := s.expired(rule, now)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			continue
		}
		if err := r.context().Err(); err != nil {
			return err
		}
		c.gmail = nil
		if rule.role == systemFolders[4] {
			r.Trash = items
			if err := s.purge(r, c, func(progress) {}); err != nil {
				return err
			}
			continue
		}
		dest := ""
		for _, f := range list {
			if f.Selected && f.Selectable && f.Local == systemFolders[4] {
				if dest != "" || strings.EqualFold(f.Remote, "INBOX") {
					return notice("Для перемещения нужно однозначное соответствие папке сервера.")
				}
				dest = f.Remote
			}
		}
		if dest == "" {
			return notice("Для перемещения нужно однозначное соответствие папке сервера.")
		}
		before, err := c.snapshot(dest)
		if err != nil {
			return err
		}
		if _, err = s.Exec("INSERT OR REPLACE INTO move_scan VALUES(?,?,?)", dest, before.valid, before.next); err != nil {
			return err
		}
		changed := map[string]bool{dest: true}
		for len(items) > 0 {
			first := items[0]
			var ids []uint32
			for len(items) > 0 && items[0].Remote == first.Remote {
				ids = append(ids, items[0].UID)
				items = items[1:]
			}
			for batch := range slices.Chunk(ids, purgeBatchSize) {
				if err := r.context().Err(); err != nil {
					return err
				}
				if err := c.moveUIDs(first.Remote, first.Valid, batch, dest); err != nil {
					return err
				}
			}
			changed[first.Remote] = true
		}
		if err := s.refreshMoved(r, c, list, func(progress) {}, changed, map[string]uint32{dest: before.next}); err != nil {
			return err
		}
	}
	return nil
}

// Do not replay an uncertain UID MOVE or EXPUNGE in a reconnect loop.
type cleanupError struct{ error }

func (e cleanupError) Unwrap() error { return e.error }
