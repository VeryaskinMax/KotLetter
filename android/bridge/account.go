package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"kotletter/transport/mailcore"
)

var accountID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ExistingAccount opens a handle without preparing INBOX, creating a
// directory or activating the profile. Counters still uses mode=ro.
func ExistingAccount(filesDir, profileID string) (*Mailbox, error) {
	if !filepath.IsAbs(filesDir) || filepath.Clean(filesDir) != filesDir || !accountID.MatchString(profileID) {
		return nil, errors.New("invalid")
	}
	accounts := filepath.Join(filesDir, "accounts")
	root := filepath.Join(accounts, profileID)
	mail := filepath.Join(root, "mail")
	for _, path := range []string{accounts, root, mail} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return nil, errors.New("storage")
		}
	}
	if info, err := os.Lstat(filepath.Join(mail, profileID+".sqlite")); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("storage")
	}
	box := &Mailbox{root: root}
	box.resumeParts()
	return box, nil
}

// OpenAccount takes a fresh Android-generated UUID for each new account.
// The encrypted account record owns this identifier and the IMAP settings.
// No credentials are kept in Mailbox or in the local mail database.
func OpenAccount(filesDir, profileID string) (*Mailbox, error) {
	if !filepath.IsAbs(filesDir) || filepath.Clean(filesDir) != filesDir || !accountID.MatchString(profileID) {
		return nil, errors.New("invalid")
	}
	accounts := filepath.Join(filesDir, "accounts")
	root := filepath.Join(accounts, profileID)
	for _, path := range []string{accounts, root} {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return nil, errors.New("storage")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return nil, errors.New("storage")
		}
	}
	if err := prepareInbox(root); err != nil {
		return nil, errors.New("storage")
	}
	box := &Mailbox{root: root}
	box.resumeParts()
	return box, nil
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// SyncPreview retains the short initial preview for INBOX-only clients.
func (m *Mailbox) SyncPreview(host string, port int, login, password string) (bool, error) {
	if err := m.syncPage(host, port, login, password, 5, nil); err != nil {
		return false, err
	}
	raw, err := m.Inbox("", false, false)
	if err != nil {
		return false, err
	}
	var view struct{ Page struct{ Remaining int } }
	if err := json.Unmarshal(raw, &view); err != nil {
		return false, errors.New("storage")
	}
	return view.Page.Remaining > 0, nil
}

// SyncInbox authenticates over implicit TLS and reconciles the first INBOX page.
func (m *Mailbox) SyncInbox(host string, port int, login, password string) error {
	return m.syncPage(host, port, login, password, pageSize, nil)
}

// SyncMore explicitly extends the ordinary 100-message window to the latest
// 200. Cached messages count toward this limit, including after interruption.
func (m *Mailbox) SyncMore(host string, port int, login, password string) error {
	return m.syncPage(host, port, login, password, extendedSize, nil)
}

const (
	fullInbox   = -1
	largeBodies = -2
)

// SyncAll reconciles every selected mailbox with committed rows. A cancelled import
// leaves the core's initial_import marker for the next explicit SyncAll.
func (m *Mailbox) SyncAll(host string, port int, login, password string) error {
	return m.SyncWithRules(host, port, login, password, nil, true)
}

// SyncWithRules binds one immutable rule snapshot to this particular run.
func (m *Mailbox) SyncWithRules(host string, port int, login, password string, rules []byte, full bool) error {
	if !full {
		return m.syncPageRules(host, port, login, password, pageSize, nil, rules, mailcore.CleanupPolicy{})
	}
	return m.SyncWithCleanup(host, port, login, password, rules, 0, 0, 0, 0)
}

func (m *Mailbox) SyncWithCleanup(host string, port int, login, password string, rules []byte, trashDays, spamDays, trashSince, spamSince int64) error {
	if trashDays < 0 || spamDays < 0 || trashDays > 3650 || spamDays > 3650 {
		return errors.New("invalid")
	}
	policy := mailcore.CleanupPolicy{TrashDays: int(trashDays), SpamDays: int(spamDays), TrashSince: trashSince, SpamSince: spamSince}
	var probe func(context.Context) *gmailCheck
	if gmailHost(host) {
		probe = func(ctx context.Context) *gmailCheck {
			return checkGmail(ctx, host, port, login, password)
		}
	}
	return m.syncPageRules(host, port, login, password, fullInbox, probe, rules, policy)
}

// SyncLarge is a separate, explicit user action. A periodic SyncAll never
// restores large bodies. CancelSync stops before the next atomic restore.
func (m *Mailbox) SyncLarge(host string, port int, login, password string) error {
	return m.syncPage(host, port, login, password, largeBodies, nil)
}

func (m *Mailbox) syncPage(host string, port int, login, password string, size int, probe func(context.Context) *gmailCheck) error {
	return m.syncPageRules(host, port, login, password, size, probe, nil, mailcore.CleanupPolicy{})
}

