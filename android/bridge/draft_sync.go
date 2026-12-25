package bridge

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// A successful SMTP commit or explicit retirement may survive a crash
// between updating SQLite and unlinking the local revision. Finish cleanup
// before SyncAll has a chance to drain sent_queue and forget its digest.
func (m *Mailbox) draftWork(owner string) (bool, error) {
	locks := m.draftLocks()
	locks.files.Lock()
	defer locks.files.Unlock()
	work := false
	err := m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		for _, l := range index.links {
			if l.retire || l.mid != "" && !l.queued {
				work = true
			}
		}
		err := m.eachDraft(func(d mobileDraft, _ int64) error {
			l := index.links[d.Key]
			if l.queued && !l.sent {
				return nil
			}
			if l.retire || l.sent {
				path, err := m.draftPathForKey(d.Key)
				if err != nil {
					return err
				}
				if l.sent && l.sentDigest != d.Revision {
					return m.archiveDraft(d.Key)
				}
				if m.queueParts(d.Files) != nil || os.Remove(path) != nil {
					return errDraftStorage
				}
				return nil
			}
			if l.digest == d.Revision && l.mid == "" {
				return nil
			}
			work = true
			if owner == "" {
				return nil
			}
			if err := index.check(tx, d.Key, true); err != nil {
				return err
			}
			if !strings.EqualFold(owner, d.From) {
				return errDraftChanged
			}
			// mailcore reads the disk version itself. Reject any injected paths
			// and verify attachment bytes before allowing network access.
			w, err := m.wireDraft(d)
			if err != nil {
				return err
			}
			if w.revision() != d.Revision {
				return errDraftStorage
			}
			return m.verifyDraftParts(d.Files)
		})
		if err != nil {
			return err
		}
		if work && owner != "" && index.box == "" {
			return errDraftMapping
		}
		return nil
	})
	return work, err
}

// HasDraftWork does not connect to IMAP. A pending SMTP submission alone
// must not cause an APPEND or change any existing server draft.
func (m *Mailbox) HasDraftWork() bool {
	defer m.cleanParts()
	locks := m.draftLocks()
	locks.upload.Lock()
	defer locks.upload.Unlock()
	locks.operation.RLock()
	defer locks.operation.RUnlock()
	work, err := m.draftWork("")
	return work || err != nil
}

// SyncDrafts delegates UIDPLUS checks, APPEND recovery and selective expunge
// to the same journal used by the desktop client. It never submits SMTP.
func (m *Mailbox) SyncDrafts(host string, port int, login, password, from string) error {
	defer m.cleanParts()
	if !validConnection(host, port, login, password) || !bareAddress(from) {
		return errors.New("invalid")
	}
	locks := m.draftLocks()
	locks.upload.Lock()
	defer locks.upload.Unlock()
	locks.operation.RLock()
	defer locks.operation.RUnlock()
	work, err := m.draftWork(from)
	if errors.Is(err, errDraftMapping) {
		// A merged Drafts folder has no upload destination. Existing
		// retirements are nevertheless pinned to a source and generation.
		if err := m.retireMergedDrafts(host, port, login, password); err != nil {
			return err
		}
		work, err = m.draftWork(from)
	}
	if err != nil || !work {
		return err
	}
	if err := m.queueLinkedParts(); err != nil {
		return err
	}
	fields := connection(host, port, login, password)
	fields["action"], fields["draftOwner"] = "syncDrafts", from
	result, err := m.executeDraft(fields)
	if err != nil && err.Error() != "storage" && err.Error() != "sync" {
		return err
	}
	if err != nil || string(result) != "true" {
		return errors.New("draft_sync")
	}
	return nil
}

