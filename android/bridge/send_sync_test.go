//go:build integration

package bridge

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
	"github.com/emersion/go-message/mail"
)

type smtpEnvelope struct {
	from    string
	to      []string
	message []byte
}

type localSMTP struct {
	reply    atomic.Int32
	messages chan smtpEnvelope
}

func (s *localSMTP) serve(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		s.handle(conn)
	}
}

func (s *localSMTP) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	c := textproto.NewConn(conn)
	c.PrintfLine("220 localhost")
	var letter smtpEnvelope
	logged := false
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "EHLO "):
			c.PrintfLine("250-localhost")
			c.PrintfLine("250 AUTH PLAIN")
		case strings.HasPrefix(line, "AUTH PLAIN "):
			if line != "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00username\x00password")) {
				c.PrintfLine("535 private auth failure")
				return
			}
			logged = true
			c.PrintfLine("235 OK")
		case logged && strings.HasPrefix(line, "MAIL FROM:"):
			letter.from = strings.TrimPrefix(line, "MAIL FROM:")
			c.PrintfLine("250 OK")
		case logged && strings.HasPrefix(line, "RCPT TO:"):
			letter.to = append(letter.to, strings.TrimPrefix(line, "RCPT TO:"))
			c.PrintfLine("250 OK")
		case logged && line == "DATA":
			c.PrintfLine("354 Continue")
			var err error
			letter.message, err = c.ReadDotBytes()
			if err != nil {
				return
			}
			s.messages <- letter
			if code := s.reply.Load(); code > 0 {
				c.PrintfLine("%d private status", code)
			}
			return
		case line == "QUIT":
			c.PrintfLine("221 Bye")
			return
		default:
			c.PrintfLine("500 Unexpected")
			return
		}
	}
}

func checkOutgoingMIME(t *testing.T, letter smtpEnvelope, d mobileDraft) {
	t.Helper()
	if letter.from != "<"+composeFrom+">" || !slices.Equal(letter.to, []string{"<a@example.test>", "<b@example.test>", "<c@example.test>"}) {
		t.Fatal("incorrect SMTP envelope")
	}
	reader, err := mail.CreateReader(bytes.NewReader(letter.message))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	subject, err := reader.Header.Subject()
	if err != nil || subject != d.Subject || reader.Header.Get("In-Reply-To") != d.Parent ||
		reader.Header.Get("References") != d.Refs[0]+" "+d.Parent || reader.Header.Get("Message-ID") == "" {
		t.Fatal("incorrect subject or thread headers")
	}
	body, attachments := false, 0
	for {
		p, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(p.Body)
		if err != nil {
			t.Fatal(err)
		}
		switch h := p.Header.(type) {
		case *mail.AttachmentHeader:
			name, err := h.Filename()
			if err != nil || attachments >= len(d.Files) || name != d.Files[attachments].Name || string(data) != "file content" {
				t.Fatal("attachment corrupted")
			}
			attachments++
		case *mail.InlineHeader:
			body = body || strings.Contains(string(data), d.Body)
		}
	}
	if !body || attachments != len(d.Files) {
		t.Fatal("body or attachment missing")
	}
}

// This peer accepts only the read-only, single-UID preflight. In particular
// it rejects SELECT, UID SEARCH ALL, content fetches and all changes.
func serveSourceLookup(conn net.Conn, valid, uid int, result string) error {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	c := textproto.NewConn(conn)
	c.PrintfLine("* OK Ready")
	searched := false
	for {
		line, err := c.ReadLine()
		if err != nil {
			return err
		}
		tag, cmd, _ := strings.Cut(line, " ")
		cmd = strings.ReplaceAll(cmd, "\"", "")
		cmd = strings.ReplaceAll(cmd, "CHARSET UTF-8 ", "")
		switch cmd {
		case "CAPABILITY":
			c.PrintfLine("* CAPABILITY IMAP4rev1")
		case "LOGIN imap-test imap-pass":
		case "EXAMINE Drafts":
			c.PrintfLine("* 2 EXISTS")
			c.PrintfLine("* OK [UIDVALIDITY %d] current", valid)
		case fmt.Sprintf("UID SEARCH UID %d UNDELETED", uid):
			if searched || valid != 71 {
				return fmt.Errorf("searched stale UID or searched twice")
			}
			searched = true
			if result == "disconnect" {
				return nil
			}
			c.PrintfLine("* SEARCH%s", result)
		case "LOGOUT":
			c.PrintfLine("* BYE Logout")
			c.PrintfLine("%s OK done", tag)
			if !searched && valid == 71 {
				return fmt.Errorf("missing UID check")
			}
			return nil
		default:
			return fmt.Errorf("unexpected command %s", cmd)
		}
		c.PrintfLine("%s OK done", tag)
	}
}

