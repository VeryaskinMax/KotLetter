package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"net/textproto"
	"os"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const invalidMailing = notice("Проверьте отправителя, список адресов, тему и интервал рассылки.")

type mailingOptions struct {
	Title            string
	Interval         int
	Greeting         bool
	GreetingTemplate string
}

type mailingRecipient struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type mailingSummary struct {
	Job, Sender, Subject, Title                          string
	Created, Delay, Total, Sent, Failed, Uncertain, Next int64
}

type mailingResult struct {
	Pos                              int64
	Name, Address, State, Issue, Mid string
}

func (a mailingRecipient) valid() bool {
	parsed, err := mail.ParseAddress(a.Address)
	return err == nil && parsed.Address == a.Address && !strings.ContainsAny(a.Address+a.Name, "\r\n\x00") &&
		!strings.ContainsAny(a.Address, ",;<>") && strings.Count(a.Address, "@") == 1 && !strings.Contains(a.Name, "@")
}

// Never substitute a name in a link, image URL, style or attribute.
func (m *mailingOptions) replaceNameHTML(src, name string) (string, error) {
	if !m.hasName(src) {
		return src, nil
	}
	var out strings.Builder
	t := html.NewTokenizer(strings.NewReader(src))
	skip := ""
	for {
		kind := t.Next()
		if kind == html.ErrorToken {
			if t.Err() == io.EOF {
				return out.String(), nil
			}
			return "", t.Err()
		}
		raw := string(t.Raw())
		switch kind {
		case html.StartTagToken, html.EndTagToken:
			tag, _ := t.TagName()
			switch string(tag) {
			case "script", "style", "title":
				if kind == html.StartTagToken {
					skip = string(tag)
				} else {
					skip = ""
				}
			}
		case html.TextToken:
			if skip == "" {
				raw = m.replaceName(raw, html.EscapeString(name))
			}
		}
		out.WriteString(raw)
	}
}

// Before localization, {Name} was literal user text, including in queued jobs.
func (m *mailingOptions) hasName(text string) bool {
	return strings.Contains(text, "{Имя}") || (m.GreetingTemplate != "" && strings.Contains(text, "{Name}"))
}

func (m *mailingOptions) replaceName(text, name string) string {
	if !m.hasName(text) {
		return text
	}
	if name == "" {
		text = strings.ReplaceAll(text, ", {Имя}", "")
		if m.GreetingTemplate != "" {
			text = strings.ReplaceAll(text, ", {Name}", "")
		}
	}
	// Replace in a single pass so a name containing a token stays literal.
	if m.GreetingTemplate == "" {
		return strings.ReplaceAll(text, "{Имя}", name)
	}
	return strings.NewReplacer("{Имя}", name, "{Name}", name).Replace(text)
}

func personalize(d draft, a mailingRecipient) (draft, error) {
	if d.Mailing == nil || d.To != "" || d.CC != "" || d.Parent != "" || len(d.Refs) > 0 || !a.valid() {
		return draft{}, invalidMailing
	}
	m := d.Mailing
	greet := m.Greeting && !m.hasName(d.Body) && !m.hasName(d.HTML)
	template := m.GreetingTemplate
	if template == "" {
		template = "Здравствуйте, {Имя}!"
	}
	d.Mailing = nil
	d.To = a.Address
	d.Subject = m.replaceName(d.Subject, a.Name)
	d.Body = m.replaceName(d.Body, a.Name)
	var err error
	d.HTML, err = m.replaceNameHTML(d.HTML, a.Name)
	if err != nil {
		return draft{}, err
	}
	if greet {
		line := m.replaceName(template, a.Name)
		d.Body = line + "\n\n" + d.Body
		if d.HTML != "" {
			d.HTML = "<div>" + html.EscapeString(line) + "</div><div><br></div>" + d.HTML
		}
	}
	if strings.TrimSpace(d.Subject) == "" || strings.ContainsAny(d.Subject, "\r\n") {
		return draft{}, invalidMailing
	}
	return d, nil
}

