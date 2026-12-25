package mailcore

import (
	"archive/zip"
	"bytes"
	"errors"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMailingRefusedRecipient(t *testing.T) {
	for _, code := range []int{550, 551, 553, 450, 421, 530} {
		r, s := mailingFixture(t)
		if err := s.createMailing(r); err != nil {
			t.Fatal(err)
		}
		client, server := net.Pipe()
		client.SetDeadline(time.Now().Add(3 * time.Second))
		go func(code int) {
			c := textproto.NewConn(server)
			defer c.Close()
			c.PrintfLine("220 ready")
			for _, prefix := range []string{"EHLO ", "MAIL FROM:", "RCPT TO:"} {
				line, err := c.ReadLine()
				if err != nil || !strings.HasPrefix(line, prefix) {
					return
				}
				if prefix == "RCPT TO:" {
					c.PrintfLine("%d refused (private details)", code)
					return
				}
				c.PrintfLine("250 ok")
			}
		}(code)
		smtpClient, err := smtp.NewClient(client, "example.test")
		if err != nil {
			t.Fatal(err)
		}
		err = s.send(r, func(req request, body []byte, to []string) error {
			return deliverSMTP(smtpClient, req.Draft.From, body, to)
		})
		client.Close()
		advance := code == 550 || code == 551 || code == 553
		if (err == nil) != advance {
			t.Fatal("wrong pause decision", code, err)
		}
		rows, err := s.mailingReport(r.Name)
		if err != nil || len(rows) != 2 || rows[0].State != "failed" || rows[1].State != "ready" ||
			strings.Contains(rows[0].Issue, "private") || count(t, s, "SELECT count(*) FROM sent_queue") != 0 ||
			count(t, s, "SELECT count(*) FROM messages") != 0 {
			t.Fatal(rows, err)
		}
	}
}

func TestMailingImport(t *testing.T) {
	dir := t.TempDir()
	csv := dir + "/list.csv"
	if e := os.WriteFile(csv, []byte("\uFEFFИмя;Email;Другое\nАнна;anna@example.test;secret@example.test"), 0600); e != nil {
		t.Fatal(e)
	}
	want := "\"Анна\" <anna@example.test>"
	if text, e := importAddresses(csv); e != nil || text != want {
		t.Fatal(text, e)
	}
	name := dir + "/list.xlsx"
	f, e := os.Create(name)
	if e != nil {
		t.Fatal(e)
	}
	book := zip.NewWriter(f)
	for key, body := range map[string]string{
		"xl/workbook.xml":            "<workbook xmlns:r='rel'><sheets><sheet r:id='r1'/></sheets></workbook>",
		"xl/_rels/workbook.xml.rels": "<Relationships><Relationship Id='r1' Target='worksheets/sheet2.xml'/></Relationships>",
		"xl/sharedStrings.xml":       "<sst><si><t>Email</t></si><si><t>Имя</t></si><si><r><t>Ан</t></r><r><t>на</t></r></si></sst>",
		"xl/worksheets/sheet2.xml":   "<worksheet><sheetData><row><c r='A1' t='s'><v>0</v></c><c r='C1' t='s'><v>1</v></c></row><row><c r='A2' t='inlineStr'><is><t>anna@example.test</t></is></c><c r='C2' t='s'><v>2</v></c></row></sheetData></worksheet>",
	} {
		w, e := book.Create(key)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(body)); e != nil {
			t.Fatal(e)
		}
	}
	if book.Close() != nil || f.Close() != nil {
		t.Fatal("write workbook")
	}
	if text, e := importAddresses(name); e != nil || text != want {
		t.Fatal(text, e)
	}
	if _, e := addressRows([][]string{{"Email"}, {"one@example.com\nother@example.com"}}); e == nil {
		t.Fatal("multiline cell")
	}
}

