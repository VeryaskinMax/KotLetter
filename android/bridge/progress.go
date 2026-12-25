package bridge

import (
	"encoding/json"
	"strings"
	"time"
)

type moveCounts struct {
	Moved, Total, Updated, UpdateTotal int
	ElapsedMs                          int64
}

type syncProgress struct {
	Running        bool        `json:"running"`
	Success        bool        `json:"success"`
	Processed      int         `json:"processed"`
	Loaded         int         `json:"loaded"`
	Server         int         `json:"server"`
	ElapsedMs      int64       `json:"elapsedMs"`
	DownloadMs     int64       `json:"downloadMs"`
	Limit          int         `json:"limit"`
	CheckingFolder string      `json:"checkingFolder,omitempty"`
	Folder         string      `json:"folder,omitempty"`
	Diagnostic     string      `json:"diagnostic,omitempty"`
	GmailCheck     string      `json:"gmailCheck,omitempty"`
	GmailUncached  bool        `json:"gmailUncached,omitempty"`
	Interrupted    bool        `json:"interrupted,omitempty"`
	Reconnecting   bool        `json:"reconnecting,omitempty"`
	Move           *moveCounts `json:"move,omitempty"`
	start          time.Time
	previous       int
	moveStart      time.Time
	inbox          *watchCursor
}

// Progress returns only aggregate counters for the active or most recent
// operation. Unknown counts are -1. No network I/O or SQLite lock is needed.
func (m *Mailbox) Progress() []byte {
	m.mu.Lock()
	p := m.stats
	m.mu.Unlock()
	if p.Limit == 0 && p.start.IsZero() {
		p.Loaded, p.Server = -1, -1
	}
	if p.Running && !p.start.IsZero() {
		p.ElapsedMs = time.Since(p.start).Milliseconds()
	}
	data, _ := json.Marshal(p)
	return data
}

func (m *Mailbox) observeProgress(line []byte) {
	// Never export raw IMAP responses, checkpoint data or server text.
	var event struct {
		Diagnostic *struct{ Stage, Command, Reason, Status, Code, Transport, Closure string }
		Progress   *struct {
			Status         string
			Counted        bool
			Total          int
			Skipped        int
			CheckingFolder string
			Folder         string
			Loaded         *int
			Processed      int
			Inbox          *watchCursor
			Move           *moveCounts
			Timings        []struct {
				Command string
				TotalMs int64
			}
		}
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	if d := event.Diagnostic; d != nil {
		var labels []string
		for _, v := range []string{d.Stage, d.Command, d.Reason, d.Status, d.Code, d.Transport, d.Closure} {
			switch v {
			case "sync", "connect", "snapshot", "fetch", "storage", "list", "flags", "move",
				"LIST", "EXAMINE", "SELECT", "STATUS", "UID SEARCH", "UID FETCH", "SEARCH", "FETCH", "STORE", "UID STORE",
				"timeout", "connection", "disconnected", "session", "invalid_response", "imap_no", "imap_bad", "limit",
				"unavailable", "unknown", "denied", "tls", "authentication", "sqlite", "disk_full", "credentials",
				"NO", "BAD", "LIMIT", "OVERQUOTA", "UNAVAILABLE", "EXPIRED", "eof", "closed", "unexpected_eof", "reset":
				labels = append(labels, v)
			}
		}
		m.mu.Lock()
		m.stats.Diagnostic = strings.Join(labels, " / ")
		m.stats.Interrupted = d.Stage == "fetch" && (d.Reason == "session" || d.Reason == "connection" ||
			d.Reason == "disconnected" || d.Reason == "timeout")
		m.mu.Unlock()
	}
	if event.Progress == nil {
		return
	}
	p := event.Progress
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Move != nil {
		if m.stats.Move == nil || m.stats.Move.UpdateTotal == 0 && p.Move.UpdateTotal > 0 {
			m.stats.moveStart = time.Now()
		}
		p.Move.ElapsedMs = time.Since(m.stats.moveStart).Milliseconds()
		m.stats.Move = p.Move
		return
	}
	if p.Timings != nil {
		// This is a separate terminal timing report. Its other counters are
		// zero-valued. DOWNLOAD includes fetching, MIME parsing and storage.
		for _, row := range p.Timings {
			if row.Command == "DOWNLOAD" {
				m.stats.DownloadMs += row.TotalMs
			}
		}
		return
	}
	if p.Status != "" || p.Loaded == nil {
		return
	}
	m.stats.Loaded = *p.Loaded
	m.stats.Folder = p.Folder
	m.stats.CheckingFolder = p.CheckingFolder
	// The last saved snapshot supersedes any partial cursor (including
	// when the core explicitly omits it after an incomplete import).
	m.stats.inbox = p.Inbox
	if p.Counted {
		// mailcore deducts skipped UIDs for its progress indicator. The
		// Android counter shows the raw total with skips reported separately.
		m.stats.Server = p.Total + p.Skipped
	} else if p.Inbox != nil && m.stats.Limit != fullInbox {
		m.stats.Server = int(p.Inbox.Count)
	}
	// A retry starts a new pass at zero. Count inserts from both passes.
	if p.Processed < m.stats.previous {
		m.stats.previous = 0
	}
	m.stats.Processed += p.Processed - m.stats.previous
	m.stats.previous = p.Processed
}
