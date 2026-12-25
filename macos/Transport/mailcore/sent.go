package mailcore

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"syscall"
	"time"

	"github.com/emersion/go-imap"
)

// This mailbox cannot occur on IMAP. The local row stays accessible while IMAP is offline.
const localSent = "\x00sent"

type sentMailbox interface {
	findSent(*store, string, string) (uint32, uint32, error)
	appendSent(string, []byte) error
}

func (c *mailbox) findSent(s *store, box, mid string) (uint32, uint32, error) {
	status, e := c.Select(box, true)
	if e != nil {
		return 0, 0, e
	}
	if status.UidValidity == 0 || mid == "" {
		return 0, 0, notice("Не удалось проверить идентификаторы отправленной копии.")
	}
	criteria := imap.NewSearchCriteria()
	criteria.Header.Set("Message-ID", mid)
	ids, e := c.UidSearch(criteria)
	if e != nil && !transient(e) {
		uid, err := c.findSentByUID(s, box, status.UidValidity, mid)
		return status.UidValidity, uid, err
	}
	if e != nil || len(ids) == 0 {
		return status.UidValidity, 0, e
	}
	return status.UidValidity, ids[len(ids)-1], nil
}

// Some servers support SEARCH ALL but reject SEARCH HEADER. Check the current
// UID inventory against the cache, fetching only unknown Message-ID headers.
func (c *mailbox) findSentByUID(s *store, box string, valid uint32, mid string) (uint32, error) {
	ids, err := c.UidSearch(imap.NewSearchCriteria())
	if err != nil {
		return 0, err
	}
	pending := make(map[uint32]bool, len(ids))
	for _, uid := range ids {
		pending[uid] = true
	}
	rows, err := s.Query("SELECT uid,coalesce(json_extract(content,'$.MessageID'),'') FROM messages WHERE remote=? AND valid=?", box, valid)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid uint32
		var cached string
		if err := rows.Scan(&uid, &cached); err != nil {
			return 0, err
		}
		if pending[uid] && cached == mid {
			return uid, nil
		}
		delete(pending, uid)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	section := &imap.BodySectionName{Peek: true, BodyPartName: imap.BodyPartName{
		Specifier: imap.HeaderSpecifier, Fields: []string{"Message-ID"},
	}}
	for len(pending) > 0 {
		set := new(imap.SeqSet)
		n := 0
		for uid := range pending {
			set.AddNum(uid)
			n++
			if n == 250 {
				break
			}
		}
		ch := make(chan *imap.Message, 16)
		done := make(chan error, 1)
		go func() { done <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, section.FetchItem()}, ch) }()
		var found uint32
		for m := range ch {
			body := m.GetBody(section)
			if body == nil || !pending[m.Uid] || !set.Contains(m.Uid) {
				continue
			}
			header, err := mail.ReadMessage(body)
			if err != nil {
				continue
			}
			if messageIDs.FindString(header.Header.Get("Message-ID")) == mid {
				found = m.Uid
			}
			delete(pending, m.Uid)
			n--
		}
		if err := <-done; err != nil {
			return 0, err
		}
		if found != 0 {
			return found, nil
		}
		if n != 0 {
			return 0, notice("Сервер не вернул все заголовки. Повторим проверку при синхронизации.")
		}
	}
	return 0, nil
}