func (s *store) createMailing(r request) error {
	d := r.Draft
	if d.Mailing == nil || !profileKey.MatchString(r.Name) || len(r.Name) > 40 || len(r.Recipients) == 0 ||
		d.Mailing.Interval < 1 || d.Mailing.Interval > 3600 || d.From != r.Target || d.To != "" || d.CC != "" || d.Parent != "" || len(d.Refs) > 0 {
		return invalidMailing
	}
	if a, err := mail.ParseAddress(d.From); err != nil || a.Address != d.From {
		return invalidMailing
	}
	seen := map[string]bool{}
	for _, a := range r.Recipients {
		key := strings.ToLower(a.Address)
		if !a.valid() || seen[key] || strings.TrimSpace(d.Mailing.replaceName(d.Subject, a.Name)) == "" || strings.ContainsAny(d.Subject, "\r\n") {
			return invalidMailing
		}
		seen[key] = true
	}
	// The internal label is not part of the template used for delivery.
	title := strings.TrimSpace(d.Mailing.Title)
	options := *d.Mailing
	options.Title = ""
	d.Mailing = &options
	template, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		result, err := tx.Exec("INSERT OR IGNORE INTO mailings VALUES(?,?,?,?,?,?)", r.Name, time.Now().Unix(), d.From, d.Subject, d.Mailing.Interval, template)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return notice("Этот черновик уже добавлен в рассылки. Откройте отчёт.")
		}
		if title != "" {
			if _, err = tx.Exec("INSERT INTO mailing_titles(job,title) VALUES(?,?)", r.Name, title); err != nil {
				return err
			}
		}
		for i, a := range r.Recipients {
			if _, err = tx.Exec("INSERT INTO mailing_items(job,pos,name,address) VALUES(?,?,?,?)", r.Name, i+1, a.Name, a.Address); err != nil {
				return err
			}
		}
		// Pin a single shared copy for the entire job, including future retries.
		for _, path := range d.Paths {
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return notice("Проверьте доступ к вложениям рассылки.")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return notice("Не удалось сохранить вложение рассылки.")
			}
			if _, err = tx.Exec("INSERT INTO mailing_files VALUES(?,?,?)", r.Name, path, data); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *store) mailingLetter(r request) ([]byte, []string, error) {
	var template []byte
	var a mailingRecipient
	err := s.QueryRow("SELECT template,name,address FROM mailings JOIN mailing_items USING(job) WHERE job=? AND pos=? AND state='ready' AND sender=?", r.Name, r.ID, r.Target).Scan(&template, &a.Name, &a.Address)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, staleSubmission
	}
	if err != nil {
		return nil, nil, err
	}
	var d draft
	if err = json.Unmarshal(template, &d); err != nil {
		return nil, nil, err
	}
	if d.From != r.Target {
		return nil, nil, invalidMailing
	}
	d, err = personalize(d, a)
	if err != nil {
		return nil, nil, err
	}
	wire, to, err := buildOutgoing(d, func(path string) (io.ReadCloser, error) {
		var data []byte
		err := s.QueryRow("SELECT data FROM mailing_files WHERE job=? AND path=?", r.Name, path).Scan(&data)
		return io.NopCloser(bytes.NewReader(data)), err
	})
	if err == nil && (len(to) != 1 || to[0] != a.Address) {
		return nil, nil, invalidMailing
	}
	return wire, to, err
}

type recipientRefusal int

func (code recipientRefusal) Error() string {
	return fmt.Sprintf("Сервер отклонил адрес получателя (SMTP %d).", code)
}

func mailingReason(err error) string {
	var refusal recipientRefusal
	if errors.As(err, &refusal) {
		return refusal.Error()
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Sprintf("Сервер отклонил отправку (SMTP %d).", reply.Code)
	}
	return safe(err)
}

func (s *store) rejectSubmission(seq int64, mid, reason string) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		res, err := tx.Exec("DELETE FROM sent_queue WHERE seq=? AND mid=? AND stage=0", seq, mid)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return staleSubmission
		}
		return finishMailingItem(tx, mid, "failed", reason)
	})
}