func TestSMTPSend(t *testing.T) {
	// Scope test certificate trust to this child and local servers only.
	if os.Getenv("KOTLETTER_SMTP_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSMTPSend$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_SMTP_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	certs := httptest.NewTLSServer(nil)
	certs.Close()
	pool := x509.NewCertPool()
	pool.AddCert(certs.Certificate())
	x509.SetFallbackRoots(pool)
	listener := func() (net.Listener, int) {
		ln, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln, ln.Addr().(*net.TCPAddr).Port
	}
	smtpListener, smtpPort := listener()
	smtp := localSMTP{messages: make(chan smtpEnvelope, 10)}
	go smtp.serve(smtpListener)
	const host, user, pw = "127.0.0.1", "username", "password"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	checkError(t, CheckSMTP(host, smtpPort, user, "bad"), "authentication")
	must(CheckSMTP(host, smtpPort, user, pw))
	checkError(t, CheckSMTPWithSecurity(host, smtpPort, user, pw, "none"), "invalid")
	checkError(t, CheckSMTPWithSecurity(host, smtpPort, user, pw, ""), "invalid")
	if len(smtp.messages) != 0 {
		t.Fatal("credential check submitted mail")
	}

	imapListener, imapPort := listener()
	backend := memory.New()
	u, err := backend.Login(nil, user, pw)
	must(err)
	must(u.CreateMailbox("Sent"))
	sent, err := u.GetMailbox("Sent")
	must(err)
	srv := server.New(backend)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(imapListener)
	defer srv.Close()
	dir := t.TempDir()
	m := account(t, dir)
	configureSent(t, m, "Sent")
	syncAll := func() { t.Helper(); must(m.SyncAll(host, imapPort, user, pw)) }
	syncAll()

	d := composeForTest(t, m, "new")
	d.Subject, d.To, d.CC = "Письмо", "a@example.test; b@example.test", "c@example.test"
	d.Body, d.Parent, d.Refs = "Проверка", "<p@example.test>", []string{"<prev@example.test>"}
	d.Files = []draftPart{uploadPart(t, m, "документ.txt", []byte("file content"))}
	d = saveOutgoing(t, m, d)
	send := func() error { return m.SendDraft(d.Key, d.Revision, host, smtpPort, user, pw, host, imapPort) }
	pending := func(n int) []submissionPreview {
		t.Helper()
		raw, err := m.PendingSubmissions()
		var rows []submissionPreview
		if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != n || bytes.Contains(raw, []byte("file content")) {
			t.Fatalf("pending count %d, want %d, err=%v", len(rows), n, err)
		}
		return rows
	}
	checkCount := func(query string, want int) {
		t.Helper()
		db, err := m.readOnlyDB()
		must(err)
		defer db.Close()
		var got int
		must(db.QueryRow(query).Scan(&got))
		if got != want {
			t.Fatalf("%s: %d, want %d", query, got, want)
		}
	}

	// A definitive rejection must preserve the draft and release the key.
	smtp.reply.Store(550)
	checkError(t, send(), "smtp")
	pending(0)
	<-smtp.messages
	if opened, err := m.loadDraft(d.Key); err != nil || opened.Revision != d.Revision {
		t.Fatal("draft lost after refusal")
	}
	smtp.reply.Store(250)
	must(send())
	checkOutgoingMIME(t, <-smtp.messages, d)
	if _, err := m.loadDraft(d.Key); !os.IsNotExist(err) {
		t.Fatal("acknowledged draft remained on disk")
	}
	checkCount("SELECT count(*) FROM sent_queue WHERE stage=1", 1)
	checkError(t, send(), "pending")
	syncAll()
	syncAll()
	checkCount("SELECT count(*) FROM sent_queue", 0)
	checkCount("SELECT count(*) FROM messages WHERE remote='Sent' AND seen", 1)
	checkError(t, send(), "stale")

	// Hold APPEND on one draft while sending a different letter from the
	// same profile. Both the editor and IMAP use separate mailbox handles.
	{
		worker, db := draftFixture(t)
		editor := &Mailbox{root: worker.root}
		draftSQL(t, db, "INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES('Sent','Отправленные','/',1,1,1)")
		upload := saveOutgoing(t, worker, mobileDraft{Key: newDraftKey(), From: composeFrom, To: "a@example.test", Subject: "Uploading", Body: "draft"})
		started, release := make(chan struct{}), make(chan struct{})
		peer := draftPeer{uidPlus: true, beforeAck: func() {
			close(started)
			select {
			case <-release:
			case <-time.After(6 * time.Second):
			}
		}}
		ln, port := listener()
		served, synced := make(chan error, 1), make(chan error, 1)
		go func() {
			conn, err := ln.Accept()
			if err == nil {
				err = peer.serve(conn)
			}
			served <- err
		}()
		go func() { synced <- worker.SyncDrafts(host, port, "user", "secret", composeFrom) }()
		select {
		case <-started:
		case err := <-synced:
			t.Fatal("no draft APPEND", err)
		case <-time.After(4 * time.Second):
			t.Fatal("draft upload never started")
		}
		// The UI refreshes its list of uncertain submissions on every
		// reload. That read must not queue behind IMAP and starve SMTP.
		if pending, err := editor.PendingSubmissions(); err != nil || string(pending) != "[]" {
			t.Fatal("unexpected pending submissions", err)
		}
		out := d
		out.Key, out.Revision = newDraftKey(), ""
		out.Files = []draftPart{uploadPart(t, editor, "file.txt", []byte("file content"))}
		out = saveOutgoing(t, editor, out)
		submitted := make(chan error, 1)
		go func() { submitted <- editor.SendDraft(out.Key, out.Revision, host, smtpPort, user, pw, host, port) }()
		select {
		case err := <-submitted:
			must(err)
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("SMTP waited for another draft")
		}
		select {
		case err := <-synced:
			t.Fatal("SMTP or the list refresh waited for APPEND", err)
		default:
		}
		checkOutgoingMIME(t, <-smtp.messages, out)
		// The draft whose UID is changing must still wait for its own
		// APPEND. Then check the new UID against the server before SMTP.
		check, checkPort := listener()
		checked := make(chan error, 1)
		go func() {
			conn, err := check.Accept()
			if err == nil {
				err = serveSourceLookup(conn, 71, 20, "")
			}
			checked <- err
		}()
		go func() {
			submitted <- editor.SendWithSettings(upload.Key, upload.Revision, host, smtpPort, user, pw, "TLS", host, checkPort, "imap-test", "imap-pass")
		}()
		select {
		case err := <-submitted:
			close(release)
			t.Fatal("used a draft with an unconfirmed UID", err)
		case <-time.After(100 * time.Millisecond):
		}
		close(release)
		must(<-served)
		must(<-synced)
		checkError(t, <-submitted, "draft_changed")
		must(<-checked)
		if len(peer.appends) != 1 || len(smtp.messages) != 0 {
			t.Fatal("unexpected APPEND or SMTP replay")
		}
	}

	// If the final reply is lost, a restart and sync must not replay it.
	d.Key, d.Revision = newDraftKey(), ""
	d = saveOutgoing(t, m, d)
	smtp.reply.Store(0)
	checkError(t, send(), "uncertain")
	<-smtp.messages
	m = account(t, dir)
	syncAll()
	checkError(t, send(), "pending")
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "pending")
	row := pending(1)[0]
	if row.Key != d.Key || row.Subject != d.Subject || row.Token == "" {
		t.Fatal("wrong pending preview")
	}
	found, err := m.CheckSubmission(row.Token, host, imapPort, user, pw)
	must(err)
	if found {
		t.Fatal("unrelated message with matching subject treated as a copy")
	}
	pending(1)
	must(m.ResolveSubmission(row.Token, false))
	checkError(t, m.ResolveSubmission(row.Token, true), "stale")
	pending(0)
	if opened, err := m.loadDraft(d.Key); err != nil || opened.Revision != d.Revision {
		t.Fatal("draft lost after negative resolution")
	}
	if len(smtp.messages) != 0 {
		t.Fatal("message replayed after restart or resolution")
	}

	// A new explicit attempt is accepted by the provider but loses its
	// final reply. The server already saved a copy. No second APPEND.
	checkError(t, send(), "uncertain")
	letter := <-smtp.messages
	must(sent.CreateMessage([]string{imap.SeenFlag}, time.Now(), bytes.NewReader(letter.message)))
	token := pending(1)[0].Token
	found, err = m.CheckSubmission(token, host, imapPort, user, pw)
	must(err)
	if !found {
		t.Fatal("matching provider-saved copy not found")
	}
	must(m.ResolveSubmission(token, true))
	pending(0)
	syncAll()
	syncAll()
	checkCount("SELECT count(*) FROM sent_queue", 0)
	checkCount("SELECT count(*) FROM messages WHERE remote='Sent'", 2)
	if _, err := m.loadDraft(d.Key); !os.IsNotExist(err) || len(smtp.messages) != 0 {
		t.Fatal("unexpected replay or draft after resolution")
	}

	// The same SMTP path must retire an already mirrored server draft
	// only after acceptance. Include two names for identical content.
	draftListener, draftPort := listener()
	peer := draftPeer{uidPlus: true, uids: []string{"9"}}
	m, db := draftFixture(t)
	draftSQL(t, db, "INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES('Sent','Отправленные','/',1,1,1)")
	syncDrafts := func() {
		t.Helper()
		if !m.HasDraftWork() {
			t.Fatal("no draft work")
		}
		done := make(chan error, 1)
		go func() {
			c, e := draftListener.Accept()
			if e == nil {
				e = peer.serve(c)
			}
			done <- e
		}()
		must(m.SyncDrafts(host, draftPort, "user", "secret", composeFrom))
		must(<-done)
	}
	d.Key, d.Revision = newDraftKey(), ""
	p := uploadPart(t, m, "one.txt", []byte("file content"))
	dup := draftPart{Token: p.Token + ".1", Name: "two.txt", Size: p.Size}
	must(m.duplicatePart(dup.Token, dup.Size))
	d.Files = []draftPart{p, dup}
	d = saveOutgoing(t, m, d)
	syncDrafts()
	if len(peer.appends) != 1 || !strings.Contains(peer.appends[0], p.Name) || !strings.Contains(peer.appends[0], dup.Name) {
		t.Fatal("mirrored draft lost a MIME part")
	}
	checkedSend := func(valid, uid int, result string) error {
		t.Helper()
		preflight, port := listener()
		done := make(chan error, 1)
		go func() {
			c, e := preflight.Accept()
			if e == nil {
				e = serveSourceLookup(c, valid, uid, result)
			}
			done <- e
		}()
		err := m.SendWithSettings(d.Key, d.Revision, host, smtpPort, user, pw, "TLS", host, port, "imap-test", "imap-pass")
		preflight.Close()
		if peerErr := <-done; peerErr != nil {
			t.Fatalf("draft lookup: %v, send error: %v", peerErr, err)
		}
		return err
	}
	checkError(t, checkedSend(72, 20, " 20"), "draft_changed")
	checkError(t, checkedSend(71, 20, ""), "draft_changed")
	checkError(t, checkedSend(71, 20, " 21"), "draft_changed")
	if err := checkedSend(71, 20, "disconnect"); err == nil {
		t.Fatal("failed open after disconnect")
	}
	if len(smtp.messages) != 0 {
		t.Fatal("sent a stale or unverified draft")
	}
	smtp.reply.Store(550)
	checkError(t, checkedSend(71, 20, " 20"), "smtp")
	<-smtp.messages
	if m.HasDraftWork() {
		t.Fatal("rejected draft was queued for removal")
	}
	smtp.reply.Store(250)
	must(checkedSend(71, 20, " 20"))
	checkOutgoingMIME(t, <-smtp.messages, d)
	syncDrafts()
	if len(peer.appends) != 1 || !slices.Equal(peer.expunges, []string{"20"}) || !slices.Equal(peer.uids, []string{"9"}) || m.HasDraftWork() {
		t.Fatal("sent draft cleanup affected wrong server messages")
	}

	// A directly opened server message may not have a link yet. A stale
	// server draft cannot be submitted and rejection must keep its UID.
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-131,'Drafts',71,9,'t',100,'me','Subject',1,'{"Address":"me@example.test","To":"a@example.test","Subject":"Subject","Body":"Text"}')`)
	ref, err := m.submissionSource("server--131")
	must(err)
	if ref.uid != 9 || ref.valid != 71 || ref.remote != "Drafts" {
		t.Fatal("incorrect server identity before save")
	}
	d = saveOutgoing(t, m, openDraftForTest(t, m, "server--131"))
	checkError(t, checkedSend(71, 9, ""), "draft_changed")
	if len(smtp.messages) != 0 {
		t.Fatal("sent a server draft already removed by another client")
	}
	smtp.reply.Store(550)
	checkError(t, checkedSend(71, 9, " 9"), "smtp")
	<-smtp.messages
	if m.HasDraftWork() {
		t.Fatal("unchanged rejected draft queued for replacement")
	}
	var n int
	must(db.QueryRow("SELECT count(*) FROM draft_links WHERE key=? AND uid=9 AND retire=0 AND pending_mid='' AND digest=?", d.Key, d.Revision).Scan(&n))
	if n != 1 {
		t.Fatal("unchanged rejected draft lost identity")
	}
}
