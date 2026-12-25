//go:build integration

package bridge

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// Unlike folderServer, keep the Sent mailbox across logins so we can count
// real APPENDs when the overlapping refresh and subsequent refreshes finish.
type sendDuringFetch struct {
	backend.Backend
	gate *archiveServer
}

func (s sendDuringFetch) Login(info *imap.ConnInfo, login, password string) (backend.User, error) {
	u, err := s.Backend.Login(info, login, password)
	if err != nil {
		return nil, err
	}
	return folderUser{u, s.gate}, nil
}

func TestSendDuringInboxFetch(t *testing.T) {
	// Trust only the fixture certificate, and only in this child process.
	if os.Getenv("KOTLETTER_PARALLEL_SEND_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=45s")
		child.Env = append(os.Environ(), "KOTLETTER_PARALLEL_SEND_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	certs := httptest.NewTLSServer(nil)
	certs.Close()
	pool := x509.NewCertPool()
	pool.AddCert(certs.Certificate())
	x509.SetFallbackRoots(pool)
	listener := func() (net.Listener, int) {
		ln, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12})
		must(err)
		t.Cleanup(func() { ln.Close() })
		return ln, ln.Addr().(*net.TCPAddr).Port
	}
	const host, user, pw = "127.0.0.1", "username", "password"
	smtpListener, smtpPort := listener()
	smtp := localSMTP{messages: make(chan smtpEnvelope, 4)}
	smtp.reply.Store(250)
	go smtp.serve(smtpListener)

	imapListener, imapPort := listener()
	mem := memory.New()
	u, err := mem.Login(nil, user, pw)
	must(err)
	must(u.CreateMailbox("Sent"))
	inbox, err := u.GetMailbox("INBOX")
	must(err)
	sent, err := u.GetMailbox("Sent")
	must(err)
	gate := &archiveServer{blocked: make(chan struct{}), resume: make(chan struct{})}
	srv := server.New(sendDuringFetch{mem, gate})
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(imapListener)
	defer srv.Close()
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()

	dir := t.TempDir()
	worker, editor := account(t, dir), account(t, dir)
	configureSent(t, worker, "Sent")
	refresh := func() error { return worker.SyncAll(host, imapPort, user, pw) }
	must(refresh())
	// A new UID triggers the archiveInbox fixture's held BODY.PEEK, after
	// login and folder selection, during a normal incremental refresh.
	must(inbox.CreateMessage(nil, time.Now(), strings.NewReader("From: a@example.test\r\nSubject: New\r\n\r\nBody")))
	inbox.(*memory.Mailbox).Messages[1].Uid = 115
	gate.hold.Store(true)
	done := make(chan error, 1)
	go func() { done <- refresh() }()
	select {
	case <-gate.blocked:
	case err := <-done:
		t.Fatalf("refresh ended before FETCH: %v", err)
	case <-time.After(8 * time.Second):
		t.Fatal("no body fetch")
	}

	// Model an unrelated profile holding its draft reservation. Neither its
	// files nor its network operation may stall this editor during FETCH.
	other := account(t, t.TempDir()).draftLocks()
	other.lockBoth()
	defer other.unlockBoth()
	d := composeForTest(t, editor, "new")
	d.Subject, d.To, d.CC = "Письмо", "a@example.test; b@example.test", "c@example.test"
	d.Body, d.Parent, d.Refs = "Текст", "<p@example.test>", []string{"<prev@example.test>"}
	d.Files = []draftPart{uploadPart(t, editor, "документ.txt", []byte("file content"))}
	d = saveOutgoing(t, editor, d)
	send := func() error { return editor.SendDraft(d.Key, d.Revision, host, smtpPort, user, pw, host, imapPort) }
	result := make(chan error, 1)
	go func() { result <- send() }()
	select {
	case err := <-result:
		must(err)
	case <-time.After(5 * time.Second):
		t.Fatal("send blocked by INBOX refresh")
	}
	select {
	case letter := <-smtp.messages:
		checkOutgoingMIME(t, letter, d)
	default:
		t.Fatal("no SMTP submission during FETCH")
	}
	if _, err := editor.loadDraft(d.Key); !os.IsNotExist(err) {
		t.Fatal("acknowledged draft remained on disk during FETCH")
	}
	select {
	case err := <-done:
		t.Fatalf("send interrupted refresh: %v", err)
	default:
	}
	checkError(t, send(), "pending")
	release()
	must(<-done)
	must(refresh())
	must(refresh())
	checkError(t, send(), "stale")
	if len(smtp.messages) != 0 || len(sent.(*memory.Mailbox).Messages) != 1 {
		t.Fatal("unexpected SMTP replay or wrong number of IMAP Sent copies")
	}
	db, err := editor.readOnlyDB()
	must(err)
	defer db.Close()
	var copies, queued int
	must(db.QueryRow("SELECT count(*), (SELECT count(*) FROM sent_queue) FROM messages WHERE remote='Sent' AND seen").Scan(&copies, &queued))
	if copies != 1 || queued != 0 {
		t.Fatalf("local Sent copies=%d, queued=%d", copies, queued)
	}
}
