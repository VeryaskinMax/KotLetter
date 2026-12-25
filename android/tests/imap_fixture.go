// Local IMAPS fixture. Run from android/bridge so the server uses the same
// pinned go-imap implementation as mailcore's TestIMAPDownloadOverTLS.
//
//	go run -mod=readonly ../tests/imap_fixture.go -ca "$work/ca.pem"
//
// Use a new temporary directory. Only the public CA is written. Create
// "$work/new-mail" to make the next login see one more message.
// "$work/reader-test" enables the multipart sample and persistent test flags.
// With -compose, Drafts and Sent survive reconnects until the process exits.
// The loopback SMTPS sink never relays. Look in the CA directory for
// smtp-1.eml, Drafts-1.eml, Sent-1.eml, etc. Captures survive UID EXPUNGE.
// -moves adds persistent INBOX/Archive/Trash, UID MOVE and an independent
// second@example.test profile. A file named deny-move simulates missing rights.
// With -compose -moves, create threads-test before launch for a conversation
// spanning INBOX and Sent in the first profile. Optional -idle still works.
// Add folder-mail-test alongside threads-test with -idle to enable Junk and
// deliveries to both profiles via new-mail-archive, new-mail-sent, new-mail-trash,
// new-mail-drafts and new-mail-junk. Append -2, -3, ... for later deliveries.
// ignore-move/ignore-store return OK without a change, reset-archive bumps UIDVALIDITY.
// With -idle, create new-mail, new-mail-2, ... in order to deliver unread
// messages, even during IDLE. Use second/ for the other profile with -moves.
// The no-idle marker simulates a server without IDLE on the next login.
// drop-idle closes one established IDLE connection without an IMAP BYE.
// parallel-test adds third and fourth profiles, and permits holding a single
// login with pause-reader, pause-second, pause-third or pause-fourth.
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/server"
)

const login = "reader@example.test"
const secondLogin = "second@example.test"
const thirdLogin = "third@example.test"
const fourthLogin = "fourth@example.test"
const pass = "Fixture123"

// Keep the ending outside the abbreviated list preview.
const greeting = "Письмо доставлено через IMAP. Кириллица работает. " +
	"В пятницу мы едем на выставку и планируем встретиться у входа за полчаса до начала. " +
	"Присоединяйтесь к нам, если будет время. После выставки можно зайти в небольшое кафе у реки. " +
	"До встречи на набережной!"

// A real blue 80x40 PNG is available offline via cid. The remote image must
// never load. The .invalid domain is deliberately non-routable.
const meeting = `Content-Type: multipart/mixed; boundary="mix"

--mix
Content-Type: multipart/alternative; boundary="alt"

--alt
Content-Type: text/plain; charset=utf-8
Content-Transfer-Encoding: 8bit

Встречаемся у входа в парк в шесть.
--alt
Content-Type: multipart/related; boundary="related"

--related
Content-Type: text/html; charset=utf-8
Content-Transfer-Encoding: 8bit

<!doctype html><html><body><table><tr><td><b>Встреча в парке</b></td></tr></table>
<p><a href="https://example.invalid/park">Карта парка</a></p>
<img src="cid:blue@example.test" width="80" height="40" alt="Синий прямоугольник">
<img src="https://images.example.invalid/photo.png" alt="Внешнее изображение">
</body></html>
--related
Content-Type: image/png; name="blue.png"
Content-Disposition: inline; filename="blue.png"
Content-Id: <blue@example.test>
Content-Transfer-Encoding: base64

iVBORw0KGgoAAAANSUhEUgAAAFAAAAAoCAIAAADmAupWAAAAQklEQVR42u3PMQ0A
AAgDsEnEvxnmgocmNdBk9hdhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFh
YWFhYeFbBYQoXHHeot96AAAAAElFTkSuQmCC
--related--
--alt--
--mix
Content-Type: text/plain; charset=utf-8; name="check.txt"
Content-Disposition: attachment; filename="check.txt"
Content-Transfer-Encoding: base64

S290TGV0dGVyIGF0dGFjaG1lbnQgY2hlY2sK
--mix--
`