func mailingFixture(t *testing.T) (request, *store) {
	r, s, _ := submissionFixture(t)
	r.Draft = draft{From: "from@test.invalid", Subject: "Встреча", Body: "Что нового?", HTML: "<b>Что нового?</b>", Mailing: &mailingOptions{Interval: 3, Greeting: true}}
	r.Recipients = []mailingRecipient{{"Анна", "aa@example.test"}, {"", "bb@example.test"}}
	r.Target = r.Draft.From
	r.Name = "job-a"
	r.Action = "sendMailing"
	r.ID = 1
	return r, s
}
func TestMailingDelivery(t *testing.T) {
	r, s := mailingFixture(t)
	file := t.TempDir() + "/note.txt"
	if e := os.WriteFile(file, []byte("snapshot"), 0600); e != nil {
		t.Fatal(e)
	}
	r.Draft.Paths = []string{file}
	if e := s.createMailing(r); e != nil {
		t.Fatal(e)
	}
	if e := s.createMailing(r); e == nil {
		t.Fatal("duplicate job")
	}
	if e := os.Remove(file); e != nil {
		t.Fatal(e)
	}
	var mids []string
	for i, a := range r.Recipients {
		r.ID = int64(i + 1)
		calls := 0
		submit := func(actual request, wire []byte, recipients []string) error {
			calls++
			if actual.Draft.From != r.Target || len(recipients) != 1 || recipients[0] != a.Address || bytes.Contains(wire, []byte(r.Recipients[1-i].Address)) {
				t.Fatal("recipient isolation")
			}
			msg, e := mail.ReadMessage(bytes.NewReader(wire))
			if e != nil {
				t.Fatal(e)
			}
			for _, k := range []string{"Cc", "Bcc", "In-Reply-To", "References"} {
				if msg.Header.Get(k) != "" {
					t.Fatal(k)
				}
			}
			if !strings.Contains(msg.Header.Get("To"), a.Address) || !bytes.Contains(wire, []byte("c25hcHNob3Q=")) {
				t.Fatal("snapshot or To")
			}
			mid := msg.Header.Get("Message-ID")
			if mid == "" || i > 0 && mid == mids[0] {
				t.Fatal("shared Message-ID")
			}
			mids = append(mids, mid)
			return nil
		}
		if e := s.send(r, submit); e != nil {
			t.Fatal(e)
		}
		if e := s.send(r, submit); e == nil || calls != 1 {
			t.Fatal("duplicate send", e, calls)
		}
		if e := s.retryMailing(r.Name, r.ID); e == nil {
			t.Fatal("requeued delivered letter")
		}
		if _, e := s.mailingMessage(r.Name, r.ID); e != nil {
			t.Fatal(e)
		}
	}
	if count(t, s, "SELECT count(*) FROM mailing_files") != 0 || count(t, s, "SELECT count(DISTINCT thread) FROM messages") != 2 {
		t.Fatal("cleanup or threading")
	}
	if err := s.insert(folder{Remote: "INBOX"}, 1, 10, letter{MessageID: "<response>", Refs: []string{mids[1]}, Subject: r.Draft.Subject}, "", ""); err != nil {
		t.Fatal(err)
	}
	for i := range mids {
		m, e := s.mailingMessage(r.Name, int64(i+1))
		items, err := s.read(m.ID)
		if e != nil || err != nil || len(items) != i+1 {
			t.Fatal("reply in wrong thread", e, err, len(items))
		}
	}
}
func TestMailingRecovery(t *testing.T) {
	r, s := mailingFixture(t)
	if e := s.createMailing(r); e != nil {
		t.Fatal(e)
	}
	calls := 0
	submit := func(_ request, _ []byte, _ []string) error { calls++; return unconfirmedSMTP }
	if e := s.send(r, submit); !errors.Is(e, unconfirmedSMTP) {
		t.Fatal(e)
	}
	again, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if e := again.send(r, submit); e == nil || calls != 1 {
		t.Fatal("replayed unconfirmed delivery")
	}
	if e := again.retryMailing(r.Name, 0); e == nil {
		t.Fatal("unsafe retry")
	}
	q, e := again.pendingSent()
	if e != nil || len(q) != 1 {
		t.Fatal(e)
	}
	if e := again.resolvePendingSent(request{Target: "sent", ID: q[0].ID, Name: q[0].MID}); e != nil {
		t.Fatal(e)
	}
	r.ID = 2
	if e := again.send(r, func(request, []byte, []string) error { return loginError }); e == nil {
		t.Fatal("expected rejection")
	}
	jobs, e := again.mailings()
	if e != nil || len(jobs) != 1 || jobs[0].Sent != 1 || jobs[0].Failed != 1 || jobs[0].Next != 0 {
		t.Fatal(jobs, e)
	}
	if e := again.retryMailing(r.Name, 0); e != nil {
		t.Fatal(e)
	}
	report, e := again.mailingReport(r.Name)
	if e != nil || len(report) != 2 || report[0].State != "sent" || report[1].State != "ready" {
		t.Fatal(report, e)
	}
	if e := again.send(r, submit); !errors.Is(e, unconfirmedSMTP) {
		t.Fatal(e)
	}
	q, e = again.pendingSent()
	if e != nil || len(q) != 1 {
		t.Fatal(e)
	}
	if e := again.resolvePendingSent(request{Target: "notSent", ID: q[0].ID, Name: q[0].MID}); e != nil {
		t.Fatal(e)
	}
	jobs, e = again.mailings()
	if e != nil || jobs[0].Failed != 1 || jobs[0].Uncertain != 0 {
		t.Fatal(jobs, e)
	}
}
func TestMailingHistoryRemoval(t *testing.T) {
	for _, finished := range []bool{false, true} {
		r, s := mailingFixture(t)
		file := t.TempDir() + "/test.txt"
		if err := os.WriteFile(file, []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		r.Draft.Paths = []string{file}
		r.Draft.Mailing.Title = "  internal-only-name  "
		if err := s.createMailing(r); err != nil {
			t.Fatal(err)
		}
		other := r
		other.Name = "other"
		other.Draft.Mailing = &mailingOptions{Interval: 3}
		if err := s.createMailing(other); err != nil {
			t.Fatal(err)
		}
		submit := func(_ request, wire []byte, _ []string) error {
			if bytes.Contains(wire, []byte("internal-only-name")) {
				t.Fatal("private title leaked")
			}
			return nil
		}
		if err := s.send(r, submit); err != nil {
			t.Fatal(err)
		}
		if finished {
			r.ID = 2
			if err := s.send(r, submit); err != nil {
				t.Fatal(err)
			}
		}
		report, err := s.mailingReport(r.Name)
		if err != nil || len(report) != 2 {
			t.Fatal(report, err)
		}
		if err := s.insert(folder{Remote: "INBOX"}, 1, 10, letter{MessageID: "<answer>", Refs: []string{report[0].Mid}}, "", ""); err != nil {
			t.Fatal(err)
		}
		list, err := s.mailings()
		if err != nil || len(list) != 2 {
			t.Fatal(list, err)
		}
		for _, j := range list {
			if j.Job == r.Name && (j.Title != "internal-only-name" || j.Subject != r.Draft.Subject) {
				t.Fatal(j)
			}
		}
		req := request{Name: r.Name, Target: r.Target, Size: 2}
		if err := s.removeMailing(req); err == nil {
			t.Fatal("removed a changed queue")
		}
		req.Size = 1
		if finished {
			req.Size = 0
		}
		if err := s.removeMailing(req); err != nil {
			t.Fatal(err)
		}
		list, err = s.mailings()
		if err != nil || len(list) != 1 || list[0].Job != "other" || list[0].Title != "" {
			t.Fatal(list, err)
		}
		for _, table := range []string{"mailing_files", "mailing_titles", "mailing_items", "mailings"} {
			if count(t, s, "SELECT count(*) FROM "+table+" WHERE job='job-a'") != 0 {
				t.Fatal(table)
			}
		}
		if count(t, s, "SELECT count(*) FROM messages") != 3-req.Size || count(t, s, "SELECT count(*) FROM sent_queue") != 2-req.Size {
			t.Fatal("sent copies or reply lost")
		}
		r.ID = 2
		if err := s.send(r, func(request, []byte, []string) error { t.Fatal("continued after deletion"); return nil }); err == nil {
			t.Fatal("missing job")
		}
	}
}

func TestRemovingMailingPreservesUnconfirmedSubmission(t *testing.T) {
	r, s := mailingFixture(t)
	if err := s.createMailing(r); err != nil {
		t.Fatal(err)
	}
	if err := s.send(r, func(request, []byte, []string) error { return unconfirmedSMTP }); err != unconfirmedSMTP {
		t.Fatal(err)
	}
	r.Size = 1
	r.ID = 1
	if err := s.removeMailing(r); err != nil {
		t.Fatal(err)
	}
	pending, err := s.pendingSent()
	if err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	if err := s.resolvePendingSent(request{Target: "sent", ID: pending[0].ID, Name: pending[0].MID}); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages") != 1 || count(t, s, "SELECT count(*) FROM mailings") != 0 {
		t.Fatal("pending result lost or report restored")
	}
}

