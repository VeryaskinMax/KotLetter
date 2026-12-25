package bridge

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Workers and editors open separate handles for the same canonical root.
// Keep a stable lock pair per root. Neither an IMAP APPEND nor an SMTP send
// in one account should hold up a different account.
var draftsByRoot sync.Map // root -> *draftLocks

type draftLocks struct {
	parts     partActivity
	operation sync.RWMutex // shared by SMTP and IMAP, exclusive for destructive operations
	upload    sync.Mutex   // one IMAP draft worker per profile
	files     sync.Mutex   // file snapshots and local autosaves
}

func (m *Mailbox) draftLocks() *draftLocks {
	if locks, ok := draftsByRoot.Load(m.root); ok {
		return locks.(*draftLocks)
	}
	locks, _ := draftsByRoot.LoadOrStore(m.root, new(draftLocks))
	return locks.(*draftLocks)
}

// Always acquire operation before files. IMAP releases files before network
// I/O so autosave can still replace a snapshot (mailcore checks its digest).
func (l *draftLocks) lockBoth() {
	l.operation.Lock()
	l.files.Lock()
}

func (l *draftLocks) unlockBoth() {
	l.files.Unlock()
	l.operation.Unlock()
}

// A -> B and B -> A must always acquire the same root first.
func orderedDraftLocks(a, b *Mailbox) (*draftLocks, *draftLocks) {
	if a.root > b.root {
		a, b = b, a
	}
	return a.draftLocks(), b.draftLocks()
}

var (
	errDraftChanged = errors.New("draft_changed")
	errDraftMapping = errors.New("draft_mapping")
	errDraftStorage = errors.New("storage")
)

type draftPart struct {
	Token, Name string
	Size        int64
}

type mobileDraft struct {
	Key, Revision, From, To, CC, Subject, Body, HTML, Parent string
	Refs                                                     []string
	Files                                                    []draftPart
}

// Keep the wire fields and their order identical to mailcore.draft.
// draft_links.digest is SHA-256 of this canonical JSON, excluding mobile UI
// metadata. No filesystem paths can be supplied by the editor.
type wireDraft struct {
	Mailing                                   any
	Filenames                                 map[string]string
	From, To, CC, Subject, Body, HTML, Parent string
	Refs, Paths                               []string
}

type diskDraft struct {
	wireDraft
	Key   string
	Files []draftPart
}

func (w wireDraft) revision() string {
	b, _ := json.Marshal(w)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func serverID(key string) int64 {
	raw, ok := strings.CutPrefix(key, "server-")
	if !ok {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != raw {
		return 0
	}
	return id
}

func validDraftKey(key string) bool {
	return accountID.MatchString(key) || serverID(key) != 0
}

func (m *Mailbox) wireDraft(d mobileDraft) (wireDraft, error) {
	var w wireDraft
	if !validDraftKey(d.Key) || !bareAddress(d.From) {
		return w, errors.New("invalid")
	}
	for _, s := range append([]string{d.To, d.CC, d.Subject, d.Parent}, d.Refs...) {
		if strings.ContainsAny(s, "\r\n\x00") {
			return w, errors.New("invalid")
		}
	}
	if len(d.Files) > composeMaxFiles {
		return w, errOversize
	}
	w.From, w.To, w.CC, w.Subject = d.From, d.To, d.CC, d.Subject
	w.Body, w.HTML, w.Parent = d.Body, d.HTML, d.Parent
	// Kotlin always decodes a missing reference list as an empty array.
	// Do not manufacture a different revision by opening an unchanged draft.
	w.Refs = append([]string{}, d.Refs...)
	w.Filenames = make(map[string]string)
	var total int64
	for _, part := range d.Files {
		path, err := m.draftPath(part.Token)
		if err != nil || part.Name != displayFilename(part.Name) {
			return w, errAttachment
		}
		if _, exists := w.Filenames[path]; exists {
			return w, errors.New("duplicate")
		}
		size, err := m.draftSize(part.Token)
		if err != nil || size != part.Size {
			return w, errAttachment
		}
		if size > composeLimit-total {
			return w, errOversize
		}
		total += size
		w.Paths = append(w.Paths, path)
		w.Filenames[path] = part.Name
	}
	return w, nil
}

func (m *Mailbox) executeDraft(fields map[string]any) ([]byte, error) {
	if !filepath.IsAbs(m.root) || !accountID.MatchString(filepath.Base(m.root)) {
		return nil, errors.New("invalid")
	}
	before, err := os.Lstat(m.root)
	if err != nil || !before.IsDir() {
		return nil, errDraftStorage
	}
	dir, err := os.Open(m.root)
	if err != nil {
		return nil, errDraftStorage
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, before) {
		return nil, errDraftStorage
	}
	st := info.Sys().(*syscall.Stat_t)
	fields["attachmentRoot"] = map[string]any{"device": int64(st.Dev), "inode": uint64(st.Ino)}
	return execute(m.root, fields)
}

func (m *Mailbox) draftDir() (string, error) {
	return m.draftDirectory(true)
}

func (m *Mailbox) draftDirectory(create bool) (string, error) {
	profile := filepath.Base(m.root)
	if !filepath.IsAbs(m.root) || !accountID.MatchString(profile) {
		return "", errors.New("invalid")
	}
	dir := m.root
	for _, parent := range []string{filepath.Dir(dir), dir} {
		if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
			return "", errDraftStorage
		}
	}
	for _, part := range []string{"settings", profile} {
		dir = filepath.Join(dir, part)
		if create {
			if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return "", errDraftStorage
			}
		}
		if info, err := os.Lstat(dir); !create && os.IsNotExist(err) {
			return "", nil
		} else if err != nil || !info.IsDir() {
			return "", errDraftStorage
		}
	}
	return dir, nil
}