func (c *mailbox) appendSent(box string, wire []byte) error {
	return c.Append(box, []string{imap.SeenFlag}, time.Now(), bytes.NewReader(wire))
}
func (s *store) send(r request, submit func(request, []byte, []string) error) error {
	release, e := s.lockAttachmentFiles(syscall.LOCK_SH)
	if e != nil {
		return e
	}
	defer release()
	var wire []byte
	var to []string
	if r.Action == "sendMailing" {
		r.Draft = draft{From: r.Target}
		r.DraftKey = fmt.Sprintf("mail-%s-%d", r.Name, r.ID)
		r.DraftDigest = ""
		wire, to, e = s.mailingLetter(r)
	} else {
		wire, to, e = buildOutgoing(r.Draft, s.draftOpener(r.Draft))
	}
	if e != nil {
		return e
	}
	m, e := parseComplete(bytes.NewReader(wire), bytes.NewReader(wire), 0, s.files)
	if e != nil {
		return e
	}
	m.Seen = true
	// Finish local allocation before handing the message to SMTP.
	if _, e = s.Exec("CREATE TABLE IF NOT EXISTS sent_queue(seq INTEGER PRIMARY KEY AUTOINCREMENT,mid TEXT UNIQUE NOT NULL,wire BLOB NOT NULL,stage INTEGER NOT NULL DEFAULT 0);"); e != nil {
		return e
	}
	seq, e := s.reserveSubmission(r, m.MessageID, wire)
	if e != nil {
		return e
	}
	if e = submit(r, wire, to); e != nil {
		// An unconfirmed SMTP submission is never replayed by background sync.
		if !errors.Is(e, unconfirmedSMTP) {
			if err := s.rejectSubmission(seq, m.MessageID, mailingReason(e)); err != nil {
				return err
			}
			// The mailing worker advances once this row has a definitive result.
			// The report records a failure, and no Sent copy is created.
			var refusal recipientRefusal
			if r.Action == "sendMailing" && errors.As(e, &refusal) {
				return nil
			}
		}
		return e
	}
	if e = s.recordSent(seq, m); e != nil {
		return notice("SMTP принял письмо. Локальная запись не завершена. Повторная отправка может создать копию.")
	}
	return nil
}

func (s *store) recordSent(seq int64, m letter) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		result, e := tx.Exec("UPDATE sent_queue SET stage=1 WHERE seq=? AND mid=? AND stage=0", seq, m.MessageID)
		if e != nil {
			return e
		}
		if n, e := result.RowsAffected(); e != nil || n != 1 {
			return staleSubmission
		}
		if err := finishMailingItem(tx, m.MessageID, "sent", ""); err != nil {
			return err
		}
		// Record retirement in the same commit as SMTP success. A rejected
		// or uncertain send must leave the editable server copy intact.
		var linked bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_drafts')").Scan(&linked); err != nil {
			return err
		}
		if linked {
			if _, err := tx.Exec("UPDATE draft_links SET retire=1 WHERE key=(SELECT draft FROM sent_drafts WHERE seq=?)", seq); err != nil {
				return err
			}
		}
		// The provider can auto-save a message and sync can import it before
		// the user resolves a lost reply. Avoid a second row even when paused.
		var imported bool
		if e := tx.QueryRow(`SELECT EXISTS(
			SELECT 1 FROM messages m JOIN folders f USING(remote)
			WHERE m.thread=(SELECT thread FROM links WHERE ref=?)
			AND f.local=? AND f.selected=1 AND f.selectable=1 AND m.valid>0
			AND json_extract(m.content,'$.MessageID')=?)`,
			m.MessageID, systemFolders[1], m.MessageID).Scan(&imported); e != nil {
			return e
		}
		if imported {
			_, e := tx.Exec("DELETE FROM sent_queue WHERE seq=?", seq)
			return e
		}
		if _, e := tx.Exec("INSERT OR IGNORE INTO folders(remote,local,delimiter,selectable,selected,present) VALUES(?,?,'',0,0,0)", localSent, systemFolders[1]); e != nil {
			return e
		}
		return insertLetter(tx, folder{Remote: localSent}, 0, uint32(seq), m, "", "")
	})
}

const unconfirmedSMTP = notice("Сервер не подтвердил отправку. Перед повтором проверьте доставку.")