type fixture struct {
	start   time.Time
	next    string
	mu      sync.Mutex
	flags   map[uint32][]string
	folders map[string]*composeFolder
	address string
	other   *fixture
	seed    sync.Once
	updates chan backend.Update
	threads bool
}

// Every connection has a private mailbox snapshot. Only the reader test
// shares two IMAP flags between connections to this fixture process.
func (f *fixture) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	for f.address != user && f.other != nil {
		f = f.other
	}
	if user != f.address || password != pass {
		fmt.Println("AUTH_REJECTED")
		return nil, backend.ErrInvalidCredentials
	}
	dir := filepath.Dir(f.next)
	name, _, _ := strings.Cut(f.address, "@")
	_, parallel := os.Stat(filepath.Join(dir, "parallel-test"))
	if parallel == nil {
		fmt.Println("LOGIN_START", name)
		defer fmt.Println("LOGIN_END", name)
	}
	// Let an emulator test terminate the client mid-login, before it commits
	// the account. Never block a connection indefinitely if the test exits.
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
		_, all := os.Stat(filepath.Join(dir, "pause-login"))
		_, one := os.Stat(filepath.Join(dir, "pause-"+name))
		if all != nil && (parallel != nil || one != nil) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	u, err := memory.New().Login(info, "username", "password")
	if err != nil {
		return nil, err
	}
	for name := range f.folders {
		if name == "INBOX" {
			continue
		}
		if err := u.CreateMailbox(name); err != nil {
			return nil, err
		}
	}
	if f.threads {
		shared := f.folders["INBOX"]
		f.seed.Do(func() {
			f.seedThreads()
			f.startDeliveries()
		})
		shared.mu.Lock()
		fmt.Println("AUTH_OK", len(shared.Messages))
		shared.mu.Unlock()
		return observer{u, f}, nil
	}
	folder, err := u.GetMailbox("INBOX")
	if err != nil {
		return nil, err
	}
	box := folder.(*memory.Mailbox)
	box.Messages = nil
	_, markerErr := os.Stat(filepath.Join(filepath.Dir(f.next), "reader-test"))
	reader := markerErr == nil
	type letter struct {
		from, subject, body string
		flags               []string
	}
	messages := []letter{
		{"Наталья Жукова", "Встреча в пятницу", "Встречаемся у входа в парк в шесть.", []string{imap.SeenFlag}},
		{"Лев Фёдоров", "План поездки", "Поезд отправляется утром. Билеты уже куплены.", []string{imap.FlaggedFlag}},
		{"Ольга Крылова", "Привет с сервера", greeting, nil},
	}
	if user == secondLogin {
		messages = []letter{{"Сервис", "Второй профиль", "Письмо для второго профиля.", nil}}
	} else if user == thirdLogin || user == fourthLogin {
		messages = []letter{{"Сервис", "Профиль " + name, "Тест параллельной проверки.", nil}}
	}
	if _, err := os.Stat(f.next); f.updates == nil && err == nil {
		messages = append(messages, letter{"Михаил Новиков", "Новое письмо", "Это письмо появилось при повторной загрузке.", nil})
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.next), "empty-mailbox")); err == nil {
		messages = nil
	} else if _, err := os.Stat(filepath.Join(filepath.Dir(f.next), "large-mailbox")); err == nil {
		for i := len(messages); i < 108; i++ {
			messages = append(messages, letter{"Доставка", fmt.Sprintf("Заказ %d", i+1), "Статус изменился.", nil})
		}
	}
	for i, m := range messages {
		date := f.start.Add(time.Duration(i-max(3, len(messages)-1)) * time.Hour)
		raw := fmt.Sprintf("From: %s <sender%d@example.test>\r\nTo: %s\r\nSubject: %s\r\n"+
			"Message-ID: <fixture-%d@example.test>\r\nDate: %s\r\nMIME-Version: 1.0\r\n",
			mime.BEncoding.Encode("UTF-8", m.from), i+1, user, mime.BEncoding.Encode("UTF-8", m.subject),
			i+1, date.Format(time.RFC1123Z))
		if reader && i == 0 {
			raw += strings.ReplaceAll(meeting, "\n", "\r\n")
		} else {
			raw += "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + m.body + "\r\n"
		}
		if err := box.CreateMessage(m.flags, date, strings.NewReader(raw)); err != nil {
			return nil, err
		}
	}
	fmt.Println("AUTH_OK", len(messages))
	if shared := f.folders["INBOX"]; shared != nil {
		f.seed.Do(func() {
			shared.Messages = box.Messages
			shared.next = uint32(len(box.Messages)) + 1
			f.startDeliveries()
		})
		return observer{u, f}, nil
	}
	if reader || f.folders != nil {
		f.mu.Lock()
		f.restore(box)
		f.mu.Unlock()
		return observer{u, f}, nil
	}
	return observer{User: u}, nil
}