func (m *Mailbox) draftPathForKey(key string) (string, error) {
	if !validDraftKey(key) {
		return "", errors.New("invalid")
	}
	dir, err := m.draftDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "draft-"+key+".json"), nil
}

func (m *Mailbox) loadDraft(key string) (mobileDraft, error) {
	path, err := m.draftPathForKey(key)
	if err != nil {
		return mobileDraft{}, err
	}
	return readDraftFile(path, key)
}

func readDraftFile(path, key string) (mobileDraft, error) {
	var d mobileDraft
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return d, os.ErrNotExist
	}
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return d, errDraftStorage
	}
	data, err := os.ReadFile(path)
	var rec diskDraft
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err != nil || decoder.Decode(&rec) != nil || len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 ||
		rec.Key != key || rec.Mailing != nil {
		return d, errDraftStorage
	}
	w := rec.wireDraft
	d = mobileDraft{Key: key, Revision: w.revision(), From: w.From, To: w.To, CC: w.CC, Subject: w.Subject, Body: w.Body, HTML: w.HTML, Parent: w.Parent, Refs: w.Refs, Files: rec.Files}
	return d, nil
}

func writeDraft(path string, rec diskDraft) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".draft-")
	if err != nil {
		return errDraftStorage
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(rec); err != nil || f.Sync() != nil {
		f.Close()
		return errDraftStorage
	}
	if f.Close() != nil || os.Rename(f.Name(), path) != nil {
		return errDraftStorage
	}
	return nil
}

// SaveDraft compares the editor's base revision under the same lock as the
// replacement, so a delayed save cannot overwrite a newer edit or deletion.
func (m *Mailbox) SaveDraft(data []byte) (string, error) {
	defer m.cleanParts()
	var d mobileDraft
	if json.Unmarshal(data, &d) != nil {
		return "", errors.New("invalid")
	}
	locks := m.draftLocks()
	locks.files.Lock()
	defer locks.files.Unlock()
	return m.saveDraftLocked(d)
}

func (m *Mailbox) saveDraftLocked(d mobileDraft) (string, error) {
	w, err := m.wireDraft(d)
	if err != nil {
		return "", err
	}
	old, err := m.loadDraft(d.Key)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := m.checkEditable(d.Key, err == nil); err != nil {
		return "", err
	}
	if old.Revision != d.Revision {
		return "", errDraftChanged
	}
	revision := w.revision()
	if revision == old.Revision {
		return revision, nil
	}
	if old.Revision == "" && serverID(d.Key) != 0 {
		if err := m.rememberServerDraft(d.Key); err != nil {
			return "", err
		}
	}
	path, err := m.draftPathForKey(d.Key)
	if err != nil {
		return "", err
	}
	var removed []draftPart
	for _, part := range old.Files {
		path, _ := m.draftPath(part.Token)
		if _, keep := w.Filenames[path]; !keep {
			removed = append(removed, part)
		}
	}
	if err := m.queueParts(removed); err != nil {
		return "", err
	}
	if err = writeDraft(path, diskDraft{w, d.Key, d.Files}); err != nil {
		return "", err
	}
	return revision, nil
}

func (m *Mailbox) serverDraft(key string) (mobileDraft, error) {
	id := serverID(key)
	if id == 0 {
		return mobileDraft{}, errDraftChanged
	}
	raw, err := m.executeDraft(map[string]any{"action": "editDraft", "id": id})
	if err != nil {
		return mobileDraft{}, err
	}
	var letter struct {
		sourceLetter
		CC, HTML, ParentID string
	}
	if json.Unmarshal(raw, &letter) != nil || letter.ID != id {
		return mobileDraft{}, errDraftChanged
	}
	if letter.NeedsDownload {
		return mobileDraft{}, errors.New("draft_large")
	}
	files, err := m.copyDraftParts(id, letter.Files)
	if err != nil {
		return mobileDraft{}, err
	}
	return mobileDraft{Key: key, From: letter.Address, To: letter.To, CC: letter.CC, Subject: letter.Subject,
		Body: letter.Body, HTML: letter.HTML, Parent: letter.ParentID, Refs: letter.Refs, Files: files}, nil
}

