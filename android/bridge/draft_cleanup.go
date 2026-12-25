package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// The editor may still need a part before autosave, or after another window
// drops its last persisted reference. IMAP can publish bytes before its
// SQLite commit. Track both across all handles for the same account.
type partActivity struct {
	sync.Mutex
	active, editors int
	generation      uint64
	dirty           atomic.Bool
	collecting      sync.Mutex
	resume          sync.Once
}

type DraftEditor struct {
	once sync.Once
	box  *Mailbox
}

func (m *Mailbox) resumeParts() {
	p := &m.draftLocks().parts
	p.resume.Do(func() { p.dirty.Store(true); m.cleanParts() })
}

func (m *Mailbox) BeginDraftEdit() *DraftEditor {
	m.startParts(true)
	return &DraftEditor{box: m}
}

// Close may do disk I/O. Android releases the editor on its IO dispatcher.
func (e *DraftEditor) Close() { e.once.Do(func() { e.box.endParts(true) }) }

func (m *Mailbox) startParts(editor bool) {
	p := &m.draftLocks().parts
	p.Lock()
	if editor {
		p.editors++
	}
	p.active++
	p.generation++
	p.Unlock()
}

func (m *Mailbox) endParts(editor bool) {
	p := &m.draftLocks().parts
	p.Lock()
	if editor {
		p.editors--
	}
	p.active--
	idle := p.active == 0
	p.Unlock()
	if idle {
		m.cleanParts()
	}
}

// Direct bridge callers can still retry a failed first save. Only
// editor-scoped imports have a known end to their in-memory lifetime.
func (m *Mailbox) trackImport(token string) error {
	p := &m.draftLocks().parts
	p.Lock()
	editing := p.editors > 0
	p.Unlock()
	if !editing {
		return nil
	}
	return m.queueParts([]draftPart{{Token: token}})
}

const dropPrefix = ".drop-part-"

// Persist only content tokens, never picker paths or filenames. A marker
// precedes the change, so interruption on either side is safe to retry.
func (m *Mailbox) queueParts(files []draftPart) error {
	if len(files) == 0 {
		return nil
	}
	path, err := m.draftDir()
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return errDraftStorage
	}
	defer dir.Close()
	for _, file := range files {
		if _, err := m.draftPath(file.Token); err != nil {
			return errDraftStorage
		}
		name := dropPrefix + file.Token
		f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(err) {
			info, err := dir.Lstat(name)
			if err != nil || !validPart(info) || info.Size() != 0 {
				return errDraftStorage
			}
		} else if err != nil || f.Close() != nil {
			return errDraftStorage
		}
		p := &m.draftLocks().parts
		p.Lock()
		p.generation++
		p.dirty.Store(true)
		p.Unlock()
	}
	return nil
}

