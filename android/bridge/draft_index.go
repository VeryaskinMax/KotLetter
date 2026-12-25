package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// A UID only identifies a message within one mailbox and UIDVALIDITY.
type draftLink struct {
	remote, digest, mid, sentDigest string
	valid, uid, pendingUID          int64
	retire, queued, sent, present   bool
}

type draftIndex struct {
	links   map[string]draftLink
	sources map[string]draftSource
	box     string // only set when the upload destination is unique
}

type draftSource struct {
	valid    int64
	complete bool
}

const draftFolder = "f.local='Черновики' AND f.selected AND f.selectable AND f.present AND lower(f.remote)!='inbox'"
const draftMessages = ` FROM messages m JOIN folders f ON m.remote=f.remote AND m.valid=f.valid
	WHERE ` + draftFolder + ` AND m.uid>0 AND m.valid>0 AND m.local_override IS NULL AND m.pending=''`

func readDraftIndex(tx *sql.Tx) (draftIndex, error) {
	return readDraftIndexContext(context.Background(), tx)
}

func readDraftIndexContext(ctx context.Context, tx *sql.Tx) (draftIndex, error) {
	index := draftIndex{links: make(map[string]draftLink), sources: make(map[string]draftSource)}
	var queue bool
	if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_drafts')").Scan(&queue) != nil {
		return index, errDraftStorage
	}
	// Folder membership and UIDVALIDITY are per source, even for two
	// remotes presented as one folder. Never mix min(remote) and min(valid).
	sources, err := tx.QueryContext(ctx, `SELECT f.remote,f.valid,
		EXISTS(SELECT 1 FROM inventory i WHERE i.remote=f.remote
		AND NOT EXISTS(SELECT 1 FROM initial_import)
		AND NOT EXISTS(SELECT 1 FROM skipped_fetch WHERE remote=f.remote AND valid=f.valid)
		AND i.history+i.incoming=(SELECT count(*) FROM messages WHERE remote=f.remote AND valid=f.valid))
		FROM folders f WHERE `+draftFolder)
	if err != nil {
		return index, errDraftStorage
	}
	defer sources.Close()
	for sources.Next() {
		var remote string
		var src draftSource
		if sources.Scan(&remote, &src.valid, &src.complete) != nil {
			return index, errDraftStorage
		}
		index.sources[remote] = src
		index.box = remote
	}
	if sources.Err() != nil {
		return index, errDraftStorage
	}
	if len(index.sources) != 1 {
		index.box = ""
	}
	rows, err := tx.QueryContext(ctx, `SELECT key,remote,valid,uid,digest,pending_mid,pending_uid,retire,
		EXISTS(SELECT 1 FROM messages m WHERE m.remote=d.remote AND m.valid=d.valid AND m.uid=d.uid)
		FROM draft_links d`)
	if err != nil {
		return index, errDraftStorage
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var l draftLink
		if rows.Scan(&k, &l.remote, &l.valid, &l.uid, &l.digest, &l.mid, &l.pendingUID, &l.retire, &l.present) != nil || !validDraftKey(k) {
			return index, errDraftStorage
		}
		index.links[k] = l
	}
	if rows.Err() != nil {
		return index, errDraftStorage
	}
	if queue {
		rows, err = tx.QueryContext(ctx, "SELECT draft,digest,stage FROM sent_drafts JOIN sent_queue USING(seq)")
		if err != nil {
			return index, errDraftStorage
		}
		defer rows.Close()
		for rows.Next() {
			var k, digest string
			var stage int
			if rows.Scan(&k, &digest, &stage) != nil || !validDraftKey(k) {
				return index, errDraftStorage
			}
			l := index.links[k]
			l.queued, l.sent, l.sentDigest = true, stage > 0, digest
			index.links[k] = l
		}
		if rows.Err() != nil {
			return index, errDraftStorage
		}
	}
	return index, nil
}

// Use one WAL snapshot for the folder generation, links, SMTP reservations
// and visible server rows, even when a background sync is committing.
func (m *Mailbox) withDraftIndex(fn func(*sql.Tx, draftIndex) error) error {
	db, err := m.readOnlyDB()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return errDraftStorage
	}
	defer tx.Rollback()
	index, err := readDraftIndex(tx)
	if err != nil {
		return err
	}
	return fn(tx, index)
}

func (l draftLink) editable() error {
	if l.queued {
		return errors.New("pending")
	}
	if l.retire {
		return errDraftChanged
	}
	return nil
}

func (index draftIndex) check(tx *sql.Tx, key string, requireDestination bool) error {
	if !validDraftKey(key) {
		return errors.New("invalid")
	}
	l := index.links[key]
	if err := l.editable(); err != nil {
		return err
	}
	if l.remote != "" {
		src, ok := index.sources[l.remote]
		if !ok || (requireDestination && l.remote != index.box) {
			return errDraftMapping
		}
		if l.valid != src.valid {
			return errDraftChanged
		}
		return nil
	}
	id := serverID(key)
	if id == 0 {
		return nil
	}
	var ok bool
	// Never open a second editor via a cached server copy already owned by
	// another local draft or queued for selective expunge.
	if tx.QueryRow(`SELECT EXISTS(SELECT 1`+draftMessages+` AND m.id=? AND NOT EXISTS(
		SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
		AND (m.uid IN (d.uid,d.pending_uid) OR (d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID')))))`, id).Scan(&ok) != nil {
		return errDraftStorage
	}
	if !ok {
		return errDraftChanged
	}
	if requireDestination && index.box == "" {
		return errDraftMapping
	}
	return nil
}

