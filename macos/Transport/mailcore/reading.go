package mailcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"

	"github.com/emersion/go-imap"
	"github.com/mattn/go-sqlite3"
)

func (s *store) markOpened(id int64) error {
	return s.mutateSelection(request{Action: "batchSeen", IDs: []int64{id}, Seen: true})
}
func (s *store) flushSeen(c server) error {
	return s.flushFlags("SELECT remote,valid,uid,seen FROM messages JOIN seen_queue ON messages.id=seen_queue.message WHERE valid<>0 ORDER BY remote,valid,uid", c.markSeen)
}
func (s *store) flushImportance(c server) error {
	return s.flushFlags("SELECT remote,valid,uid,marked FROM messages JOIN importance ON messages.id=importance.message WHERE valid<>0 AND dirty=1 ORDER BY remote,valid,uid", c.markImportant)
}
func (s *store) flushFlags(query string, write func(string, uint32, []uint32, bool) error) error {
	rows, e := s.Query(query)
	if e != nil {
		return e
	}
	type box struct {
		seen  bool
		name  string
		valid uint32
	}
	groups := map[box][]uint32{}
	for rows.Next() {
		var b box
		var uid uint32
		if e = rows.Scan(&b.name, &b.valid, &uid, &b.seen); e != nil {
			rows.Close()
			return e
		}
		groups[b] = append(groups[b], uid)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for b, ids := range groups {
		if e = write(b.name, b.valid, ids, b.seen); e != nil {
			return stepError("Сохранение отметки IMAP", 0, e)
		}
	}
	// Retain pending flags until a subsequent server snapshot actually reports them.
	return nil
}
func (c *mailbox) markSeen(name string, valid uint32, ids []uint32, seen bool) error {
	return c.writeFlag(name, valid, ids, seen, imap.SeenFlag)
}
func (c *mailbox) markImportant(name string, valid uint32, ids []uint32, marked bool) error {
	return c.writeFlag(name, valid, ids, marked, imap.FlaggedFlag)
}
func (c *mailbox) writeFlag(name string, valid uint32, ids []uint32, seen bool, flag string) error {
	b, e := c.Select(name, false)
	if e != nil {
		return e
	}
	if b.UidValidity != valid {
		return nil
	}
	if b.ReadOnly {
		return notice("Сервер открыл папку только для чтения. Отметка сохранена локально.")
	}
	set := new(imap.SeqSet)
	set.AddNum(ids...)
	var op imap.FlagsOp = imap.AddFlags
	if !seen {
		op = imap.RemoveFlags
	}
	return c.UidStore(set, imap.FormatFlagsOp(op, true), []interface{}{flag}, nil)
}
func (s *store) restore(r request) (bool, error) {
	var name string
	var valid, uid uint32
	var version int
	var large bool
	e := s.QueryRow("SELECT remote,valid,uid,coalesce(json_extract(content,'$.Version'),0),coalesce(json_extract(content,'$.NeedsDownload'),0) FROM messages WHERE id=?", r.ID).Scan(&name, &valid, &uid, &version, &large)
	if e != nil || version >= 2 && !large {
		return version >= 2, e
	}
	c, e := imapLogin(r)
	if e != nil {
		return false, e
	}
	defer c.Logout()
	b, e := c.Select(name, true)
	if e != nil {
		return false, stepError("Открытие папки", uid, e)
	}
	if b.UidValidity != valid {
		return false, notice("Сервер обновил папку. Выполните синхронизацию.")
	}
	var m letter
	if large {
		m, e = c.downloadLarge(uid, s.files)
		if e != nil {
			return false, e
		}
	} else {
		raw, date, e := c.fetch(uid)
		if e != nil {
			return false, stepError("IMAP FETCH", uid, e)
		}
		if raw == nil {
			return false, notice("На сервере больше нет оригинала письма.")
		}
		m, e = parse(raw, date, s.files)
		if e != nil {
			return false, stepError("Чтение MIME", uid, e)
		}
	}
	data, e := json.Marshal(m)
	if e != nil {
		return false, e
	}
	result, e := s.Exec("UPDATE messages SET content=? WHERE id=? AND remote=? AND valid=? AND uid=?", string(data), r.ID, name, valid, uid)
	if e != nil {
		return false, e
	}
	n, e := result.RowsAffected()
	return n > 0, e
}

type operationError struct {
	step  string
	uid   uint32
	cause error
}

// Never show free-form server text: it may include mailbox or account data.
func fetchResponse(err error, d syncDiagnostic) string {
	if d.Code != "" && d.Code != "UNAVAILABLE" {
		return d.Status + " [" + d.Code + "]"
	}
	if d.Status == "BAD" {
		return "IMAP BAD"
	}
	prefix := "NO · "
	if d.Code == "UNAVAILABLE" {
		prefix = "NO [UNAVAILABLE] · "
	}
	text := strings.ToLower(err.Error())
	switch {
	case d.Reason == "timeout", strings.Contains(text, "timeout"), strings.Contains(text, "timed out"):
		return prefix + "превышено время ожидания на сервере"
	case strings.Contains(text, "too large"), strings.Contains(text, "too big"):
		return prefix + "превышен допустимый размер письма"
	case strings.Contains(text, "not found"), strings.Contains(text, "no such message"):
		return prefix + "сервер не нашёл письмо"
	case strings.Contains(text, "corrupt"):
		return prefix + "сервер сообщил о повреждении данных"
	case strings.Contains(text, "internal error"), strings.Contains(text, "server error"):
		return prefix + "внутренняя ошибка сервера"
	case strings.Contains(text, "failed to fetch"), strings.Contains(text, "fetch failed"), strings.Contains(text, "cannot fetch"):
		return prefix + "сервер не смог получить письмо"
	case d.Reason == "unavailable":
		return prefix + "сервер временно не может выдать письмо"
	default:
		return prefix + "сервер отклонил запрос письма"
	}
}

func (e operationError) Error() string {
	detail := "операция не завершена"
	var db sqlite3.Error
	var n notice
	var ne net.Error
	var tagged diagnosticError
	switch {
	case e.step == "IMAP FETCH" && errors.As(e.cause, &tagged) && tagged.detail.Status != "":
		detail = fetchResponse(e.cause, tagged.detail)
	case errors.As(e.cause, &n):
		detail = string(n)
	case errors.As(e.cause, &db):
		detail = fmt.Sprintf("ошибка SQLite %d", db.ExtendedCode)
	case errors.Is(e.cause, syscall.ENOSPC):
		detail = "на диске закончилось место"
	case errors.As(e.cause, &ne) && ne.Timeout():
		detail = "истекло время ожидания сервера"
	case transient(e.cause):
		detail = "соединение прервано"
	}
	if e.uid != 0 {
		return fmt.Sprintf("%s · UID %d · %s", e.step, e.uid, detail)
	}
	return e.step + " · " + detail
}
func (e operationError) Unwrap() error { return e.cause }
func stepError(step string, uid uint32, e error) error {
	if e == nil {
		return nil
	}
	return operationError{step, uid, e}
}
func transient(e error) bool {
	var ne net.Error
	// go-imap v1 does not export its connection-closed sentinel.
	for cause := e; cause != nil; cause = errors.Unwrap(cause) {
		switch cause.Error() {
		case "imap: connection closed", "imap: connection closed during command execution":
			return true
		}
	}
	return errors.As(e, &ne) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, syscall.ECONNRESET) || errors.Is(e, syscall.EPIPE)
}