// Each step uses a different subject. Only the RFC reply headers connect the
// messages. The latest one is seen while the original is unread and starred.
func (f *fixture) seedThreads() {
	f.folders["INBOX"].Messages = nil // remove the memory backend's default message
	const designer = "design@example.test"
	chain := []struct {
		folder, subject, body string
		flags                 []string
	}{
		{"INBOX", "Первый макет", "Предлагаю первый вариант обложки.", []string{imap.FlaggedFlag}},
		{"Sent", "Правки редактора", "Пожалуйста, измените заголовок.", []string{imap.SeenFlag}},
		{"INBOX", "Второй макет", "Заголовок исправлен.", []string{imap.SeenFlag}},
		{"INBOX", "Финальный макет", "Обложка готова к печати.", []string{imap.SeenFlag}},
	}
	var refs []string
	add := func(box, id, from, to, subject, body string, flags []string, age int) {
		date := f.start.Add(-time.Duration(age) * time.Minute)
		headers := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: %s\r\nDate: %s\r\n",
			from, to, mime.BEncoding.Encode("UTF-8", subject), id, date.Format(time.RFC1123Z))
		if len(refs) > 0 {
			headers += "In-Reply-To: " + refs[len(refs)-1] + "\r\nReferences: " + strings.Join(refs, " ") + "\r\n"
		}
		raw := headers + "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n" +
			"Content-Transfer-Encoding: 8bit\r\n\r\n" + body + "\r\n"
		b := f.folders[box]
		if _, err := os.Stat(filepath.Join(b.dir, "html-layout-test")); err == nil {
			html := "<body style=\"padding:0;margin:0\">" + body + "</body>"
			if id == "<layout-4@example.test>" {
				html = `<table width="760" style="min-width:760px!important;background:#eaf2ff"><tr><td style="padding:24px"><table width="692"><tr><td nowrap style="font-size:18px;color:#192245">` +
					body + `</td><td align="right" style="width:48px;color:white;background:#006666">END</td></tr></table></td></tr></table>`
			}
			raw = headers + "MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"layout\"\r\n\r\n" +
				"--layout\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + body +
				"\r\n--layout\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + html + "\r\n--layout--\r\n"
		}
		if err := b.CreateMessage(flags, date, strings.NewReader(raw)); err != nil {
			log.Fatal(err)
		}
		b.next++
	}
	add("INBOX", "<separate@example.test>", "hello@example.test", login, "Привет с сервера", greeting, nil, 5)
	for i, step := range chain {
		id := fmt.Sprintf("<layout-%d@example.test>", i+1)
		from, to := designer, login
		if step.folder == "Sent" {
			from, to = to, from
		}
		add(step.folder, id, from, to, step.subject, step.body, step.flags, len(chain)-i)
		refs = append(refs, id)
	}
}

// Only -idle wraps the backend with asynchronous update support. go-imap
// routes updates to selected mailboxes by username, including during IDLE.
type idleBackend struct{ *fixture }

func (f idleBackend) Updates() <-chan backend.Update { return f.updates }

func (u observer) Username() string {
	if u.reader != nil && u.reader.updates != nil {
		return u.reader.address
	}
	return u.User.Username()
}