func sentDestination(list []folder) (string, error) {
	var box string
	for _, f := range list {
		if !f.Selected || !f.Selectable || f.Local != systemFolders[1] {
			continue
		}
		// A local view can combine Sent and Outbox. Never put a delivered
		// message back into an outgoing queue.
		leaf := f.Remote
		if i := strings.LastIndex(leaf, f.Delimiter); f.Delimiter != "" && i >= 0 {
			leaf = leaf[i+len(f.Delimiter):]
		}
		if strings.EqualFold(leaf, "Исходящие") || strings.EqualFold(leaf, "Outbox") {
			continue
		}
		if box != "" {
			return "", notice("Копия сохранена локально. В настройках профиля выберите одну серверную папку для «Отправленных».")
		}
		box = f.Remote
	}
	if box == "" {
		return "", notice("Копия сохранена локально. Укажите серверную папку для «Отправленных».")
	}
	return box, nil
}

func (s *store) fileSent(list []folder, c sentMailbox) error {
	var initialized bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='sent_queue')").Scan(&initialized); err != nil || !initialized {
		return err
	}
	for {
		var seq int64
		var mid string
		var stage int
		e := s.QueryRow("SELECT seq,mid,stage FROM sent_queue WHERE stage>0 ORDER BY seq LIMIT 1").Scan(&seq, &mid, &stage)
		if e == sql.ErrNoRows {
			return nil
		}
		if e != nil {
			return e
		}
		box, e := sentDestination(list)
		if e != nil {
			return e
		}
		valid, uid, e := c.findSent(s, box, mid)
		if e != nil {
			return stepError("Поиск отправленной копии", 0, e)
		}
		if uid == 0 && stage == 1 {
			// Don't materialize large attachments for provider-saved copies
			// or while waiting for a previous APPEND to become visible.
			var wire []byte
			if e = s.QueryRow("SELECT wire FROM sent_queue WHERE seq=? AND stage=1", seq).Scan(&wire); e != nil {
				return e
			}
			if e = c.appendSent(box, wire); e != nil {
				return stepError("Сохранение в «Отправленные»", 0, e)
			}
			if _, e = s.Exec("UPDATE sent_queue SET stage=2 WHERE seq=?", seq); e != nil {
				return e
			}
			valid, uid, e = c.findSent(s, box, mid)
			if e != nil {
				return stepError("Проверка сохранённой копии", 0, e)
			}
		}
		if uid == 0 {
			return notice("Сервер ещё не показал сохранённую копию. Проверим при следующей синхронизации.")
		}
		e = transaction(s.DB, func(tx *sql.Tx) error {
			// Sync may already have imported a provider-created copy.
			var exists bool
			if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM messages WHERE remote=? AND valid=? AND uid=?)", box, valid, uid).Scan(&exists); e != nil {
				return e
			}
			if exists {
				if _, e := tx.Exec("INSERT OR REPLACE INTO importance SELECT b.id,i.marked,i.dirty FROM importance i JOIN messages a ON a.id=i.message JOIN messages b ON b.remote=? AND b.valid=? AND b.uid=? WHERE a.remote=? AND a.uid=?", box, valid, uid, localSent, seq); e != nil {
					return e
				}
				if _, e := tx.Exec("INSERT OR IGNORE INTO tags SELECT b.id,t.name FROM tags t JOIN messages a ON a.id=t.message JOIN messages b ON b.remote=? AND b.valid=? AND b.uid=? WHERE a.remote=? AND a.uid=?", box, valid, uid, localSent, seq); e != nil {
					return e
				}
				if _, e := tx.Exec("DELETE FROM messages WHERE remote=? AND uid=?", localSent, seq); e != nil {
					return e
				}
			} else if _, e := tx.Exec("UPDATE messages SET remote=?,valid=?,uid=? WHERE remote=? AND uid=?", box, valid, uid, localSent, seq); e != nil {
				return e
			}
			_, e := tx.Exec("DELETE FROM sent_queue WHERE seq=?", seq)
			return e
		})
		if e != nil {
			return e
		}
	}
}