func (m *Mailbox) retireMergedDrafts(host string, port int, login, password string) error {
	// Finish removing local files even if another unsynced draft made
	// draftWork(owner) stop before it reached all tombstones.
	if _, err := m.draftWork(""); err != nil {
		return err
	}
	var keys []string
	err := m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		if len(index.sources) < 2 {
			return errDraftMapping
		}
		for key, link := range index.links {
			source, ok := index.sources[link.remote]
			if link.retire && !link.queued && ok && link.valid == source.valid && link.valid > 0 {
				keys = append(keys, key)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return errDraftMapping
	}
	if err := m.queueLinkedParts(); err != nil {
		return err
	}
	fields := connection(host, port, login, password)
	fields["action"], fields["paths"] = "syncDraftRetirements", keys
	if _, err := m.executeDraft(fields); err != nil {
		return errors.New("draft_sync")
	}
	return nil
}

func (m *Mailbox) archiveDraft(key string) error {
	path, err := m.draftPathForKey(key)
	if err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(path), "draft-backups")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return errDraftStorage
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errDraftStorage
	}
	if err := os.Rename(path, filepath.Join(dir, key+"-"+newDraftKey()+".json")); err != nil {
		return errDraftStorage
	}
	return nil
}

// Local writes outside mailcore share its account database and must never
// recreate a removed profile. Acquire the SQLite write lock at BEGIN.
func (m *Mailbox) writeDB() (*sql.DB, error) {
	if !accountID.MatchString(filepath.Base(m.root)) || !filepath.IsAbs(m.root) {
		return nil, errors.New("invalid")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(m.root, "mail", filepath.Base(m.root)+".sqlite")}
	db, err := sql.Open("kotletter-sqlite3", u.String()+"?mode=rw&_busy_timeout=1000&_txlock=immediate")
	if err != nil {
		return nil, errDraftStorage
	}
	return db, nil
}

// A send attempt saves the editor even when its contents never changed.
// Record the server's baseline before publishing the file, so a concurrent
// IMAP scan cannot replace the original after an SMTP rejection. Derive
// both the UID and the baseline locally, never from the editor's payload.
func (m *Mailbox) rememberServerDraft(key string) error {
	original, err := m.serverDraft(key)
	if err != nil {
		return err
	}
	w, err := m.wireDraft(original)
	var digest string
	if err == nil {
		digest = w.revision()
	} else if err.Error() != "invalid" {
		return err
	}
	// A missing sender or invalid original header must have been edited
	// for SaveDraft to validate. A blank digest keeps that correction dirty.
	db, err := m.writeDB()
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.Exec(`INSERT INTO draft_links(key,remote,valid,uid,digest)
		SELECT ?,m.remote,m.valid,m.uid,?`+draftMessages+` AND m.id=?
		ON CONFLICT(key) DO UPDATE SET digest=excluded.digest
		WHERE draft_links.remote=excluded.remote AND draft_links.valid=excluded.valid
		AND draft_links.uid=excluded.uid AND draft_links.retire=0 AND draft_links.pending_mid=''
		AND draft_links.digest IN ('',excluded.digest)`, key, digest, serverID(key))
	if err != nil {
		return errDraftStorage
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errDraftChanged
	}
	return nil
}

// ReconcileDrafts runs only after a completed SyncAll. Android uses the
// initial-import path for complete multi-folder scans, so mailcore skips its
// own reconciliation. Only archive untouched mirrors absent from a complete
// snapshot in the same generation. Keep any open or edited version intact.
func (m *Mailbox) ReconcileDrafts(editingKey string) error {
	locks := m.draftLocks()
	locks.lockBoth()
	defer locks.unlockBoth()
	db, err := m.writeDB()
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
	var conflict error
	for key, l := range index.links {
		if l.queued || l.retire || l.uid == 0 || l.mid != "" || l.digest == "" {
			continue
		}
		src, selected := index.sources[l.remote]
		if !selected {
			conflict = errDraftMapping
			continue
		}
		if l.valid != src.valid {
			conflict = errDraftChanged
			continue
		}
		if !src.complete || l.present {
			continue
		}
		if key == editingKey {
			conflict = errDraftChanged
			continue
		}
		d, err := m.loadDraft(key)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			if d.Revision != l.digest {
				conflict = errDraftChanged
				continue
			}
			if err = m.archiveDraft(key); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`DELETE FROM draft_links WHERE key=? AND remote=? AND valid=? AND uid=?
			AND retire=0 AND pending_mid='' AND digest=?`, key, l.remote, l.valid, l.uid, l.digest); err != nil {
			return errDraftStorage
		}
	}
	if tx.Commit() != nil {
		return errDraftStorage
	}
	return conflict
}
