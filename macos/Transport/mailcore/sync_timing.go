package mailcore

import "time"

// One summary per sync. Folder numbers are meaningful only inside that check.
// Neither remote names nor IMAP response text are part of the wire format.
type syncTiming struct {
	Command string `json:"command"`
	Folder  string `json:"folder,omitempty"`
	Index   int    `json:"index"`
	Count   int    `json:"count"`
	TotalMs int64  `json:"totalMs"`
	MaxMs   int64  `json:"maxMs"`
}

type timingKey struct {
	index   int
	command string
}

// Updated only by the sync goroutine, after each operation completes.
type syncTimings struct {
	folders   map[string]int
	positions map[timingKey]int
	rows      []syncTiming
}

func newSyncTimings() *syncTimings {
	return &syncTimings{folders: make(map[string]int), positions: make(map[timingKey]int)}
}

func (t *syncTimings) add(command, name string, started time.Time) {
	if t == nil {
		return
	}
	t.addDuration(command, name, time.Since(started))
}

func (t *syncTimings) addDuration(command, name string, duration time.Duration) {
	ms := duration.Milliseconds()
	index := t.folders[name]
	if name != "" && index == 0 {
		if len(t.rows) >= 512 {
			return
		}
		index = len(t.folders) + 1
		t.folders[name] = index
	}
	key := timingKey{index, command}
	position, ok := t.positions[key]
	if !ok {
		if len(t.rows) >= 512 {
			return
		}
		position = len(t.rows)
		t.positions[key] = position
		t.rows = append(t.rows, syncTiming{Command: command, Folder: folderCategory(name), Index: index})
	}
	row := &t.rows[position]
	row.Count++
	row.TotalMs += ms
	row.MaxMs = max(row.MaxMs, ms)
}