// Scan message references without blocking SMTP, autosave, or network I/O.
// If any mailcore command or editor started during the scan, discard the
// snapshot. Only the final local file checks and unlinks need exclusivity.
func (m *Mailbox) cleanParts() {
	l := m.draftLocks()
	p := &l.parts
	if !p.dirty.Load() || !p.collecting.TryLock() {
		return
	}
	defer p.collecting.Unlock()
	p.Lock()
	gen, busy := p.generation, p.active != 0
	p.Unlock()
	if busy {
		return
	}
	if !l.operation.TryLock() {
		return
	}
	if !l.files.TryLock() {
		l.operation.Unlock()
		return
	}
	l.files.Unlock()
	l.operation.Unlock()
	dir, err := m.draftDirectory(false)
	if err != nil {
		return
	}
	if dir == "" {
		p.Lock()
		if gen == p.generation {
			p.dirty.Store(false)
		}
		p.Unlock()
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	pending := map[string]bool{}
	for _, entry := range entries {
		token, ok := strings.CutPrefix(entry.Name(), dropPrefix)
		if !ok {
			continue
		}
		if _, err := m.draftPath(token); err != nil {
			return
		}
		info, err := entry.Info()
		if err != nil || !validPart(info) || info.Size() != 0 {
			return
		}
		pending[token] = true
	}
	if len(pending) > 0 && !m.checkMessageParts(pending) {
		return
	}
	if !l.operation.TryLock() {
		return
	}
	defer l.operation.Unlock()
	if !l.files.TryLock() {
		return
	}
	defer l.files.Unlock()
	if len(pending) > 0 && !m.checkDraftParts(dir, pending) {
		return
	}
	p.Lock()
	defer p.Unlock()
	if p.active != 0 || gen != p.generation {
		return
	}
	for token, drop := range pending {
		if drop && !m.unlinkPart(token) {
			return
		}
		if err := os.Remove(filepath.Join(dir, dropPrefix+token)); err != nil {
			return
		}
	}
	p.dirty.Store(false)
}

func (m *Mailbox) checkMessageParts(pending map[string]bool) bool {
	db, err := m.readOnlyDB()
	if err != nil {
		return false
	}
	defer db.Close()
	if queued, err := hasQueuedSent(db); err != nil || queued {
		return false
	}
	rows, err := db.Query(`SELECT json_extract(a.value,'$.Key')
 FROM messages m, json_each(m.content,'$.Files') a
 WHERE a.type!='null' OR a.key IS NOT NULL`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if rows.Scan(&key) != nil {
			return false
		}
		if pending[key] {
			pending[key] = false
		}
	}
	return rows.Err() == nil
}

func (m *Mailbox) checkDraftParts(dir string, pending map[string]bool) bool {
	protect := func(d mobileDraft, _ int64) error {
		wire, err := m.wireDraft(d)
		if err != nil || wire.revision() != d.Revision {
			return errDraftStorage
		}
		for _, f := range d.Files {
			if _, err := m.draftPath(f.Token); err != nil {
				return err
			}
			if pending[f.Token] {
				pending[f.Token] = false
			}
		}
		return nil
	}
	if m.eachDraft(protect) != nil {
		return false
	}
	backups := filepath.Join(dir, "draft-backups")
	info, err := os.Lstat(backups)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil || !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(backups)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		n := len(name) - 37 // archiveDraft appends "-" and a new UUID
		if !ok || n <= 0 || name[n] != '-' || !validDraftKey(name[:n]) || !accountID.MatchString(name[n+1:]) {
			return false
		}
		d, err := readDraftFile(filepath.Join(backups, entry.Name()), name[:n])
		if err != nil || protect(d, 0) != nil {
			return false
		}
	}
	return true
}

func (m *Mailbox) unlinkPart(token string) bool {
	dir, key, err := m.draftPartDirectory(token, false)
	if err != nil {
		return false
	}
	defer dir.Close()
	info, err := dir.Lstat(key)
	return os.IsNotExist(err) || err == nil && validPart(info) && dir.Remove(key) == nil
}

// A previous cleanup may have found a live IMAP copy. Journal its parts
// again before APPEND/retirement removes the old UID from messages. Match
// the entire IMAP identity, including the mailbox and its UIDVALIDITY.
func (m *Mailbox) queueLinkedParts() error {
	db, err := m.readOnlyDB()
	if err != nil {
		return errDraftStorage
	}
	defer db.Close()
	rows, err := db.Query(`SELECT DISTINCT json_extract(a.value,'$.Key')
 FROM draft_links d JOIN messages m USING(remote,valid,uid),
 json_each(m.content,'$.Files') a WHERE a.type!='null' OR a.key IS NOT NULL`)
	if err != nil {
		return errDraftStorage
	}
	defer rows.Close()
	var parts []draftPart
	for rows.Next() {
		var key string
		if rows.Scan(&key) != nil {
			return errDraftStorage
		}
		if _, err := m.draftPath(key); err != nil || strings.Contains(key, ".") {
			continue
		}
		parts = append(parts, draftPart{Token: key})
	}
	if rows.Err() != nil {
		return errDraftStorage
	}
	return m.queueParts(parts)
}