// OpenDraft resolves either a local revision or an actual message in the
// account's mapped Drafts folder. A server key is never an arbitrary UID.
func (m *Mailbox) OpenDraft(key string) ([]byte, error) {
	locks := m.draftLocks()
	locks.files.Lock()
	defer locks.files.Unlock()
	d, err := m.loadDraft(key)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if check := m.checkEditable(key, err == nil); check != nil {
		return nil, check
	}
	if os.IsNotExist(err) {
		d, err = m.serverDraft(key)
		if err != nil {
			return nil, err
		}
	}
	if d.Files == nil {
		d.Files = []draftPart{}
	}
	if d.Refs == nil {
		d.Refs = []string{}
	}
	return json.Marshal(d)
}

func (m *Mailbox) DeleteDraft(key, revision string) error {
	return m.deleteRevisions(map[string]string{key: revision}, true)
}

// DeleteDrafts receives the exact revisions shown when the user selected
// drafts. Reject the entire batch if even one draft changed or was sent.
// These rows are explicitly selected by their original keys. Unlike editor
// operations they never require assigning a new upload destination.
func (m *Mailbox) DeleteDrafts(data []byte) error {
	var selected map[string]string
	if json.Unmarshal(data, &selected) != nil || len(selected) == 0 {
		return errDraftChanged
	}
	return m.deleteRevisions(selected, false)
}

func (m *Mailbox) deleteRevisions(selected map[string]string, requireDestination bool) error {
	defer m.cleanParts()
	locks := m.draftLocks()
	locks.lockBoth()
	defer locks.unlockBoth()
	return m.deleteRevisionsLocked(selected, requireDestination)
}

func (m *Mailbox) deleteRevisionsLocked(selected map[string]string, requireDestination bool) error {
	keys := make([]string, 0, len(selected))
	err := m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		for key, revision := range selected {
			if err := index.checkCurrent(tx, key, requireDestination); err != nil {
				return err
			}
			old, err := m.loadDraft(key)
			if err != nil && !(os.IsNotExist(err) && serverID(key) != 0) {
				return errDraftChanged
			}
			if old.Revision != revision {
				return errDraftChanged
			}
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return m.deleteDraft(keys...)
}

// Persist retirement before removing the files. A crash leaves a tombstone
// for each server draft that prevents re-upload during the next sync.
func (m *Mailbox) deleteDraft(keys ...string) error {
	paths := make([]string, len(keys))
	for i, key := range keys {
		path, err := m.draftPathForKey(key)
		if err != nil {
			return err
		}
		if d, err := m.loadDraft(key); err == nil {
			if err := m.queueParts(d.Files); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		paths[i] = path
	}
	if _, err := m.executeDraft(map[string]any{"action": "retireDrafts", "paths": keys}); err != nil {
		return err
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errDraftStorage
		}
	}
	return nil
}

// MoveAutosave switches the sender of a new unsent message. Hold the same
// locks as SyncDrafts and SMTP until the replacement is durable and the
// original revision is retired. Never transfer a server draft or overwrite
// another editor's changes. An interrupted process can leave a second copy.
func (m *Mailbox) MoveAutosave(target *Mailbox, key, revision string, data []byte) (string, error) {
	var d mobileDraft
	if target == nil || target.root == m.root || !accountID.MatchString(key) || revision == "" ||
		json.Unmarshal(data, &d) != nil || !accountID.MatchString(d.Key) || key == d.Key || d.Revision != "" {
		return "", errors.New("invalid")
	}
	defer m.cleanParts()
	defer target.cleanParts()
	a, b := orderedDraftLocks(m, target)
	a.lockBoth()
	defer a.unlockBoth()
	b.lockBoth()
	defer b.unlockBoth()
	old, err := m.loadDraft(key)
	if err != nil || old.Revision != revision {
		return "", errDraftChanged
	}
	path, err := target.draftPathForKey(d.Key)
	if err != nil {
		return "", err
	}
	next, err := target.saveDraftLocked(d)
	if err != nil {
		return "", err
	}
	if err := m.deleteRevisionsLocked(map[string]string{key: revision}, true); err != nil {
		// This key was fresh, and no sync has observed it yet.
		if target.queueParts(d.Files) != nil {
			return "", errors.New("draft_copy")
		}
		if rollback := os.Remove(path); rollback != nil && !os.IsNotExist(rollback) {
			return "", errors.New("draft_copy")
		}
		return "", err
	}
	return next, nil
}