// Preserve access to the local text even if its original is no longer
// mapped. Sending, deleting and uploading still require a current identity.
func (m *Mailbox) checkEditable(key string, local bool) error {
	return m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		if local {
			return index.links[key].editable()
		}
		return index.check(tx, key, false)
	})
}

func (index draftIndex) checkCurrent(tx *sql.Tx, key string, requireDestination bool) error {
	if err := index.check(tx, key, requireDestination); err != nil {
		return err
	}
	l := index.links[key]
	if l.uid != 0 && !l.present && index.sources[l.remote].complete && l.mid == "" {
		return errDraftChanged
	}
	return nil
}

func (m *Mailbox) checkDraft(key string) error {
	return m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		return index.checkCurrent(tx, key, true)
	})
}

func (m *Mailbox) eachDraft(fn func(mobileDraft, int64) error) error {
	return m.eachDraftContext(context.Background(), fn)
}

func (m *Mailbox) eachDraftContext(ctx context.Context, fn func(mobileDraft, int64) error) error {
	dir, err := m.draftDirectory(false)
	if err != nil || dir == "" {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errDraftStorage
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		key, ok := strings.CutPrefix(entry.Name(), "draft-")
		if !ok || !strings.HasSuffix(key, ".json") {
			continue
		}
		key = strings.TrimSuffix(key, ".json")
		info, err := entry.Info()
		if err != nil || !validDraftKey(key) {
			return errDraftStorage
		}
		d, err := readDraftFile(filepath.Join(dir, entry.Name()), key)
		if err != nil {
			return errDraftStorage
		}
		if err = fn(d, info.ModTime().Unix()); err != nil {
			return err
		}
	}
	return nil
}

type draftPreview struct {
	Key, Revision, To, Subject, Body string
	Date                             int64
	Local, Synced, Pending           bool
	AttachmentCount                  int
}

// Visit the same local and server drafts for the folder list and search.
// A local edit shadows its old server row even when only the latter matches.
func (m *Mailbox) visitDrafts(ctx context.Context, tx *sql.Tx, index draftIndex, add func(draftPreview, string, string)) error {
	local := make(map[string]bool)
	err := m.eachDraftContext(ctx, func(d mobileDraft, date int64) error {
		local[d.Key] = true
		l := index.links[d.Key]
		if l.retire || l.sent {
			return nil
		}
		src, ok := index.sources[l.remote]
		synced := ok && l.uid > 0 && l.digest == d.Revision && l.mid == "" && l.valid == src.valid
		add(draftPreview{d.Key, d.Revision, d.To, d.Subject, d.Body, date, true, synced, l.queued, len(d.Files)}, d.CC, d.From)
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.stamp,m.subject,coalesce(json_extract(m.content,'$.To'),''),
			coalesce(json_extract(m.content,'$.CC'),''),coalesce(json_extract(m.content,'$.Body'),''),
			m.sender,`+attachmentCount+`,coalesce((SELECT d.key FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
			AND (m.uid IN (d.uid,d.pending_uid) OR (d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID')))), '')`+draftMessages)
	if err != nil {
		return errDraftStorage
	}
	defer rows.Close()
	for rows.Next() {
		var p draftPreview
		var id int64
		var cc, sender, linked string
		if rows.Scan(&id, &p.Date, &p.Subject, &p.To, &cc, &p.Body, &sender, &p.AttachmentCount, &linked) != nil {
			return errDraftStorage
		}
		p.Key = "server-" + strconv.FormatInt(id, 10)
		if id == 0 || local[p.Key] || local[linked] || index.links[linked].retire || index.links[linked].sent {
			continue
		}
		p.Synced = true
		p.Pending = index.links[linked].queued
		add(p, cc, sender)
	}
	if rows.Err() != nil {
		return errDraftStorage
	}
	return nil
}

func shortDraft(p draftPreview) draftPreview {
	if len(p.Body) > 200 {
		n := 0
		for pos := range p.Body {
			if n == 200 {
				p.Body = p.Body[:pos]
				break
			}
			n++
		}
	}
	return p
}

func draftBefore(a, b draftPreview) bool {
	if a.Date != b.Date {
		return a.Date > b.Date
	}
	if a.Local != b.Local {
		return a.Local
	}
	return a.Key < b.Key
}

// DraftList lists independent messages, not threads. Only exact UID and
// pending APPEND identities shadow server rows, never matching subjects.
func (m *Mailbox) DraftList(query string) ([]byte, error) {
	locks := m.draftLocks()
	locks.files.Lock()
	defer locks.files.Unlock()
	list := []draftPreview{}
	query = strings.ToLower(strings.TrimSpace(query))
	add := func(p draftPreview, cc, _ string) {
		if query != "" && !strings.Contains(strings.ToLower(p.To+" "+cc+" "+p.Subject+" "+p.Body), query) {
			return
		}
		list = append(list, shortDraft(p))
	}
	err := m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		return m.visitDrafts(context.Background(), tx, index, add)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return draftBefore(list[i], list[j]) })
	return json.Marshal(list)
}
