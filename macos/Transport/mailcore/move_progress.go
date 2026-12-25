package mailcore

import (
	"database/sql"
	"time"
)

// Only this operation's rows are counted. The ordinary sync still drains all
// pending moves, including those queued earlier for the same destination.
type ruleMoveBatch struct {
	Target  string
	Total   int
	Pending []int64

	remaining map[int64]bool
	lastEvent time.Time
}

type moveProgress struct {
	Moved, Total, Updated, UpdateTotal int
}

func (b *ruleMoveBatch) capturePending(tx *sql.Tx, ids string) error {
	// Clearing a local override may already have completed part of the batch.
	rows, err := tx.Query(`SELECT m.id FROM json_each(?) j JOIN messages m ON m.id=j.value WHERE m.pending=?`, ids, b.Target)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		b.Pending = append(b.Pending, id)
	}
	return rows.Err()
}

func (b *ruleMoveBatch) begin(report func(progress)) {
	// The same request may reconnect and retry. A row disappearing during
	// reconciliation is not, on its own, confirmation of a successful MOVE.
	if b.remaining == nil {
		b.remaining = make(map[int64]bool, len(b.Pending))
		for _, id := range b.Pending {
			b.remaining[id] = true
		}
	}
	b.update(report, 0, 0)
}

func (b *ruleMoveBatch) confirm(id int64, report func(progress)) {
	if !b.remaining[id] {
		return
	}
	delete(b.remaining, id)
	b.update(report, 0, 0)
}

func (b *ruleMoveBatch) update(report func(progress), updated, updateTotal int) {
	moved := b.Total - len(b.remaining)
	done, total := moved, b.Total
	if updateTotal > 0 {
		done, total = updated, updateTotal
	}
	if done > 1 && done < total && time.Since(b.lastEvent) < 100*time.Millisecond {
		return
	}
	b.lastEvent = time.Now()
	report(progress{Move: &moveProgress{Moved: moved, Total: b.Total, Updated: updated, UpdateTotal: updateTotal}})
}