// Committing the recipient result and the Sent copy in one transaction
// prevents a crash between those writes from triggering a second delivery.
func finishMailingItem(tx *sql.Tx, mid, state, issue string) error {
	change, err := tx.Exec("UPDATE mailing_items SET state=?,issue=? WHERE mid=? AND state='unknown'", state, issue, mid)
	if err != nil {
		return err
	}
	if n, _ := change.RowsAffected(); n == 0 || state != "sent" {
		return nil
	}
	var job string
	if err = tx.QueryRow("SELECT job FROM mailing_items WHERE mid=?", mid).Scan(&job); err != nil {
		return err
	}
	change, err = tx.Exec("UPDATE mailings SET template=NULL WHERE job=? AND NOT EXISTS(SELECT 1 FROM mailing_items WHERE job=? AND state!='sent')", job, job)
	if err != nil {
		return err
	}
	if n, _ := change.RowsAffected(); n == 1 {
		_, err = tx.Exec("DELETE FROM mailing_files WHERE job=?", job)
	}
	return err
}

func (s *store) mailings() ([]mailingSummary, error) {
	rows, err := s.Query(`SELECT job,sender,subject,coalesce(title,''),created,delay,count(*),
		sum(state='sent'),sum(state='failed'),sum(state='unknown'),
		coalesce(min(CASE WHEN state='ready' THEN pos END),0)
		FROM mailings JOIN mailing_items USING(job) LEFT JOIN mailing_titles USING(job)
		GROUP BY job ORDER BY created DESC,job`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []mailingSummary{}
	for rows.Next() {
		var m mailingSummary
		if err = rows.Scan(&m.Job, &m.Sender, &m.Subject, &m.Title, &m.Created, &m.Delay, &m.Total, &m.Sent, &m.Failed, &m.Uncertain, &m.Next); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// A concurrent SMTP reservation changes the number of ready rows. Delete only
// the confirmed queue and its dependent data. Sent and unresolved submissions
// have independent lifetimes, including their copies awaiting IMAP upload.
func (s *store) removeMailing(r request) error {
	result, err := s.Exec(`DELETE FROM mailings WHERE job=?1 AND sender=?2
		AND (SELECT count(*) FROM mailing_items WHERE job=?1 AND state='ready')=?3
		AND (SELECT count(*) FROM mailing_items WHERE job=?1 AND state='unknown')=?4`,
		r.Name, r.Target, r.Size, r.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return notice("Состояние рассылки изменилось. Проверьте отчёт ещё раз.")
	}
	return nil
}

func (s *store) mailingReport(job string) ([]mailingResult, error) {
	rows, err := s.Query("SELECT pos,name,address,state,issue,coalesce(mid,'') FROM mailing_items WHERE job=? ORDER BY pos", job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []mailingResult{}
	for rows.Next() {
		var a mailingResult
		if err = rows.Scan(&a.Pos, &a.Name, &a.Address, &a.State, &a.Issue, &a.Mid); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *store) retryMailing(job string, pos int64) error {
	change, err := s.Exec("UPDATE mailing_items SET state='ready',issue='',mid=NULL WHERE job=? AND state='failed' AND (?=0 OR pos=?)", job, pos, pos)
	if err != nil {
		return err
	}
	if n, _ := change.RowsAffected(); n == 0 {
		return staleSubmission
	}
	return nil
}

func (s *store) mailingMessage(job string, pos int64) (letter, error) {
	var id int64
	err := s.QueryRow("SELECT m.id FROM mailing_items i JOIN links l ON l.ref=i.mid JOIN messages m ON m.thread=l.thread WHERE i.job=? AND i.pos=? AND i.state='sent' AND json_extract(m.content,'$.MessageID')=i.mid ORDER BY m.stamp DESC LIMIT 1", job, pos).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return letter{}, notice("Копия письма не найдена в этом профиле.")
	}
	if err != nil {
		return letter{}, err
	}
	return letter{ID: id, Seen: true}, nil
}