func (f *fixture) startDeliveries() {
	if f.updates == nil {
		return
	}
	for name, box := range f.folders {
		if name == "INBOX" || f.folders["Junk"] != nil {
			go f.deliver(box)
		}
	}
}

func (f *fixture) deliver(box *composeFolder) {
	name := box.Name()
	suffix := ""
	title := "Новое письмо"
	// The Mac transfer fixture has a subject rule for invoices. A second
	// delivery can verify the rule without affecting ordinary IDLE tests.
	if _, err := os.Stat(filepath.Join(box.dir, "transfer-test")); err == nil {
		title = "Invoice"
	}
	body := "Это письмо появилось при повторной загрузке."
	if name != "INBOX" {
		suffix = "-" + strings.ToLower(name)
		title = "Проверка " + name
		body = fmt.Sprintf("Тест доставки в папку %s для %s.", name, f.address)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for n := 1; ; n++ {
		path := filepath.Join(box.dir, "new-mail"+suffix)
		subject := title
		if n > 1 {
			path += fmt.Sprintf("-%d", n)
			subject += fmt.Sprintf(" %d", n)
		}
		for {
			if _, err := os.Stat(path); err == nil {
				break
			}
			<-tick.C
		}
		date := time.Now().UTC()
		raw := fmt.Sprintf("From: Test <delivery@example.test>\r\nTo: %s\r\nSubject: %s\r\n"+
			"Message-ID: <delivery%s-%d-%s>\r\nDate: %s\r\nMIME-Version: 1.0\r\n"+
			"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n"+
			"%s\r\n",
			f.address, mime.BEncoding.Encode("UTF-8", subject), suffix, n, f.address, date.Format(time.RFC1123Z), body)
		box.mu.Lock()
		if err := box.CreateMessage(nil, date, strings.NewReader(raw)); err != nil {
			log.Fatal(err)
		}
		count := len(box.Messages)
		box.Messages[count-1].Uid = box.next
		box.next++
		box.mu.Unlock()
		if name == "INBOX" {
			fmt.Println("DELIVERY", f.address, n)
		} else {
			fmt.Println("FOLDER_DELIVERY", f.address, name, n)
		}
		status := imap.NewMailboxStatus(name, []imap.StatusItem{imap.StatusMessages})
		status.Messages = uint32(count)
		f.updates <- &backend.MailboxUpdate{Update: backend.NewUpdate(f.address, name), MailboxStatus: status}
	}
}

type idleProbe struct{ dir string }

func (idleProbe) Capabilities(server.Conn) []string    { return nil }
func (idleProbe) Command(string) server.HandlerFactory { return nil }
func (p idleProbe) NewConn(c server.Conn) server.Conn  { return idleConn{c, p.dir} }

type idleConn struct {
	server.Conn
	dir string
}

func (c idleConn) Capabilities() []string {
	caps := c.Conn.Capabilities()
	if _, err := os.Stat(filepath.Join(c.dir, "no-idle")); err == nil {
		return slices.DeleteFunc(caps, func(cap string) bool { return cap == "IDLE" })
	}
	return caps
}

func (c idleConn) WriteResp(r imap.WriterTo) error {
	err := c.Conn.WriteResp(r)
	if cont, ok := r.(*imap.ContinuationReq); ok && cont.Info == "idling" && err == nil {
		fmt.Println("IDLE_READY", c.Context().MailboxReadOnly)
		// Simulate an unsolicited FLAGS hint only for the live view test.
		if os.Remove(filepath.Join(c.dir, "flag-hint")) == nil {
			return c.Conn.WriteResp(imap.NewUntaggedResp([]interface{}{uint32(1), imap.RawString("FETCH"), []interface{}{imap.RawString("FLAGS"), []interface{}{}}}))
		}
		if os.Remove(filepath.Join(c.dir, "drop-idle")) == nil {
			go func() {
				select {
				case <-c.Context().LoggedOut:
				case <-time.After(5200 * time.Millisecond):
					c.Close()
					fmt.Println("IDLE_DROPPED")
				}
			}()
		}
	}
	return err
}

// Called under mu. The memory backend changes flag slices in place.
func (f *fixture) restore(box *memory.Mailbox) {
	for _, msg := range box.Messages {
		if saved, ok := f.flags[msg.Uid]; ok {
			msg.Flags = slices.Clone(saved)
		}
	}
}

type observer struct {
	backend.User
	reader *fixture
}
type inbox struct {
	backend.Mailbox
	reader *fixture
}

func (u observer) GetMailbox(name string) (backend.Mailbox, error) {
	if u.reader != nil && u.reader.folders[name] != nil {
		return u.reader.folders[name], nil
	}
	box, err := u.User.GetMailbox(name)
	if err != nil {
		return nil, err
	}
	return inbox{box, u.reader}, nil
}

func (b inbox) ListMessages(uid bool, ids *imap.SeqSet, items []imap.FetchItem, out chan<- *imap.Message) error {
	fmt.Println("FETCH")
	return b.Mailbox.ListMessages(uid, ids, items, out)
}

func (b inbox) UpdateMessagesFlags(uid bool, ids *imap.SeqSet, op imap.FlagsOp, flags []string) error {
	if b.reader == nil || b.Name() != "INBOX" || !uid || (op != imap.AddFlags && op != imap.RemoveFlags) {
		return errors.New("unsupported test write")
	}
	for _, flag := range flags {
		if flag != imap.SeenFlag && flag != imap.FlaggedFlag {
			return errors.New("unsupported test flag")
		}
	}
	f, box := b.reader, b.Mailbox.(*memory.Mailbox)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restore(box)
	if err := box.UpdateMessagesFlags(uid, ids, op, flags); err != nil {
		return err
	}
	for _, msg := range box.Messages {
		if ids.Contains(msg.Uid) {
			f.flags[msg.Uid] = slices.Clone(msg.Flags)
		}
	}
	fmt.Println("FLAGS_UPDATED")
	return nil
}

// These folders are shared between IMAP sessions. memory.Mailbox normally
// recycles the highest UID after EXPUNGE, which would mask stale draft links.
type composeFolder struct {
	*memory.Mailbox
	mu    sync.Mutex
	dir   string
	next  uint32
	peers map[string]*composeFolder
}

func (f *fixture) enableMoves(dir string) {
	for _, name := range []string{"INBOX", "Archive", "Trash"} {
		f.folders[name] = newComposeFolder(name, dir)
	}
	for _, box := range f.folders {
		box.peers = f.folders
	}
	if f.address != login {
		return
	}
	// The UIDs in Archive intentionally differ from sequence numbers.
	b := f.folders["Archive"]
	b.next = 41
	for n := 1; n <= 3; n++ {
		date := f.start.Add(time.Duration(n-4) * time.Hour)
		raw := fmt.Sprintf("From: Archive <archive@example.test>\r\nTo: %s\r\nSubject: %s\r\n"+
			"Message-ID: <archive-%d@example.test>\r\nDate: %s\r\n\r\nArchive message %d\r\n",
			login, mime.BEncoding.Encode("UTF-8", fmt.Sprintf("Архив %d", n)), n, date.Format(time.RFC1123Z), n)
		if err := b.CreateMessage(nil, date, strings.NewReader(raw)); err != nil {
			log.Fatal(err)
		}
		b.Messages[n-1].Uid = b.next
		b.next++
	}
}

func (b *composeFolder) MoveMessages(uid bool, set *imap.SeqSet, name string) error {
	dest := b.peers[name]
	if !uid || dest == nil || dest == b {
		return errors.New("expected UID MOVE to a different mailbox")
	}
	if _, err := os.Stat(filepath.Join(b.dir, "deny-move")); err == nil {
		return errors.New("MOVE rejected by test server")
	}
	if _, err := os.Stat(filepath.Join(b.dir, "ignore-move")); err == nil {
		return nil
	}
	first, second := b, dest
	if b.Name() > name {
		first, second = second, first
	}
	first.mu.Lock()
	defer first.mu.Unlock()
	second.mu.Lock()
	defer second.mu.Unlock()
	b.Messages = slices.DeleteFunc(b.Messages, func(m *memory.Message) bool {
		if !set.Contains(m.Uid) {
			return false
		}
		fmt.Println("UID_MOVE", b.Name(), m.Uid, name, dest.next)
		m.Uid = dest.next
		dest.next++
		dest.Messages = append(dest.Messages, m)
		return true
	})
	return nil
}

func newComposeFolder(name, dir string) *composeFolder {
	u, err := memory.New().Login(nil, "username", "password")
	if err != nil {
		log.Fatal(err)
	}
	if name != "INBOX" {
		if err = u.CreateMailbox(name); err != nil {
			log.Fatal(err)
		}
	}
	b, err := u.GetMailbox(name)
	if err != nil {
		log.Fatal(err)
	}
	return &composeFolder{Mailbox: b.(*memory.Mailbox), dir: dir, next: 1}
}

func (b *composeFolder) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	status, err := b.Mailbox.Status(items)
	if err == nil && slices.Contains(items, imap.StatusUidNext) {
		status.UidNext = b.next
	}
	if err == nil && b.Name() == "Archive" && slices.Contains(items, imap.StatusUidValidity) {
		if _, err := os.Stat(filepath.Join(b.dir, "reset-archive")); err == nil {
			status.UidValidity++
		}
	}
	return status, err
}