func (m *Mailbox) syncPageRules(host string, port int, login, password string, size int, probe func(context.Context) *gmailCheck, rules []byte, policy mailcore.CleanupPolicy) error {
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return errors.New("busy")
	}
	m.stats = syncProgress{Limit: size, Loaded: -1, Server: -1}
	if !accountID.MatchString(filepath.Base(m.root)) || !validConnection(host, port, login, password) {
		m.mu.Unlock()
		return errors.New("invalid")
	}
	full := size == fullInbox
	large := size == largeBodies
	timeout := 5 * time.Minute
	if full || large {
		timeout = 6 * time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.cancel = cancel
	m.stats.Running = true
	m.mu.Unlock()
	var elapsed int64
	var success, importing bool
	defer func() {
		cancel()
		if !success && probe != nil {
			m.discardGmailCheckpoint()
		}
		m.mu.Lock()
		m.stats.Running = false
		m.stats.Success = success
		m.stats.ElapsedMs = elapsed
		// DOWNLOAD only covers the first page of initial_import. Report no
		// partial duration as a rate for the entire archive. ElapsedMs is exact.
		if importing {
			m.stats.DownloadMs = 0
		}
		m.cancel = nil
		m.mu.Unlock()
	}()

	before, err := m.readSummary(false)
	if err != nil {
		return err
	}
	if before.PendingMoves != 0 && !full && !large {
		// MOVE needs a current snapshot of each participating mailbox.
		return errors.New("move_pending")
	}
	window := 0
	var revision *gmailCheck
	start := time.Now()
	m.mu.Lock()
	m.stats.start = start
	m.mu.Unlock()
	if full {
		if probe != nil {
			if before.complete() {
				revision = probe(ctx)
			}
			if ctx.Err() != nil {
				elapsed = time.Since(start).Milliseconds()
				return errors.New("cancelled")
			}
			needsCleanup := false
			if policy.TrashDays > 0 || policy.SpamDays > 0 {
				db, err := m.readOnlyDB()
				if err != nil {
					return err
				}
				needsCleanup = policy.NeedsSync(db, time.Now().UnixMilli())
				db.Close()
			}
			if !needsCleanup && m.reuseGmail(revision, before) {
				elapsed = time.Since(start).Milliseconds()
				if ctx.Err() != nil {
					return errors.New("cancelled")
				}
				success = true
				return nil
			}
			// Never let an interrupted reconciliation leave a usable old
			// checkpoint. Only a complete, successful pass can publish one.
			m.discardGmailCheckpoint()
		}
		// A complete archive needs no preliminary STATUS per folder.
		// If mail arrives during the pass, finish any backlog below.
		size, window = extendedSize, math.MaxInt
		importing = before.importing || before.Loaded < before.Server || before.Server < 0
		if len(before.Folders) > 1 {
			window = extendedSize // bound INTERNALDATE lookups in merged folders
			importing = !before.downloaded()
		}
		if importing && !before.importing {
			if err := m.startImport(); err != nil {
				return err
			}
		}
	} else if !large && before.importing {
		// A normal refresh must never resume a paused full download.
		return errors.New("busy")
	}

	// Keep the verified directory open until the core finishes. It checks
	// the identity independently before writing any MIME attachments.
	dir, err := os.Open(m.root)
	if err != nil {
		return errors.New("storage")
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return errors.New("storage")
	}
	st := info.Sys().(*syscall.Stat_t)
	fields := connection(host, port, login, password)
	if err := attachRules(fields, rules, before, false); err != nil {
		return err
	}
	if full && !importing {
		fields["cleanup"] = policy
	}
	if full && before.PendingMoves > 0 {
		m.trackMoves(fields)
	}
	fields["attachmentRoot"] = map[string]any{"device": int64(st.Dev), "inode": uint64(st.Ino)}
	if large {
		err = m.restoreLarge(ctx, before, fields)
	} else {
		fields["action"], fields["folder"], fields["inboxOnly"] = "sync", "Входящие", !full
		fields["page"], fields["size"], fields["window"] = 1, size, window
		fields["retrySkipped"], fields["measureSync"] = full, true
		// The core first reconciles remote flags, then sends only the queued
		// +/-FLAGS.SILENT changes. A second snapshot confirms the writes and
		// releases their queue entries. Never spin on a server ignoring STORE
		// or on edits arriving near the end of this sync.
		for confirming := false; ; {
			err = m.syncCommand(ctx, fields, before, full && importing && !confirming)
			delete(fields, "move")
			if err != nil || confirming || ctx.Err() != nil {
				break
			}
			// A regular sync limits arrivals outside the visible folder to
			// 200. Reconcile a larger delivery or a mailbox reset immediately.
			if full && !importing {
				m.mu.Lock()
				backlog := m.stats.Loaded < m.stats.Server
				m.mu.Unlock()
				if backlog {
					if err = m.startImport(); err != nil {
						break
					}
					importing = true
					continue
				}
			}
			var pending bool
			pending, err = m.hasPendingFlags()
			if err != nil || !pending {
				break
			}
			confirming = true
		}
	}
	elapsed = time.Since(start).Milliseconds()
	if full {
		// The core throttles progress updates to every ten commits. On pause
		// or interruption, read the exact durable count after the worker exits.
		after, readErr := m.readSummary(false)
		if readErr == nil {
			m.mu.Lock()
			m.stats.Loaded, m.stats.Server = int(after.Loaded), int(after.Server)
			m.mu.Unlock()
			// An OK without a change to the source UID set is not a
			// confirmation. Keep the queue until IMAP agrees or the user
			// explicitly cancels a rejected move.
			if after.PendingMoves != 0 && (err == nil || err.Error() == "sync") {
				err = errors.New("move_sync")
			}
			if err == nil && revision != nil && ctx.Err() == nil && !m.saveGmailCheckpoint(revision, after) {
				m.mu.Lock()
				m.stats.GmailUncached = true
				m.mu.Unlock()
			}
		} else if err == nil {
			err = readErr
		}
	}
	switch ctx.Err() {
	case context.Canceled:
		return errors.New("cancelled")
	case context.DeadlineExceeded:
		return errors.New("timeout")
	}
	if err != nil {
		return err
	}
	success = true
	return nil
}

