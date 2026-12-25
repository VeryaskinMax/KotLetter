package mailcore

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	imapserver "github.com/emersion/go-imap/server"
	"io"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A loopback service speaks only the protocol verbs allowed by the connection check.
func authService(t *testing.T, kind, mode string) (request, *x509.CertPool, <-chan error) {
	t.Helper()
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	pool := x509.NewCertPool()
	pool.AddCert(sample.Certificate())
	sample.Close()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { listener.Close() })
	done := make(chan error, 1)
	go func() {
		raw, e := listener.Accept()
		if e != nil {
			done <- e
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(5 * time.Second))
		var conn net.Conn = raw
		secure := mode == "TLS"
		if secure {
			conn = tls.Server(raw, cfg)
		}
		reader := bufio.NewReader(conn)
		write := func(text string) { fmt.Fprint(conn, text+"\r\n") }
		if kind == "IMAP" {
			write("* OK test")
		} else {
			write("220 test ESMTP")
		}
		authenticated := false
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				done <- e
				return
			}
			words := strings.Fields(line)
			if len(words) < 1 {
				done <- fmt.Errorf("empty verb")
				return
			}
			tag := ""
			cmd := strings.ToUpper(words[0])
			if kind == "IMAP" {
				if len(words) < 2 {
					done <- fmt.Errorf("invalid IMAP verb")
					return
				}
				tag = words[0] + " "
				cmd = strings.ToUpper(words[1])
			}
			switch cmd {
			case "EHLO":
				if secure {
					write("250-test")
					write("250 AUTH PLAIN")
				} else {
					write("250-test")
					write("250 STARTTLS")
				}
			case "CAPABILITY":
				write("* CAPABILITY IMAP4rev1 STARTTLS")
				write(tag + "OK capability")
			case "STARTTLS":
				if secure {
					done <- fmt.Errorf("unexpected second upgrade")
					return
				}
				if kind == "IMAP" {
					write(tag + "OK upgrade")
				} else {
					write("220 upgrade")
				}
				conn = tls.Server(raw, cfg)
				reader = bufio.NewReader(conn)
				secure = true
			case "LOGIN", "AUTH":
				if !secure {
					done <- fmt.Errorf("cleartext authentication")
					return
				}
				authenticated = true
				if kind == "IMAP" {
					write(tag + "OK authenticated")
				} else {
					write("235 accepted")
				}
			case "QUIT", "LOGOUT":
				if !authenticated {
					done <- fmt.Errorf("probe skipped auth")
					return
				}
				if kind == "IMAP" {
					write("* BYE")
					write(tag + "OK")
				} else {
					write("221 bye")
				}
				done <- nil
				return
			default:
				done <- fmt.Errorf("unexpected command during probe")
				return
			}
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return request{Endpoint: endpoint{Host: "127.0.0.1", Port: addr.Port, Security: mode}, Secret: credential{Login: "fixture", Password: "fixture"}}, pool, done
}
func TestEncryptedAuthentication(t *testing.T) {
	for _, kind := range []string{"IMAP", "SMTP"} {
		for _, mode := range []string{"TLS", "STARTTLS"} {
			t.Run(kind+"_"+mode, func(t *testing.T) {
				r, pool, done := authService(t, kind, mode)
				if kind == "IMAP" {
					c, e := imapLoginWithRoots(r, pool)
					if e != nil {
						t.Fatal(e)
					}
					c.Logout()
				} else {
					c, e := smtpLoginWithRoots(r, pool)
					if e != nil {
						t.Fatal(e)
					}
					c.Quit()
				}
				if e := <-done; e != nil {
					t.Fatal(e)
				}
			})
		}
	}
}
func TestUntrustedCertificateRejected(t *testing.T) {
	r, _, _ := authService(t, "IMAP", "TLS")
	if c, e := imapLogin(r); e == nil {
		c.Logout()
		t.Fatal("untrusted certificate accepted")
	}
}

