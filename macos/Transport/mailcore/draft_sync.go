package mailcore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"
)

// A revision is immutable on IMAP. The old UID remains live until a new
// UID is confirmed. pending_mid survives an interrupted APPEND or EXPUNGE.
type draftLink struct {
	key, box               string
	valid, uid, pendingUID uint32
	digest, mid, next      string
	retire                 bool
}

const draftChanged = notice("Черновик изменился на сервере. Локальная версия сохранена, проверьте обе версии.")
const draftUncertain = notice("Сервер не подтвердил сохранение черновика. Копия осталась на Mac. Повторно проверим её при синхронизации.")
const draftMapping = notice("Черновик сохранён на Mac. Проверьте соответствие папке «Черновики» в настройках профиля.")

type draftMailbox interface {
	draftInventory(string) (uint32, map[uint32]bool, error)
	appendDraft(string, uint32, []byte) (uint32, error)
	recoverDraft(*store, string, uint32, string) (uint32, error)
	removeDraft(string, uint32, uint32) error
}

func (c *mailbox) draftInventory(box string) (uint32, map[uint32]bool, error) {
	ok, e := c.Support("UIDPLUS")
	if e != nil {
		return 0, nil, e
	}
	if !ok {
		return 0, nil, notice("Сервер не поддерживает выборочное удаление версий. Черновики сохранены на Mac.")
	}
	b, e := c.Select(box, true)
	if e != nil {
		return 0, nil, e
	}
	if b.UidValidity == 0 {
		return 0, nil, draftChanged
	}
	ids, e := c.UidSearch(imap.NewSearchCriteria())
	if e != nil {
		return 0, nil, e
	}
	found := make(map[uint32]bool, len(ids))
	for _, id := range ids {
		found[id] = true
	}
	return b.UidValidity, found, nil
}

var appendRefused = notice("Сервер отклонил сохранение черновика. Копия осталась на Mac.")

func (c *mailbox) appendDraft(box string, valid uint32, wire []byte) (uint32, error) {
	status, e := c.Execute(&commands.Append{Mailbox: box, Flags: []string{imap.SeenFlag, imap.DraftFlag}, Date: time.Now(), Message: bytes.NewReader(wire)}, nil)
	if e != nil {
		return 0, e
	}
	if status.Err() != nil {
		return 0, appendRefused
	}
	if strings.EqualFold(string(status.Code), "APPENDUID") && len(status.Arguments) == 2 {
		v, e1 := imap.ParseNumber(status.Arguments[0])
		uid, e2 := imap.ParseNumber(status.Arguments[1])
		if e1 == nil && e2 == nil && v == valid && uid > 0 {
			return uid, nil
		}
	}
	return 0, nil // some servers only acknowledge OK
}
func (c *mailbox) recoverDraft(s *store, box string, valid uint32, mid string) (uint32, error) {
	b, e := c.Select(box, true)
	if e != nil {
		return 0, e
	}
	if b.UidValidity != valid {
		return 0, draftChanged
	}
	// Match the exact random Message-ID, including when SEARCH HEADER is unavailable.
	return c.findSentByUID(s, box, valid, mid)
}
func (c *mailbox) removeDraft(box string, valid, uid uint32) error {
	if valid == 0 || uid == 0 || strings.EqualFold(box, "INBOX") {
		return draftChanged
	}
	b, e := c.Select(box, false)
	if e != nil {
		return e
	}
	if b.ReadOnly || b.UidValidity != valid {
		return draftChanged
	}
	set := new(imap.SeqSet)
	set.AddNum(uid)
	return c.expungeUIDs(set)
}

func (s *store) draftLinks() (map[string]draftLink, error) {
	rows, e := s.Query("SELECT key,remote,valid,uid,digest,pending_mid,pending_uid,pending_digest,retire FROM draft_links")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	links := map[string]draftLink{}
	for rows.Next() {
		var d draftLink
		if e = rows.Scan(&d.key, &d.box, &d.valid, &d.uid, &d.digest, &d.mid, &d.pendingUID, &d.next, &d.retire); e != nil {
			return nil, e
		}
		links[d.key] = d
	}
	return links, rows.Err()
}

func serverDraftID(key string) (int64, bool) {
	if !strings.HasPrefix(key, "server-") {
		return 0, false
	}
	id, e := strconv.ParseInt(strings.TrimPrefix(key, "server-"), 10, 64)
	return id, e == nil && id != 0
}