func (b *composeFolder) SearchMessages(uid bool, c *imap.SearchCriteria) ([]uint32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Mailbox.SearchMessages(uid, c)
}

func (b *composeFolder) ListMessages(uid bool, ids *imap.SeqSet, items []imap.FetchItem, out chan<- *imap.Message) error {
	// FETCH can outlive the lock. Clone flags, leaving the MIME bytes immutable.
	b.mu.Lock()
	view := *b.Mailbox
	view.Messages = nil
	for _, m := range b.Messages {
		copy := *m
		copy.Flags = slices.Clone(m.Flags)
		view.Messages = append(view.Messages, &copy)
	}
	b.mu.Unlock()
	return view.ListMessages(uid, ids, items, out)
}

func (b *composeFolder) UpdateMessagesFlags(uid bool, ids *imap.SeqSet, op imap.FlagsOp, flags []string) error {
	if _, err := os.Stat(filepath.Join(b.dir, "ignore-store")); err == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Mailbox.UpdateMessagesFlags(uid, ids, op, flags)
}

func (b *composeFolder) Expunge() error { return errors.New("use UID EXPUNGE") }

type uidPlus struct{}

func (uidPlus) Capabilities(server.Conn) []string { return []string{"UIDPLUS"} }
func (uidPlus) Command(name string) server.HandlerFactory {
	switch name {
	case "APPEND":
		return func() server.Handler { return &appendUID{} }
	case "EXPUNGE":
		return func() server.Handler { return &expungeUID{} }
	}
	return nil
}