func TestMailingValidation(t *testing.T) {
	r, s := mailingFixture(t)
	if _, _, e := outgoing(r.Draft); e == nil {
		t.Fatal("template sent as regular message")
	}
	for _, input := range []string{"Aa@example.test", "b@invalid,c@example.test", "broken", "a@example.test\r\nBcc: other@example.test"} {
		r.Recipients[1].Address = input
		if e := s.createMailing(r); e == nil {
			t.Fatal(input)
		}
	}
	r.Recipients[1].Address = "b@example.test"
	r.Recipients[1].Name = "other@example.test"
	if e := s.createMailing(r); e == nil {
		t.Fatal("another address in recipient name")
	}
	r.Recipients[1].Name = ""
	for _, change := range []func(*draft){func(d *draft) { d.CC = "c@example.test" }, func(d *draft) { d.To = "c@example.test" }, func(d *draft) { d.Parent = "<id>" }, func(d *draft) { d.Paths = []string{"/missing"} }} {
		next := r
		change(&next.Draft)
		if e := s.createMailing(next); e == nil {
			t.Fatal("invalid job")
		}
	}
	if count(t, s, "SELECT count(*) FROM mailings") != 0 {
		t.Fatal("partial enqueue")
	}
	d, e := personalize(r.Draft, r.Recipients[1])
	if e != nil || !strings.HasPrefix(d.Body, "Здравствуйте!\n\n") || !strings.HasPrefix(d.HTML, "<div>Здравствуйте!</div>") {
		t.Fatal(d, e)
	}
	r.Draft.Body = "Здравствуйте, {Имя}!"
	r.Draft.HTML = "<b>Здравствуйте, {Имя}!</b><a href='https://example.test/{Имя}'>link</a>"
	d, e = personalize(r.Draft, mailingRecipient{"A & <B>", "user@example.test"})
	if e != nil || d.Body != "Здравствуйте, A & <B>!" || d.HTML != "<b>Здравствуйте, A &amp; &lt;B&gt;!</b><a href='https://example.test/{Имя}'>link</a>" {
		t.Fatal(d, e)
	}
}