// Only a locally selected Drafts row can establish an original UID. Never
// accept a UID, filename or local profile key from an untrusted message header.
func bindServerDraft(tx *sql.Tx, key string) error {
	id, ok := serverDraftID(key)
	if !ok {
		return nil
	}
	_, err := tx.Exec("INSERT OR IGNORE INTO draft_links(key,remote,valid,uid) SELECT ?,m.remote,m.valid,m.uid FROM messages m JOIN folders f USING(remote) WHERE m.id=? AND f.local=? AND m.local_override IS NULL AND m.pending='' AND m.valid>0 AND m.uid>0 AND f.selected AND f.present AND f.selectable AND lower(m.remote)!='inbox'", key, id, systemFolders[2])
	return err
}

func (s *store) draftFile(key string) string { return filepath.Join(s.draftDir, "draft-"+key+".json") }
func draftKeyFor(name string) string {
	if !strings.HasPrefix(name, "draft-") || !strings.HasSuffix(name, ".json") {
		return ""
	}
	key := name[6 : len(name)-5]
	if !profileKey.MatchString(key) {
		return ""
	}
	return key
}
func (s *store) diskDraft(key string) (draft, string, error) {
	var d draft
	path := s.draftFile(key)
	info, e := os.Lstat(path)
	if e != nil {
		return d, "", e
	}
	if !info.Mode().IsRegular() {
		return d, "", draftChanged
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return d, "", e
	}
	if e = json.Unmarshal(raw, &d); e != nil {
		return d, "", e
	}
	// Ignore variations in JSON key order from the desktop encoder.
	encoded, e := json.Marshal(d)
	return d, fmt.Sprintf("%x", sha256.Sum256(encoded)), e
}

func (s *store) draftWork() (map[string]draftLink, error) {
	links, e := s.draftLinks()
	if e != nil {
		return nil, e
	}
	entries, e := os.ReadDir(s.draftDir)
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	var bind []string
	for _, entry := range entries {
		key := draftKeyFor(entry.Name())
		if key == "" || !entry.Type().IsRegular() {
			continue
		}
		if _, ok := links[key]; !ok {
			if _, remote := serverDraftID(key); remote {
				bind = append(bind, key)
			}
			links[key] = draftLink{key: key}
		}
	}
	if len(bind) > 0 {
		e = transaction(s.DB, func(tx *sql.Tx) error {
			for _, key := range bind {
				if err := bindServerDraft(tx, key); err != nil {
					return err
				}
			}
			return nil
		})
		if e != nil {
			return nil, e
		}
		updated, e := s.draftLinks()
		if e != nil {
			return nil, e
		}
		for k, v := range updated {
			links[k] = v
		}
	}
	// Sending and saving can overlap. A draft held for an unconfirmed SMTP
	// result must not replace the version that could still be needed.
	var queued bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_drafts')").Scan(&queued); err != nil {
		return nil, err
	}
	if queued {
		rows, err := s.Query("SELECT draft FROM sent_drafts JOIN sent_queue USING(seq)")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			if err = rows.Scan(&key); err != nil {
				return nil, err
			}
			if !links[key].retire {
				delete(links, key)
			}
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return links, nil
}

