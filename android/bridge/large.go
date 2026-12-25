package bridge

import (
	"context"
	"errors"
	"time"
)

var errOversize = errors.New("too_large")

// Collect only IDs for the current generation. Close the read transaction
// before any network work so it does not prevent WAL checkpoints.
func (m *Mailbox) largeIDs(ctx context.Context) ([]int64, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT m.id FROM messages m JOIN folders f USING(remote)
		WHERE f.selected AND f.selectable AND f.present
		AND m.valid=f.valid AND m.valid>0 AND m.uid>0
		AND json_extract(m.content,'$.NeedsDownload')=1 ORDER BY m.remote,m.uid DESC`)
	if err != nil {
		return nil, errors.New("storage")
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, errors.New("storage")
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return nil, errors.New("storage")
	}
	return ids, nil
}

func (m *Mailbox) restoreLarge(ctx context.Context, before inboxSummary, fields map[string]any) error {
	m.mu.Lock()
	m.stats.Loaded, m.stats.Server = int(before.Loaded), int(before.Server)
	m.mu.Unlock()
	ids, err := m.largeIDs(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.stats.Limit = len(ids)
	m.mu.Unlock()
	fields["action"] = "restore"
	var issue error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The core rechecks UIDVALIDITY via EXAMINE, uses BODY.PEEK in
		// bounded chunks, and replaces content only for the matching UID.
		// A restore already in flight is non-interruptible by design.
		fields["id"] = id
		started := time.Now()
		raw, err := executeContext(ctx, m.root, fields, nil)
		if errors.Is(err, errOversize) {
			issue = errors.New("restore")
			continue
		}
		if err != nil || string(raw) != "true" {
			return errors.New("restore")
		}
		m.mu.Lock()
		m.stats.Processed++
		m.stats.DownloadMs += time.Since(started).Milliseconds()
		m.mu.Unlock()
	}
	return issue
}