type appendUID struct{ commands.Append }

func (cmd *appendUID) Handle(c server.Conn) error {
	ctx := c.Context()
	if ctx.User == nil {
		return server.ErrNotAuthenticated
	}
	folder, err := ctx.User.GetMailbox(cmd.Mailbox)
	if err != nil {
		return err
	}
	b, ok := folder.(*composeFolder)
	if !ok {
		return errors.New("unexpected APPEND target")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.CreateMessage(cmd.Flags, cmd.Date, cmd.Message); err != nil {
		return err
	}
	last := len(b.Messages) - 1
	m := b.Messages[last]
	m.Uid = b.next
	if err := capture(b.dir, b.Name(), m.Uid, m.Body); err != nil {
		b.Messages = b.Messages[:last]
		return err
	}
	b.next++
	fmt.Println("APPEND", b.Name(), m.Uid)
	if ctx.Mailbox == b {
		if err := c.WriteResp(imap.NewUntaggedResp([]any{uint32(len(b.Messages)), imap.RawString("EXISTS")})); err != nil {
			return err
		}
	}
	// The memory backend uses UIDVALIDITY 1.
	return &imap.ErrStatusResp{Resp: &imap.StatusResp{
		Type: imap.StatusRespOk, Code: "APPENDUID", Arguments: []any{uint32(1), m.Uid}, Info: "saved",
	}}
}

type expungeUID struct{ ids *imap.SeqSet }

func (cmd *expungeUID) Parse(fields []any) error {
	if len(fields) != 1 {
		return errors.New("expected UID set")
	}
	raw, err := imap.ParseString(fields[0])
	if err != nil {
		return err
	}
	cmd.ids, err = imap.ParseSeqSet(raw)
	return err
}
func (cmd *expungeUID) Handle(server.Conn) error { return errors.New("use UID EXPUNGE") }
func (cmd *expungeUID) UidHandle(c server.Conn) error {
	b, ok := c.Context().Mailbox.(*composeFolder)
	if !ok || c.Context().MailboxReadOnly {
		return server.ErrMailboxReadOnly
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.Messages) - 1; i >= 0; i-- {
		m := b.Messages[i]
		if !cmd.ids.Contains(m.Uid) || !slices.Contains(m.Flags, imap.DeletedFlag) {
			continue
		}
		b.Messages = slices.Delete(b.Messages, i, i+1)
		fmt.Println("UID_EXPUNGE", b.Name(), m.Uid)
		if err := c.WriteResp(imap.NewUntaggedResp([]any{uint32(i + 1), imap.RawString("EXPUNGE")})); err != nil {
			return err
		}
	}
	return nil
}

func capture(dir, prefix string, n uint32, data []byte) error {
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.eml", prefix, n))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// This is a sink. No DNS lookups, outgoing connections or delivery queue.
func serveSMTP(listener net.Listener, dir string, second bool) {
	var counter atomic.Uint32
	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go smtpSession(conn, dir, &counter, second)
	}
}

func smtpSession(conn net.Conn, dir string, counter *atomic.Uint32, second bool) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Minute))
	c := textproto.NewConn(conn)
	c.PrintfLine("220 localhost test sink")
	var auth, from, rcpt bool
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(cmd) {
		case "EHLO":
			c.PrintfLine("250-localhost")
			c.PrintfLine("250-AUTH PLAIN")
			c.PrintfLine("250 8BITMIME")
		case "AUTH":
			method, token, _ := strings.Cut(arg, " ")
			if token == "" {
				c.PrintfLine("334 ")
				token, err = c.ReadLine()
				if err != nil {
					return
				}
			}
			raw, err := base64.StdEncoding.DecodeString(token)
			_, parallel := os.Stat(filepath.Join(dir, "parallel-test"))
			matches := func(address string) bool { return string(raw) == "\x00"+address+"\x00"+pass }
			auth = strings.EqualFold(method, "PLAIN") && err == nil && (matches(login) ||
				second && (matches(secondLogin) || parallel == nil && (matches(thirdLogin) || matches(fourthLogin))))
			if !auth {
				c.PrintfLine("535 invalid credentials")
				return
			}
			fmt.Println("SMTP_AUTH_OK")
			c.PrintfLine("235 authenticated")
		case "MAIL":
			from, rcpt = auth && strings.HasPrefix(strings.ToUpper(arg), "FROM:"), false
			if !from {
				c.PrintfLine("530 authentication required")
				continue
			}
			c.PrintfLine("250 sender accepted")
		case "RCPT":
			if !from || !strings.HasPrefix(strings.ToUpper(arg), "TO:") {
				c.PrintfLine("503 expected sender")
				continue
			}
			rcpt = true
			c.PrintfLine("250 recipient accepted")
		case "DATA":
			if !rcpt {
				c.PrintfLine("503 expected recipient")
				continue
			}
			c.PrintfLine("354 end with dot")
			const limit = 64 << 20
			data, err := io.ReadAll(io.LimitReader(c.DotReader(), limit+1))
			if err != nil || len(data) > limit {
				c.PrintfLine("552 invalid or large message")
				return
			}
			n := counter.Add(1)
			// DotReader unescapes dot-stuffing and canonicalizes CRLF to LF.
			if err := capture(dir, "smtp", n, bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))); err != nil {
				c.PrintfLine("451 storage failure")
				return
			}
			fmt.Println("SMTP_DATA", n)
			from, rcpt = false, false
			c.PrintfLine("250 captured locally")
		case "RSET":
			from, rcpt = false, false
			c.PrintfLine("250 reset")
		case "QUIT":
			c.PrintfLine("221 bye")
			return
		default:
			c.PrintfLine("502 unsupported")
		}
	}
}