// The profile writer lock serializes changes. APPEND never runs as part of
// an IDLE notification, an INBOX-only poll, or an SMTP submission.
func (s *store) syncDrafts(owner string, folders []folder, c draftMailbox) error {
	if owner == "" {
		return nil
	}
	links, e := s.draftWork()
	if e != nil {
		return e
	}
	var box string
	for _, f := range folders {
		if f.Local == systemFolders[2] && f.Selected && f.Selectable && !strings.EqualFold(f.Remote, "INBOX") {
			if box != "" {
				return draftMapping
			}
			box = f.Remote
		}
	}
	if box == "" {
		return nil
	}
	var valid uint32
	var present map[uint32]bool
	var first error
	for _, d := range links {
		if d.box != "" && d.box != box {
			if first == nil {
				first = draftMapping
			}
			continue
		}
		var body draft
		var hash string
		if !d.retire {
			body, hash, e = s.diskDraft(d.key)
			if e != nil && !os.IsNotExist(e) {
				if first == nil {
					first = notice("Не удалось прочитать локальный черновик.")
				}
				continue
			}
			if body.Mailing != nil || (hash != "" && !strings.EqualFold(body.From, owner)) {
				continue
			}
			if d.mid == "" && (hash == "" || hash == d.digest) {
				continue
			}
			if _, remote := serverDraftID(d.key); remote && d.valid == 0 {
				if first == nil {
					first = draftChanged
				}
				continue
			}
		}
		if present == nil {
			valid, present, e = c.draftInventory(box)
			if e != nil {
				return e
			}
		}
		if d.valid != 0 && valid != d.valid {
			if first == nil {
				first = draftChanged
			}
			continue
		}
		d.box, d.valid = box, valid
		if err := s.syncOneDraft(c, d, body, hash, present); err != nil {
			if transient(err) {
				return err
			}
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// The embedded Android client checks the current server UID before SMTP.
// Only a replacement of that exact draft can invalidate this check. The
// desktop workers run in separate processes and coordinate through SQLite.
var draftRevisions sync.Map // absolute draft path -> completion channel

// LockDraftRevision serializes in-process UID replacement and submission.
// Call the returned release function once, after the result is durable.
func LockDraftRevision(path string) func() {
	done := make(chan struct{})
	for {
		wait, busy := draftRevisions.LoadOrStore(path, done)
		if !busy {
			return func() {
				draftRevisions.Delete(path)
				close(done)
			}
		}
		<-wait.(chan struct{})
	}
}

func (s *store) syncOneDraft(c draftMailbox, d draftLink, body draft, hash string, present map[uint32]bool) error {
	release := LockDraftRevision(s.draftFile(d.key))
	defer release()
	if d.mid != "" {
		uid := d.pendingUID
		if uid == 0 {
			var err error
			uid, err = c.recoverDraft(s, d.box, d.valid, d.mid)
			if err != nil {
				return err
			}
		} else if !present[uid] {
			return draftChanged
		}
		if uid == 0 {
			return draftUncertain
		}
		if e := s.confirmDraft(c, &d, uid, present); e != nil {
			return e
		}
	}
	if d.retire {
		if d.uid != 0 && present[d.uid] {
			if err := c.removeDraft(d.box, d.valid, d.uid); err != nil {
				return err
			}
			delete(present, d.uid)
		}
		return transaction(s.DB, func(tx *sql.Tx) error {
			if err := forgetDraftUID(tx, d); err != nil {
				return err
			}
			_, err := tx.Exec("DELETE FROM draft_links WHERE key=? AND retire=1", d.key)
			return err
		})
	}
	if hash == "" || d.digest == hash {
		return nil
	}
	if d.uid != 0 && !present[d.uid] {
		return draftChanged
	}
	mid := fmt.Sprintf("<%x@draft.kotletter.invalid>", randomDraftID())
	wire, _, e := buildMessage(body, s.draftOpener(body), mid)
	if e != nil {
		return e
	}
	reserved, e := s.reserveDraftUpload(d, mid, hash)
	if e != nil || !reserved {
		return e
	}
	d.mid, d.next = mid, hash
	uid, e := c.appendDraft(d.box, d.valid, wire)
	if errors.Is(e, appendRefused) {
		if _, err := s.Exec("UPDATE draft_links SET pending_mid='',pending_digest='' WHERE key=? AND pending_mid=?", d.key, mid); err != nil {
			return err
		}
		return e
	}
	if e != nil {
		return e
	}
	if present[uid] {
		return draftChanged
	}
	if uid == 0 {
		uid, e = c.recoverDraft(s, d.box, d.valid, mid)
		if e != nil {
			return e
		}
	}
	if uid == 0 {
		return draftUncertain
	}
	return s.confirmDraft(c, &d, uid, present)
}

// The IMAP worker can scan a draft before SMTP reserves it. Recheck the
// submission and claim the APPEND in one immediate transaction. If APPEND
// wins, recordSent can retire its link. Never hold this transaction over I/O
// to the server or while encoding attachments.
func (s *store) reserveDraftUpload(d draftLink, mid, hash string) (bool, error) {
	var claimed bool
	err := transaction(s.DB, func(tx *sql.Tx) error {
		var linked bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_drafts')").Scan(&linked); err != nil {
			return err
		}
		if linked {
			var sending bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sent_drafts JOIN sent_queue USING(seq) WHERE draft=?)", d.key).Scan(&sending); err != nil || sending {
				return err
			}
		}
		// The editor may have autosaved, changed sender or removed the file.
		if _, current, err := s.diskDraft(d.key); err != nil || current != hash {
			return nil
		}
		result, err := tx.Exec(`INSERT INTO draft_links(key,remote,valid,uid,pending_mid,pending_digest)
			VALUES(?,?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET
			pending_mid=excluded.pending_mid,pending_digest=excluded.pending_digest
			WHERE retire=0 AND pending_mid='' AND remote=excluded.remote AND valid=excluded.valid AND uid=excluded.uid`,
			d.key, d.box, d.valid, d.uid, mid, hash)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		claimed = n == 1
		return err
	})
	return claimed, err
}

