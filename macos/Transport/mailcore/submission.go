package mailcore

import (
	"bytes"
	"database/sql"
	"errors"
	"syscall"

	"github.com/emersion/go-message/mail"
)

const staleSubmission = notice("Результат отправки уже изменился. Проверьте список писем.")
const pendingSubmission = notice("Отправка этого черновика не подтверждена. Проверьте результат под названием профиля.")

// Stage zero covers the interval between handing the message to SMTP and
// committing an acknowledged copy, including crashes in that interval.
type pendingMessage struct {
	ID, Date              int64
	MID, Subject, To, CC  string
	DraftKey, DraftDigest string
}

func (s *store) reserveSubmission(r request, mid string, wire []byte) (int64, error) {
	var seq int64
	err := transaction(s.DB, func(tx *sql.Tx) error {
		if r.Action == "sendMailing" {
			// Reserve the exact recipient before SMTP. If the worker exits, the
			// existing pending-send workflow must resolve this attempt first.
			change, err := tx.Exec("UPDATE mailing_items SET state='unknown',mid=?,issue='' WHERE job=? AND pos=? AND state='ready'", mid, r.Name, r.ID)
			if err != nil {
				return err
			}
			if n, _ := change.RowsAffected(); n != 1 {
				return staleSubmission
			}
		}
		if r.DraftKey != "" {
			if !profileKey.MatchString(r.DraftKey) {
				return notice("Недопустимый идентификатор черновика.")
			}
			if err := bindServerDraft(tx, r.DraftKey); err != nil {
				return err
			}
			// Old installations have only sent_queue. Link new submissions
			// without rewriting existing messages or storing a second draft.
			if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS sent_drafts(seq INTEGER PRIMARY KEY REFERENCES sent_queue(seq) ON DELETE CASCADE,draft TEXT NOT NULL,digest TEXT NOT NULL)"); err != nil {
				return err
			}
			var pending bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sent_drafts JOIN sent_queue USING(seq) WHERE draft=? AND stage=0)", r.DraftKey).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return pendingSubmission
			}
		}
		res, err := tx.Exec("INSERT INTO sent_queue(mid,wire) VALUES(?,?)", mid, wire)
		if err != nil {
			return err
		}
		seq, err = res.LastInsertId()
		if err == nil && r.DraftKey != "" {
			_, err = tx.Exec("INSERT INTO sent_drafts(seq,draft,digest) VALUES(?,?,?)", seq, r.DraftKey, r.DraftDigest)
		}
		return err
	})
	return seq, err
}

func (s *store) pendingSent() ([]pendingMessage, error) {
	result := []pendingMessage{}
	var queued, linked bool
	err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_queue'), EXISTS(SELECT 1 FROM sqlite_master WHERE name='sent_drafts')").Scan(&queued, &linked)
	if err != nil || !queued {
		return result, err
	}
	// Bound the preview to the header. Attachments can be many megabytes.
	query := "SELECT seq,mid,substr(wire,1,65536), '','' FROM sent_queue"
	if linked {
		query = "SELECT seq,mid,substr(wire,1,65536),coalesce(draft,''),coalesce(digest,'') FROM sent_queue LEFT JOIN sent_drafts USING(seq)"
	}
	rows, err := s.Query(query + " WHERE stage=0 ORDER BY seq DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m pendingMessage
		var hdr []byte
		if err = rows.Scan(&m.ID, &m.MID, &hdr, &m.DraftKey, &m.DraftDigest); err != nil {
			return nil, err
		}
		if reader, _ := mail.CreateReader(bytes.NewReader(hdr)); reader != nil {
			m.Subject, _ = reader.Header.Subject()
			m.To, _ = reader.Header.Text("To")
			m.CC, _ = reader.Header.Text("Cc")
			if date, e := reader.Header.Date(); e == nil {
				m.Date = date.Unix()
			}
			reader.Close()
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

// An explicit lookup is read-only. Absence of a server copy is not evidence
// that SMTP rejected the message.
func (s *store) checkPendingSent(r request, c sentMailbox) (bool, error) {
	var pending bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM sent_queue WHERE seq=? AND mid=? AND stage=0)", r.ID, r.Name).Scan(&pending); err != nil {
		return false, err
	}
	if !pending {
		return false, staleSubmission
	}
	list, err := s.folders()
	if err != nil {
		return false, err
	}
	box, err := sentDestination(list)
	if err != nil {
		return false, notice("Для проверки выберите одну серверную папку «Отправленные» в настройках профиля.")
	}
	_, uid, err := c.findSent(s, box, r.Name)
	return uid != 0, err
}

func (s *store) resolvePendingSent(r request) error {
	// Active SMTP workers retain the shared attachment lock until their
	// transaction is committed. A second window cannot settle a live send.
	release, err := s.lockAttachmentFiles(syscall.LOCK_EX | syscall.LOCK_NB)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return notice("Дождитесь завершения работы с письмом и повторите проверку.")
		}
		return err
	}
	defer release()
	switch r.Target {
	case "notSent":
		return s.rejectSubmission(r.ID, r.Name, "Вы отметили письмо как неотправленное.")
	case "sent":
		var wire []byte
		err := s.QueryRow("SELECT wire FROM sent_queue WHERE seq=? AND mid=? AND stage=0", r.ID, r.Name).Scan(&wire)
		if errors.Is(err, sql.ErrNoRows) {
			return staleSubmission
		}
		if err != nil {
			return err
		}
		m, err := parseComplete(bytes.NewReader(wire), bytes.NewReader(wire), 0, s.files)
		if err != nil {
			return err
		}
		m.Seen = true
		return s.recordSent(r.ID, m)
	default:
		return notice("Уточните результат отправки.")
	}
}
