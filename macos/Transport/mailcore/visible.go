package mailcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"time"
)

const (
	visibleInterval        = 6 * time.Second
	visibleCatalogInterval = 18 * time.Second
	visibleHintDelay       = 450 * time.Millisecond
)

// Only the normal sync may change membership, download messages or run rules.
// This worker keeps one connection and one SQLite handle for the current view.
// Never take the profile lock, create a mailbox, or open an attachment store.
func watchVisible(r request, report func(progress)) (bool, error) {
	if !filepath.IsAbs(r.Root) || !profileKey.MatchString(r.Profile) || len(r.IDs) > 128 {
		return false, errors.New("invalid visible view")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(r.Root, "mail", r.Profile+".sqlite")}
	db, err := sql.Open("kotletter-sqlite3", u.String()+"?mode=rw&_busy_timeout=500&_foreign_keys=on&_txlock=immediate")
	if err != nil {
		return false, err
	}
	defer db.Close()
	conn, err := db.Conn(r.context())
	if err != nil {
		return false, err
	}
	defer conn.Close()
	view, err := openLiveView(r)
	if err != nil {
		return false, err
	}
	defer view.Close()
	return followVisible(r, conn, view, report)
}

type visibleSource struct {
	valid                uint32
	count                int
	delimiter            string
	selected, selectable bool
	uids                 []uint32
}
type visibleRow struct {
	id            int64
	uid           uint32
	remote        string
	flags         LiveFlags
	queued, dirty bool
}
type visiblePage struct {
	version  int64
	sources  map[string]*visibleSource
	messages []visibleRow
}

// data_version is meaningful only on the same SQLite connection. A concurrent
// edit, queued MOVE, UIDVALIDITY change, remapping or full sync invalidates the
// entire pass. Never hold even a read transaction across network operations.
func readVisible(ctx context.Context, conn *sql.Conn, local, ids string) (visiblePage, error) {
	page := visiblePage{sources: make(map[string]*visibleSource)}
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&page.version); err != nil {
		return page, err
	}
	rows, err := conn.QueryContext(ctx, `SELECT f.remote, f.local, f.valid, f.delimiter, f.selected, f.selectable,
        coalesce(i.history+i.incoming,-1) FROM folders f LEFT JOIN inventory i USING(remote) WHERE f.present`)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, path string
		var b visibleSource
		if err := rows.Scan(&name, &path, &b.valid, &b.delimiter, &b.selected, &b.selectable, &b.count); err != nil {
			return page, err
		}
		if b.selected && b.selectable && path == local && b.valid != 0 && b.count >= 0 {
			b.uids = []uint32{}
		}
		page.sources[name] = &b
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	// Keep dirty rows in the probe. A matching reply can confirm a previous
	// local push without a five-minute wait. A mismatch must preserve intent.
	rows, err = conn.QueryContext(ctx, `SELECT m.id,m.remote,m.valid,m.uid,m.seen,coalesce(i.marked,0),
        EXISTS(SELECT 1 FROM seen_queue WHERE message=m.id),coalesce(i.dirty,0)
        FROM json_each(?) j CROSS JOIN messages m ON m.id=j.value LEFT JOIN importance i ON i.message=m.id
        WHERE m.pending='' AND m.uid>0`, ids)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var row visibleRow
		var valid uint32
		if err := rows.Scan(&row.id, &row.remote, &valid, &row.uid, &row.flags.Seen, &row.flags.Important, &row.queued, &row.dirty); err != nil {
			return page, err
		}
		b := page.sources[row.remote]
		if b != nil && b.selected && b.selectable && b.valid == valid && valid != 0 && b.count >= 0 {
			b.uids = append(b.uids, row.uid)
			page.messages = append(page.messages, row)
		}
	}
	return page, rows.Err()
}

func (page visiblePage) changedCatalog(status map[string]GmailFolder) bool {
	if len(page.sources) != len(status) {
		return true
	}
	for name, f := range status {
		b := page.sources[name]
		if b == nil || b.delimiter != f.Delimiter || b.selectable != f.Selectable {
			return true
		}
		if b.selected && f.Selectable && f.Valid != 0 && (b.valid != f.Valid || b.count != int(f.Count)) {
			return true
		}
	}
	return false
}

