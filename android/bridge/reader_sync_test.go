//go:build integration

package bridge

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

const pngFixture = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

type readerServer struct{ *archiveServer }

func (s readerServer) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	u, err := memory.New().Login(info, user, password)
	if err != nil {
		return nil, err
	}
	inbox, err := u.GetMailbox("INBOX")
	if err != nil {
		return nil, err
	}
	inbox.(*memory.Mailbox).Messages = nil
	raw := `From: sender@example.test
To: reader@example.test
Subject: Old letter
Message-Id: <old@example.test>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=outer

--outer
Content-Type: multipart/related; boundary=parts

--parts
Content-Type: multipart/alternative; boundary=alt

--alt
Content-Type: text/plain; charset=UTF-8
Content-Transfer-Encoding: 8bit

Старое письмо
--alt
Content-Type: text/html; charset=UTF-8
Content-Transfer-Encoding: 8bit

<p>Квитанция</p><img alt="Логотип" src="cid:logo@example.test"><img src="https://track.invalid/pixel"><script>alert(1)</script>
--alt--
--parts
Content-Type: image/png
Content-ID: <logo@example.test>
Content-Disposition: inline; filename="logo.png"
Content-Transfer-Encoding: base64

` + pngFixture + `
--parts--
--outer
Content-Type: application/pdf
Content-Disposition: attachment; filename*=UTF-8''%D0%A7%D0%B5%D0%BA.pdf
Content-Transfer-Encoding: base64

JVBERi0xLjQKJSVFT0Y=
--outer--
`
	stamp := time.Date(2004, time.April, 2, 9, 7, 0, 0, time.UTC)
	err = inbox.CreateMessage(nil, stamp, strings.NewReader(strings.ReplaceAll(raw, "\n", "\r\n")))
	return archiveUser{u, s.archiveServer}, err
}

func TestReaderIMAPRoundTrip(t *testing.T) {
	if os.Getenv("KOTLETTER_READER_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReaderIMAPRoundTrip$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_READER_CHILD=1", "GODEBUG=x509usefallbackroots=1")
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
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	fixture := readerServer{&archiveServer{}}
	srv := server.New(fixture)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go srv.Serve(listener)
	defer srv.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	files := t.TempDir()
	m := account(t, files)
	syncAll := func() {
		if err := m.SyncAll("127.0.0.1", port, "username", "password"); err != nil {
			t.Fatal(err)
		}
	}
	syncAll()
	id := demoView(t, m, "", false, false, 1, 1)[0].ID
	check := func() {
		t.Helper()
		// Reopen the local profile before every read, just like an app update.
		m = account(t, files)
		raw, err := m.OpenMessage(id)
		var cards []readerCard
		if err != nil || json.Unmarshal(raw, &cards) != nil || len(cards) != 1 {
			t.Fatalf("open: %v / %s", err, raw)
		}
		msg := cards[0]
		if msg.ID != id || msg.Seen || msg.Body != "Старое письмо" || len(msg.Files) != 2 ||
			!strings.Contains(msg.HTML, "Квитанция") || !strings.Contains(msg.HTML, `alt="Логотип"`) ||
			!strings.Contains(msg.HTML, inlineBase+msg.Files[0].Token) || !msg.ExternalImages ||
			strings.Contains(msg.HTML, "track.invalid") || strings.Contains(msg.HTML, "alert(") ||
			bytes.Contains(raw, []byte("logo@example.test")) || bytes.Contains(raw, []byte("kotletter-image:")) {
			t.Fatalf("wrong rendered letter: %+v", msg)
		}
		png, err := base64.StdEncoding.DecodeString(pngFixture)
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range [][]byte{png, []byte("%PDF-1.4\n%%EOF")} {
			part := msg.Files[i]
			if part.Inline != (i == 0) || part.Name != []string{"logo.png", "Чек.pdf"}[i] || part.Size != int64(len(want)) {
				t.Fatalf("metadata: %+v", part)
			}
			stream, err := m.OpenAttachment(id, part.Token)
			if err != nil {
				t.Fatal(err)
			}
			got, err := stream.ReadChunk(1024)
			stream.Close()
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("file: %v", err)
			}
		}
	}
	check()
	// A pre-Version cache entry lacks HTML and attachments. The existing
	// shared IMAP reconciliation should upgrade it under its original ID.
	db, err := sql.Open("sqlite3", filepath.Join(m.root, "mail", testProfile+".sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`UPDATE messages SET content=json_remove(content,'$.Version','$.HTML','$.Files') WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	syncAll()
	check()
	if fixture.forbidden.Load() {
		t.Fatal("unexpected server write or non-PEEK read")
	}
}