func certificate(path string) (tls.Certificate, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	ca := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "KotLetter temporary IMAP test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	root, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf := &x509.Certificate{
		Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("10.0.2.2")},
		NotBefore:   ca.NotBefore, NotAfter: ca.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return tls.Certificate{}, err
	}
	err = pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: root})
	if err = errors.Join(err, file.Close()); err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func main() {
	path := flag.String("ca", "", "new file for the ephemeral public CA certificate")
	port := flag.Int("port", 1993, "loopback IMAPS port (0 for automatic selection)")
	compose := flag.Bool("compose", false, "enable shared Drafts/Sent, UIDPLUS and a loopback SMTPS sink")
	moves := flag.Bool("moves", false, "enable UID MOVE and two independent profiles")
	idle := flag.Bool("idle", false, "enable live test deliveries and IDLE updates")
	smtpPort := flag.Int("smtp-port", 1465, "loopback SMTPS port for -compose (0 for automatic selection)")
	flag.Parse()
	if *path == "" {
		log.Fatal("required: -ca <new file>")
	}
	cert, err := certificate(*path)
	if err != nil {
		log.Fatal(err)
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	listener, err := tls.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port), config)
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Dir(*path)
	_, threadMarker := os.Stat(filepath.Join(dir, "threads-test"))
	_, folderMarker := os.Stat(filepath.Join(dir, "folder-mail-test"))
	threads := *moves && *compose && threadMarker == nil
	profile := func(address, captures string) *fixture {
		f := &fixture{
			start: time.Now().UTC(), next: filepath.Join(dir, "new-mail"),
			flags: make(map[uint32][]string), address: address,
			threads: threads && address == login,
		}
		if *moves || *compose || *idle {
			f.folders = make(map[string]*composeFolder)
		}
		if *compose {
			for _, name := range []string{"Drafts", "Sent"} {
				f.folders[name] = newComposeFolder(name, captures)
			}
		}
		if *moves {
			if threads && *idle && folderMarker == nil {
				f.folders["Junk"] = newComposeFolder("Junk", captures)
			}
			f.enableMoves(captures)
		} else if *idle {
			f.folders["INBOX"] = newComposeFolder("INBOX", captures)
		}
		return f
	}
	f := profile(login, dir)
	if *moves {
		captures := filepath.Join(dir, "second")
		if err := os.Mkdir(captures, 0700); err != nil {
			log.Fatal(err)
		}
		f.other = profile(secondLogin, captures)
		if _, err := os.Stat(filepath.Join(dir, "parallel-test")); err == nil {
			last := f.other
			for _, address := range []string{thirdLogin, fourthLogin} {
				name, _, _ := strings.Cut(address, "@")
				captures := filepath.Join(dir, name)
				if err := os.Mkdir(captures, 0700); err != nil {
					log.Fatal(err)
				}
				last.other = profile(address, captures)
				last = last.other
			}
		}
	}
	var be backend.Backend = f
	if *idle {
		f.updates = make(chan backend.Update)
		for other := f.other; other != nil; other = other.other {
			other.updates = f.updates
		}
		be = idleBackend{f}
	}
	srv := server.New(be)
	if *idle {
		srv.Enable(idleProbe{dir})
	}
	if *compose {
		srv.Enable(uidPlus{})
		sink, err := tls.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *smtpPort), config)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("SMTP_READY", sink.Addr())
		go serveSMTP(sink, dir, *moves)
	}
	srv.ErrorLog = log.New(io.Discard, "", 0)
	fmt.Println("READY", listener.Addr())
	log.Fatal(srv.Serve(listener))
}