type visibleChange struct {
	id                           int64
	flags                        LiveFlags
	seen, important, confirmSeen bool
}

// Accept a different value only for clean rows. A queued value can only
// be acknowledged, never changed by an older remote response.
func acceptVisibleFlag(local, remote, pending bool) bool {
	if pending {
		return local == remote
	}
	return local != remote
}

func (page visiblePage) check(view *LiveView, catalog bool) ([]visibleChange, bool, error) {
	if catalog {
		status, err := view.Catalog()
		if err != nil {
			return nil, false, err
		}
		if page.changedCatalog(status) {
			return nil, true, nil
		}
	}
	var changes []visibleChange
	for name, b := range page.sources {
		if b.uids == nil {
			continue
		}
		values, err := view.Flags(name, b.valid, b.count, b.uids)
		if err != nil {
			// EXAMINE can fail after RENAME/DELETE. Verify against LIST and
			// never mistake an interrupted session for a missing mailbox.
			if status, e := view.Catalog(); e == nil && page.changedCatalog(status) {
				return nil, true, nil
			}
			return nil, false, err
		}
		if values == nil {
			return nil, true, nil
		}
		for _, row := range page.messages {
			if row.remote != name {
				continue
			}
			flags, ok := values[row.uid]
			if !ok {
				return nil, true, nil
			}
			// Reconcile independently: a pending star must not block Seen.
			seen := acceptVisibleFlag(row.flags.Seen, flags.Seen, row.queued)
			important := acceptVisibleFlag(row.flags.Important, flags.Important, row.dirty)
			if seen || important {
				changes = append(changes, visibleChange{id: row.id, flags: flags, seen: seen, important: important, confirmSeen: row.queued && seen})
			}
		}
	}
	return changes, false, nil
}

func (page visiblePage) commit(ctx context.Context, conn *sql.Conn, changes []visibleChange) (bool, error) {
	if len(changes) == 0 {
		return false, nil
	}
	tx, err := conn.BeginTx(ctx, nil) // BEGIN IMMEDIATE, held only during these writes
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var version int64
	if err = tx.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version); err != nil {
		return false, err
	}
	if version != page.version {
		return false, nil
	}
	for _, v := range changes {
		if v.seen {
			if v.confirmSeen {
				_, err = tx.ExecContext(ctx, "DELETE FROM seen_queue WHERE message=?", v.id)
			} else {
				_, err = tx.ExecContext(ctx, "UPDATE messages SET seen=? WHERE id=?", v.flags.Seen, v.id)
			}
			if err != nil {
				return false, err
			}
		}
		if v.important {
			if v.flags.Important {
				_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO importance(message,marked,dirty) VALUES(?,1,0)", v.id)
			} else {
				_, err = tx.ExecContext(ctx, "DELETE FROM importance WHERE message=?", v.id)
			}
			if err != nil {
				return false, err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func followVisible(r request, conn *sql.Conn, view *LiveView, report func(progress)) (bool, error) {
	ctx := r.context()
	ids, _ := json.Marshal(r.IDs)
	var catalogAt time.Time
	for {
		page, err := readVisible(ctx, conn, r.Folder, string(ids))
		if err != nil {
			return false, err
		}
		now := time.Now()
		catalog := !now.Before(catalogAt)
		changes, refresh, err := page.check(view, catalog)
		if err != nil || refresh {
			return refresh, err
		}
		if catalog {
			catalogAt = now.Add(visibleCatalogInterval)
		}
		changed, err := page.commit(ctx, conn, changes)
		if err != nil {
			return false, err
		}
		if changed {
			report(progress{VisibleFlags: true})
		}
		last := time.Now()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-r.wake:
			if err := waitForRetry(ctx, time.Until(last.Add(visibleHintDelay))); err != nil {
				return false, err
			}
		case <-time.After(min(visibleInterval, time.Until(catalogAt))):
		}
	}
}