func randomDraftID() []byte {
	var token [16]byte
	rand.Read(token[:])
	return token[:]
}

func forgetDraftUID(tx *sql.Tx, d draftLink) error {
	if d.uid == 0 {
		return nil
	}
	_, err := tx.Exec("DELETE FROM messages WHERE remote=? AND valid=? AND uid=?", d.box, d.valid, d.uid)
	return err
}
func (s *store) confirmDraft(c draftMailbox, d *draftLink, uid uint32, present map[uint32]bool) error {
	if uid == 0 || uid == d.uid {
		return draftChanged
	}
	if d.uid != 0 && present[d.uid] {
		// Persist APPENDUID before issuing a second network command. Some
		// providers rewrite Message-ID and EXPUNGE can lose its response.
		if d.pendingUID == 0 {
			res, err := s.Exec("UPDATE draft_links SET pending_uid=? WHERE key=? AND pending_mid=? AND uid=?", uid, d.key, d.mid, d.uid)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return draftChanged
			}
		}
		if e := c.removeDraft(d.box, d.valid, d.uid); e != nil {
			return e
		}
		delete(present, d.uid)
	}
	err := transaction(s.DB, func(tx *sql.Tx) error {
		if err := forgetDraftUID(tx, *d); err != nil {
			return err
		}
		result, e := tx.Exec("UPDATE draft_links SET uid=?,digest=pending_digest,pending_mid='',pending_uid=0,pending_digest='' WHERE key=? AND pending_mid=?", uid, d.key, d.mid)
		if e != nil {
			return e
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return draftChanged
		}
		return nil
	})
	if err == nil {
		present[uid] = true
		d.uid, d.digest, d.mid = uid, d.next, ""
	}
	return err
}

// A different client can send, delete or replace a draft (new UID). Only
// retire an untouched mirror after a fresh search in the same mailbox
// generation. Preserve its bytes outside the active list, never rewrite
// concurrent edits and never infer identity from Subject or To.
func (s *store) reconcileDraftSnapshot(f folder, snap snapshot, editing string) error {
	if snap.reused || snap.valid == 0 || snap.next == 0 || f.Local != systemFolders[2] {
		return nil
	}
	links, e := s.draftLinks()
	if e != nil {
		return e
	}
	present := map[uint32]bool{}
	for _, id := range snap.ids {
		present[id] = true
	}
	var conflict error
	for _, d := range links {
		if d.box != f.Remote || d.uid == 0 || d.retire || d.mid != "" || d.digest == "" {
			continue
		}
		if d.valid != snap.valid {
			conflict = draftChanged
			continue
		}
		if present[d.uid] {
			continue
		}
		if d.key == editing || d.uid >= snap.next || !profileKey.MatchString(d.key) {
			conflict = draftChanged
			continue
		}
		path := s.draftFile(d.key)
		before, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if before != nil {
			if _, hash, err := s.diskDraft(d.key); err != nil || hash != d.digest {
				conflict = draftChanged
				continue
			}
			dir := filepath.Join(s.draftDir, "draft-backups")
			if err = os.MkdirAll(dir, 0700); err != nil {
				return err
			}
			archive := filepath.Join(dir, fmt.Sprintf("%s-%x.json", d.key, randomDraftID()))
			if err = os.Rename(path, archive); err != nil {
				return err
			}
			// Swift saves using atomic replacement. If it won the race, put its
			// version back without ever overwriting another new save.
			after, err := os.Lstat(archive)
			if err != nil || !os.SameFile(before, after) {
				if err = os.Link(archive, path); err != nil && !os.IsExist(err) {
					return err
				}
				conflict = draftChanged
				continue
			}
		}
		if _, e = s.Exec("DELETE FROM draft_links WHERE key=? AND uid=? AND valid=? AND retire=0 AND pending_mid=''", d.key, d.uid, d.valid); e != nil {
			return e
		}
	}
	return conflict
}