// Simulate a provider that allows UID SEARCH ALL but rejects HEADER criteria.
type limitedSearchBackend struct{ backend.Backend }
type limitedSearchUser struct{ backend.User }
type limitedSearchBox struct{ backend.Mailbox }

func (b limitedSearchBackend) Login(info *imap.ConnInfo, login, password string) (backend.User, error) {
	u, err := b.Backend.Login(info, login, password)
	if err != nil {
		return nil, err
	}
	return limitedSearchUser{u}, nil
}

func (u limitedSearchUser) GetMailbox(name string) (backend.Mailbox, error) {
	box, err := u.User.GetMailbox(name)
	if err == nil && name == "Отправленные" {
		return limitedSearchBox{box}, nil
	}
	return box, err
}

func (b limitedSearchBox) SearchMessages(uid bool, criteria *imap.SearchCriteria) ([]uint32, error) {
	if len(criteria.Header) != 0 {
		return nil, errors.New("unsupported search")
	}
	return b.Mailbox.SearchMessages(uid, criteria)
}

func TestIMAPDownloadOverTLS(t *testing.T) {
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	pool := x509.NewCertPool()
	pool.AddCert(sample.Certificate())
	sample.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	backend := memory.New()
	user, err := backend.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	box, err := user.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if err = box.CreateMessage(nil, time.Now(), strings.NewReader(raw(42))); err != nil {
		t.Fatal(err)
	}
	srv := imapserver.New(limitedSearchBackend{backend})
	defer srv.Close()
	go srv.Serve(listener)
	r, s, _ := setup(t)
	r.Endpoint = endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}
	r.Secret = credential{Login: "username", Password: "password"}
	bad := r
	bad.Secret.Password = "wrong"
	if c, e := imapLoginWithRoots(bad, pool); e == nil {
		c.Logout()
		t.Fatal("server rejected login but probe succeeded")
	}
	c, err := imapLoginWithRoots(r, pool)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	list, err := c.folders()
	if err != nil || len(list) != 1 || list[0].Remote != "INBOX" {
		t.Fatal("IMAP LIST", err)
	}
	if err = s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	page, err := s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	items := page.(map[string]any)["items"].([]letter)
	if len(items) != 2 {
		t.Fatalf("expected 2 downloaded messages, got %d", len(items))
	}
	target := items[0]
	if target.Subject != "Same subject" {
		target = items[1]
	}
	read, err := s.read(target.ID)
	if err != nil || len(read) != 1 || read[0].Body != "Body 42" {
		t.Fatal("offline body mismatch", err)
	}
	if target.Seen {
		t.Fatal("fetch marked unread message seen")
	}
	// Exercise the wire format BODY[]<offset> returned by an IMAP server,
	// including nonzero offsets used when assembling an on-demand download.
	var uid uint32
	if err = s.QueryRow("SELECT uid FROM messages WHERE id=?", target.ID).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Select("INBOX", true); err != nil {
		t.Fatal(err)
	}
	whole, _, err := c.fetch(uid)
	if err != nil || whole == nil {
		t.Fatal("missing full message", err)
	}
	src, err := io.ReadAll(whole)
	if err != nil || len(src) < 23 {
		t.Fatal(err, len(src))
	}
	piece, err := c.fetchWindow([]uint32{uid}, 7, 16)
	if err != nil || piece[uid].body == nil {
		t.Fatal("missing partial message", err)
	}
	data, err := io.ReadAll(piece[uid].body)
	if err != nil || string(data) != string(src[7:23]) {
		t.Fatal("partial fetch mismatch", err)
	}
	if err = s.markOpened(target.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.flushSeen(c); err != nil {
		t.Fatal(err)
	}
	snap, err := c.snapshot("INBOX")
	if err != nil || len(snap.unread) != 0 {
		t.Fatal("server did not confirm Seen", err)
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM seen_queue") != 0 {
		t.Fatal("acknowledged flag still queued")
	}
	r.Action = "setImportant"
	r.Flagged = true
	r.IDs = []int64{target.ID}
	if _, err = run(r, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	snap, err = c.snapshot("INBOX")
	if err != nil || len(snap.flagged) != 1 {
		t.Fatal("IMAP Flagged missing", err, snap.flagged)
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM importance WHERE dirty=1") != 0 {
		t.Fatal("server flag not acknowledged")
	}
	flagged, err := s.read(target.ID)
	if err != nil || !flagged[0].Flagged {
		t.Fatal("flag missing from reopened card", err)
	}
	for uid := range snap.flagged {
		if err = c.markImportant("INBOX", snap.valid, []uint32{uid}, false); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	cleared, err := s.read(target.ID)
	if err != nil || cleared[0].Flagged || !cleared[0].Seen {
		t.Fatal("external unflag changed read state or did not sync", err)
	}
	// File an SMTP-accepted copy through the actual IMAP implementation, then
	// verify that normal synchronization sees only one UID and one local row.
	if e := user.CreateMailbox("Sent Items"); e != nil {
		t.Fatal(e)
	}
	list, err = c.folders()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	r.Draft = draft{From: "a@test.invalid", To: "b@test.invalid", Subject: "Sent copy", Body: "Body"}
	if err = s.send(r, func(request, []byte, []string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.synchronize(r, c, func(progress) {}); err != nil {
			t.Fatal(err)
		}
	}
	snap, err = c.snapshot("Sent Items")
	if err != nil || len(snap.ids) != 1 || len(snap.unread) != 0 {
		t.Fatal("server sent copy", err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='Sent Items'") != 1 || count(t, s, "SELECT count(*) FROM sent_queue") != 0 {
		t.Fatal("local filing")
	}

	// Both server folders were mapped to one local folder in an existing profile.
	for _, name := range []string{"Исходящие", "Отправленные"} {
		if err = user.CreateMailbox(name); err != nil {
			t.Fatal(err)
		}
	}
	list, err = c.folders()
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		switch list[i].Remote {
		case "Исходящие", "Отправленные":
			list[i].Local = systemFolders[1]
		case "Sent Items":
			list[i].Selected = false
		}
	}
	if err = s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err = s.send(r, func(_ request, wire []byte, _ []string) error {
			// The provider saved the first copy itself. The second needs APPEND.
			if i == 0 {
				return c.appendSent("Отправленные", wire)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err = s.synchronize(r, c, func(progress) {}); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]int{"Исходящие": 0, "Отправленные": 2, "Sent Items": 1} {
		snap, err := c.snapshot(name)
		if err != nil || len(snap.ids) != want || len(snap.unread) != 0 {
			t.Fatalf("%s: expected %d copies, got %v, %v", name, want, snap.ids, err)
		}
	}
	if count(t, s, "SELECT count(*) FROM sent_queue") != 0 ||
		count(t, s, "SELECT count(*) FROM messages WHERE remote=?", localSent) != 0 ||
		count(t, s, "SELECT count(*) FROM messages WHERE remote='Отправленные'") != 2 {
		t.Fatal("the queued copies were not reconciled")
	}
}

func TestFetchDeadlineTracksTransfer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &fetchConn{Conn: a, idle: 200 * time.Millisecond}
	c.active.Store(true)
	c.SetReadDeadline(time.Now().Add(c.idle))
	go func() {
		for range 4 {
			time.Sleep(75 * time.Millisecond)
			if _, err := b.Write([]byte("x")); err != nil {
				return
			}
		}
	}()
	var data [4]byte
	if _, err := io.ReadFull(c, data[:]); err != nil {
		t.Fatal("active transfer timed out", err)
	}
	if _, err := c.Read(data[:]); err == nil {
		t.Fatal("stalled read was accepted")
	}
}

func TestResumeFetchChecksMailboxGeneration(t *testing.T) {
	makeClient := func(valid int) *mailbox {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			fmt.Fprint(b, "* PREAUTH [CAPABILITY IMAP4rev1] fixture\r\n")
			scanner := bufio.NewScanner(b)
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) < 2 {
					return
				}
				switch fields[1] {
				case "EXAMINE":
					if len(fields) != 3 || strings.Trim(fields[2], "\"") != "INBOX" {
						fmt.Fprintf(b, "%s NO wrong folder\r\n", fields[0])
						continue
					}
					fmt.Fprintf(b, "* 1 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n", valid)
				case "CAPABILITY":
					fmt.Fprint(b, "* CAPABILITY IMAP4rev1\r\n")
				default:
					fmt.Fprintf(b, "%s BAD unexpected\r\n", fields[0])
					continue
				}
				fmt.Fprintf(b, "%s OK done\r\n", fields[0])
			}
		}()
		c, err := client.New(a)
		if err != nil {
			t.Fatal(err)
		}
		c.Timeout = time.Second
		return &mailbox{Client: c}
	}
	c := makeClient(5)
	defer func() { c.Terminate() }()
	c.reconnect = func() (*mailbox, error) { return makeClient(5), nil }
	if err := c.resumeFetch("INBOX", 5); err != nil {
		t.Fatal(err)
	}
	c.reconnect = func() (*mailbox, error) { return makeClient(6), nil }
	if err := c.resumeFetch("INBOX", 5); err == nil {
		t.Fatal("accepted a stale UID after reconnect")
	} else if detail := detailFor(fetchFailure(err, "INBOX")); detail.Command != "EXAMINE" || detail.Stage != "fetch" {
		t.Fatal("lost EXAMINE failure after reconnect", detail)
	}
}

type rejectFirstLogin struct {
	backend.Backend
	calls atomic.Int32
}

func (b *rejectFirstLogin) Login(info *imap.ConnInfo, login, pass string) (backend.User, error) {
	if b.calls.Add(1) == 1 {
		return nil, backend.ErrInvalidCredentials
	}
	return b.Backend.Login(info, login, pass)
}

func TestSyncAutomaticallyRecoversAfterRejectedLogin(t *testing.T) {
	sample := httptest.NewTLSServer(nil)
	cfg := sample.TLS.Clone()
	roots := x509.NewCertPool()
	roots.AddCert(sample.Certificate())
	sample.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	b := &rejectFirstLogin{Backend: memory.New()}
	srv := imapserver.New(b)
	defer srv.Close()
	go srv.Serve(listener)
	r, s, _ := setup(t)
	r.Endpoint = endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}
	r.Secret = credential{Login: "username", Password: "password"}
	var status string
	var waits []time.Duration
	c, err := syncLogin(func() (*mailbox, error) { return imapLoginWithRoots(r, roots) }, func(p progress) { status = p.Status }, func(d time.Duration) { waits = append(waits, d) })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	if !strings.Contains(status, "отклонил") || !slices.Equal(waits, []time.Duration{5 * time.Second}) || b.calls.Load() != 2 {
		t.Fatal("login was not retried as expected")
	}
	if err = s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX'") == 0 {
		t.Fatal("automatic login did not continue the download")
	}
}
func TestSyncLoginRetryLimits(t *testing.T) {
	for _, tc := range []struct {
		err   error
		waits []time.Duration
	}{{loginError, []time.Duration{5 * time.Second}}, {interruptedLogin, []time.Duration{5 * time.Second, 20 * time.Second}}, {connectionError, nil}, {missingLogin, nil}} {
		var waits []time.Duration
		_, err := syncLogin(func() (*mailbox, error) { return nil, tc.err }, func(progress) {}, func(d time.Duration) { waits = append(waits, d) })
		if !errors.Is(err, tc.err) || !slices.Equal(waits, tc.waits) {
			t.Fatal(tc.err, waits)
		}
	}
}