func (m *Mailbox) startImport() error {
	list, err := savedFolders(m.root)
	if err != nil {
		return err
	}
	return confirmFolders(m.root, list, true)
}

// Keep a progressing initial import in the same Android service when an IMAP
// session drops. Do not replay draft submission, MOVE, or a flag confirmation.
// A completed page restores the retry budget. Otherwise the fifth drop
// would stop even a large archive making steady progress. The enclosing
// context still limits the whole import, including reconnects, to six hours.
func (m *Mailbox) syncCommand(ctx context.Context, fields map[string]any, before inboxSummary, importing bool) error {
	retries := 0
	pageStart := before.Loaded
	for {
		raw, err := executeContext(ctx, m.root, fields, m.observeProgress)
		if err == nil && string(raw) != "true" {
			return errors.New("sync")
		}
		if !importing || err == nil || ctx.Err() != nil ||
			(err.Error() != "network" && err.Error() != "timeout") {
			return err
		}
		m.mu.Lock()
		interrupted, total := m.stats.Interrupted, m.stats.Server
		m.mu.Unlock()
		if !interrupted {
			return err
		}
		next, ok := m.resumePoint(before, int64(total))
		if !ok {
			return err
		}
		if next.Loaded-pageStart >= extendedSize {
			retries = 0
			pageStart = next.Loaded
		}
		if retries >= 4 || !m.waitForImport(ctx, next, (2*time.Second)<<retries) {
			return err
		}
		retries++
		before = next
	}
}

func (m *Mailbox) resumePoint(before inboxSummary, total int64) (inboxSummary, bool) {
	if before.PendingMoves != 0 || before.PendingFlags != 0 {
		return inboxSummary{}, false
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return inboxSummary{}, false
	}
	defer db.Close()
	next, err := readSummary(db, false)
	if err != nil || !next.importing || next.Loaded <= before.Loaded ||
		next.PendingMoves != 0 || next.PendingFlags != 0 || next.Loaded+next.Skipped >= total {
		return inboxSummary{}, false
	}
	queued, err := hasQueuedSent(db)
	return next, err == nil && !queued
}

func (m *Mailbox) waitForImport(ctx context.Context, next inboxSummary, delay time.Duration) bool {
	m.mu.Lock()
	m.stats.Loaded = int(next.Loaded)
	m.stats.Reconnecting = true
	m.mu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stats.Reconnecting = false
	if ctx.Err() != nil {
		return false
	}
	m.stats.previous = 0
	m.stats.Interrupted = false
	m.stats.Diagnostic = ""
	return true
}

// CancelSync may be called from another thread. Wait for the call to return
// before deleting the profile or starting another sync.
func (m *Mailbox) CancelSync() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
}

// Map only the core's classified diagnostics. Never expose IMAP text through JNI.
func syncError(stage, command, reason string) error {
	switch {
	case reason == "tls" || command == "TLS":
		return errors.New("tls")
	case reason == "timeout":
		return errors.New("timeout")
	case reason == "authentication" || reason == "credentials" || reason == "denied":
		return errors.New("authentication")
	case reason == "sqlite" || reason == "disk_full" || stage == "storage":
		return errors.New("storage")
	case stage == "connect" || reason == "connection" || reason == "disconnected" || reason == "session":
		return errors.New("network")
	default:
		return errors.New("sync")
	}
}