func TestLocalizedMailing(t *testing.T) {
	person := mailingRecipient{Name: "A & B", Address: "user@example.test"}
	d := draft{Subject: "Hi {Name}", Body: "Message", HTML: "<p>Message</p>", Mailing: &mailingOptions{Greeting: true, GreetingTemplate: "Hello, {Name}!"}}
	got, err := personalize(d, person)
	if err != nil || got.Body != "Hello, A & B!\n\nMessage" || got.Subject != "Hi A & B" || got.HTML != "<div>Hello, A &amp; B!</div><div><br></div><p>Message</p>" {
		t.Fatalf("English greeting: %+v %v", got, err)
	}
	got, err = personalize(d, mailingRecipient{Address: person.Address})
	if err != nil || got.Body != "Hello!\n\nMessage" {
		t.Fatalf("Missing name: %+v %v", got, err)
	}
	d.Mailing.GreetingTemplate = ""
	got, err = personalize(d, person)
	if err != nil || got.Body != "Здравствуйте, A & B!\n\nMessage" || got.Subject != "Hi {Name}" {
		t.Fatal("Legacy greeting changed")
	}
	d.Mailing.GreetingTemplate = "Hello, {Name}!"
	d.Body = "Hello {Name} / {Имя}"
	d.HTML = `<a href="https://example.test/{Name}">Hello {Name} / {Имя}</a>`
	got, err = personalize(d, person)
	if err != nil || got.Body != "Hello A & B / A & B" || got.HTML != `<a href="https://example.test/{Name}">Hello A &amp; B / A &amp; B</a>` {
		t.Fatalf("Mixed placeholders: %+v %v", got, err)
	}
	if d.Mailing.replaceName("{Name}", "{Имя}") != "{Имя}" {
		t.Fatal("Name was interpolated twice")
	}
}
