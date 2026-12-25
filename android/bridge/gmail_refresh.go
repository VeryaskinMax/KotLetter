package bridge

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/emersion/go-imap/client"
)

// A revision is useful only after the core has reconciled the whole profile.
// Sample it BEFORE the full pass: a change during the pass must cause a miss
// on the next check. Never replace the baseline on a hit.
type gmailCheck struct {
	at      time.Time
	account [32]byte
	folders map[string]gmailFolder
}

func gmailHost(host string) bool {
	switch strings.TrimSuffix(strings.ToLower(host), ".") {
	case "imap.gmail.com", "imap.googlemail.com":
		return true
	}
	return false
}

func (s inboxSummary) complete() bool {
	return s.PendingMoves == 0 && s.PendingFlags == 0 && s.downloaded()
}

// Local edits require reconciliation, but do not make an archive incomplete.
func (s inboxSummary) downloaded() bool {
	if s.importing || len(s.Folders) == 0 {
		return false
	}
	for _, f := range s.Folders {
		if f.Validity <= 0 || f.Skipped != 0 || f.Loaded != f.Server {
			return false
		}
	}
	return true
}

func (g *gmailCheck) matches(s inboxSummary) bool {
	if g == nil || !s.complete() {
		return false
	}
	for _, f := range s.Folders {
		r := g.folders[f.Remote]
		if !r.Selectable || r.ModSeq == 0 || r.Next == 0 || int64(r.Valid) != f.Validity ||
			int64(r.Count) != f.Loaded || int64(r.Unseen) != f.Unread {
			return false
		}
	}
	return true
}

// Bind the successful server check to exact local UIDs, flags and mappings.
// Read one WAL snapshot. No body, attachment or credential is retained.
func (m *Mailbox) gmailLocal(s inboxSummary, g *gmailCheck) ([32]byte, bool) {
	var digest [32]byte
	db, err := m.readOnlyDB()
	if err != nil {
		return digest, false
	}
	defer db.Close()
	if queued, err := hasQueuedSent(db); queued || err != nil {
		return digest, false
	}
	tx, err := db.Begin()
	if err != nil {
		return digest, false
	}
	defer tx.Rollback()
	// LIST-STATUS and the core's later LIST are separate observations. A
	// vanished label cannot be allowed to disappear from the local check.
	rows, err := tx.Query("SELECT remote,delimiter,selectable FROM folders WHERE present")
	if err != nil {
		return digest, false
	}
	defer rows.Close()
	listed := 0
	for rows.Next() {
		var name, delimiter string
		var selectable bool
		if rows.Scan(&name, &delimiter, &selectable) != nil {
			return digest, false
		}
		if f, ok := g.folders[name]; !ok || f.Delimiter != delimiter || f.Selectable != selectable {
			return digest, false
		}
		listed++
	}
	if rows.Err() != nil || listed != len(g.folders) {
		return digest, false
	}
	var work bool
	if tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM move_scan) OR EXISTS(SELECT 1 FROM folder_change)
		OR EXISTS(SELECT 1 FROM initial_import) OR EXISTS(SELECT 1 FROM seen_queue)
		OR EXISTS(SELECT 1 FROM importance WHERE dirty=1) OR EXISTS(SELECT 1 FROM messages WHERE pending<>'')`).Scan(&work) != nil || work {
		return digest, false
	}
	h := sha256.New()
	for _, f := range s.Folders {
		var ids string
		var count int64
		err := tx.QueryRow(`SELECT count(*),coalesce(group_concat(uid||':'||seen||':'||marked),'') FROM (
			SELECT m.uid,m.seen,coalesce(i.marked,0) AS marked FROM messages m INDEXED BY message_sync_state
			LEFT JOIN importance i ON i.message=m.id
			WHERE m.remote=? AND m.valid=? ORDER BY m.uid)`, f.Remote, f.Validity).Scan(&count, &ids)
		if err != nil || count != f.Loaded {
			return digest, false
		}
		fmt.Fprintf(h, "%q %q %d ", f.Remote, f.Local, f.Validity)
		io.WriteString(h, ids)
		io.WriteString(h, "\n")
	}
	h.Sum(digest[:0])
	return digest, true
}

func checkGmail(ctx context.Context, host string, port int, login, password string) *gmailCheck {
	g := &gmailCheck{at: time.Now(), account: sha256.Sum256([]byte(fmt.Sprintf("%s:%d\x00%s", host, port, login)))}
	err := withReadSession(ctx, host, port, login, password, 35*time.Second, func(c *client.Client) error {
		var err error
		g.folders, err = gmailStatus(c)
		return err
	})
	if err != nil {
		return nil // The existing worker owns retries and error classification.
	}
	return g
}

// Only fixed reason codes cross the bridge. Never expose the IMAP reply,
// folder names or the checkpoint itself to diagnostics.
func (m *Mailbox) gmailDecision(current *gmailCheck, before inboxSummary) string {
	if before.PendingMoves != 0 || before.PendingFlags != 0 {
		return "pending"
	}
	if !before.complete() {
		return "incomplete"
	}
	if current == nil {
		return "unavailable"
	}
	if !current.matches(before) {
		return "mismatch"
	}
	saved, reason := m.readGmailCheckpoint()
	if reason != "" {
		return reason
	}
	want := m.gmailFingerprint(current, saved.Started)
	if saved.Server != want.Server {
		return "server"
	}
	if saved.Revisions != want.Revisions {
		return "revision"
	}
	if digest, ok := m.gmailLocal(before, current); !ok || digest != saved.Local {
		return "local"
	}
	return "unchanged"
}

func (m *Mailbox) reuseGmail(current *gmailCheck, before inboxSummary) bool {
	reason := m.gmailDecision(current, before)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stats.GmailCheck = reason
	if reason != "unchanged" {
		return false
	}
	// IDLE still needs the INBOX cursor from this authenticated check.
	in := current.folders["INBOX"]
	m.stats.Loaded, m.stats.Server = int(before.Loaded), int(before.Server)
	m.stats.inbox = &watchCursor{in.Valid, in.Next, in.Count}
	return true
}
