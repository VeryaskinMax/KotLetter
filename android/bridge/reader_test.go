package bridge

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

const readerID int64 = -9000000000000000001

func storedCard(t *testing.T, markup string, files ...storedPart) (*Mailbox, *sql.DB) {
	t.Helper()
	m, db := summaryFixture(t)
	if err := os.Mkdir(filepath.Join(m.root, testProfile), 0700); err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(map[string]any{"Body": "Текст", "HTML": markup, "Files": files})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE folders SET valid=15;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(?,'INBOX',15,23,'thread',1,'from','subject',0,?),
		      (-7,'INBOX',15,22,'thread',2,'from','older',0,?)`, readerID, string(content), string(content)); err != nil {
		t.Fatal(err)
	}
	return m, db
}

func getCard(t *testing.T, m *Mailbox) readerCard {
	t.Helper()
	raw, err := m.OpenMessage(readerID)
	if err != nil {
		t.Fatal(err)
	}
	var cards []readerCard
	if err := json.Unmarshal(raw, &cards); err != nil || len(cards) != 1 || cards[0].ID != readerID ||
		cards[0].Body != "Текст" || cards[0].Seen || bytes.Contains(raw, []byte(`"Key"`)) {
		t.Fatalf("wrong reader response: %s %v", raw, err)
	}
	return cards[0]
}

func TestReaderResponsiveViewport(t *testing.T) {
	m, _ := storedCard(t, `<meta name="viewport" content="user-scalable=no,width=760">
	<body style="padding:0"><table width="760"><tr><td nowrap>Start</td><td>End</td></tr></table></body>`)
	page := getCard(t, m).HTML
	for _, want := range []string{"width=device-width", "user-scalable=yes", "padding:16px 18px!important", "max-width:100%!important", "Start", "End"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(page, `name="viewport"`) != 1 || strings.Contains(page, "user-scalable=no") {
		t.Error("sender viewport must not disable zoom")
	}
}

func TestReaderBlocksActiveContentAndUnsolicitedRequests(t *testing.T) {
	m, _ := storedCard(t, `<html><head class="x"><base href="file:///private"><meta http-equiv="refresh" content="0;url=http://track.invalid/">
		<link rel="stylesheet" href="https://track.invalid/style"><script>alert(1)</script>
		<style>@import "https://track.invalid/a";</style><style>.danger{background:URL(https://track.invalid/b)}</style>
		<style>.ok {font-weight:bold;color:rgb(1,2,3)}</style></head><body>
		<iframe srcdoc="<script>alert(1)</script>"></iframe><svg><image href="file:///secret"></image></svg>
		<form action="https://track.invalid/"><input autofocus onfocus="alert(1)"></form>
		<table background="https://track.invalid/a"><tr><td class="ok" style="color:red;background:url(https://track.invalid/);font-size:18px">Тест</td></tr></table>
		<img src="file:///private" onload="alert(1)" srcset="https://track.invalid/src"><img src="https://track.invalid/pixel">
		<img src="data:image/svg+xml;base64,QWxh"><img src="data:image/png;base64,AAAA">
		<a href="https://example.test/info?a=1&amp;b=2" ping="https://track.invalid/ping">Можно</a>
		<a href="https://user:pass@track.invalid/">Проверка</a><a href="intent://secret">Проверка</a>
		<a href="javascript:alert(1)">Проверка</a><a href="content://secret">Проверка</a></body></html>`)
	card := getCard(t, m)
	if !card.ExternalImages || !strings.HasPrefix(card.HTML, "<html>"+readerHead) {
		t.Fatalf("missing policy or blocked image notice: %s", card.HTML)
	}
	for _, forbidden := range []string{"track.invalid", "file:", "content:", "intent:", "javascript:", "<script", "<iframe", "<form", "<input", "<svg", "svg+xml", "alert(", "@import", "srcset", " ping="} {
		if strings.Contains(card.HTML, forbidden) {
			t.Errorf("retained %q: %s", forbidden, card.HTML)
		}
	}
	for _, want := range []string{"<table>", "Тест", "color:red", "font-size:18px", "font-weight:bold", "data:image/png;base64,AAAA", `href="https://example.test/info?a=1&amp;b=2"`} {
		if !strings.Contains(card.HTML, want) {
			t.Errorf("missing %q: %s", want, card.HTML)
		}
	}
}

func TestReaderCIDAndFileStream(t *testing.T) {
	data := bytes.Repeat([]byte("data"), 145000)
	key := fmt.Sprintf("%x", sha256.Sum256(data))
	f := storedPart{Key: key, Name: "../../folder\\рисунок\u202E.png", Media: "image/png"}
	m, db := storedCard(t, `<img src="kotletter-image://local/`+key+`"><img src="kotletter-image://local/other">`, f,
		storedPart{Key: key, Name: "./текст.txt", Media: "text/plain;charset=UTF-8"})
	path := filepath.Join(m.root, testProfile, key)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	card := getCard(t, m)
	if len(card.Files) != 2 || card.Files[0].Name != "рисунок.png" || card.Files[1].Media != "text/plain" || card.Files[1].Inline {
		t.Fatalf("bad metadata %+v", card.Files)
	}
	part := card.Files[0]
	if !part.Inline || part.Size != int64(len(data)) || len(part.Token) != 64 || part.Token == key || part.Token == card.Files[1].Token ||
		!strings.Contains(card.HTML, inlineBase+part.Token) || !strings.Contains(card.HTML, `alt="рисунок.png"`) ||
		strings.Contains(card.HTML, key) || strings.Contains(card.HTML, "kotletter-image:") {
		t.Fatalf("bad inline image: %s", card.HTML)
	}
	// Another message in the same thread has the same attachment digest.
	if _, err := m.OpenAttachment(-7, part.Token); err == nil {
		t.Fatal("token accepted in other message")
	}
	if _, err := m.OpenAttachment(readerID, key); err == nil {
		t.Fatal("accepted storage key")
	}
	a, err := m.OpenAttachment(readerID, part.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.ReadChunk(0); err == nil {
		t.Fatal("empty read")
	}
	var dst bytes.Buffer
	for {
		buf, err := a.ReadChunk(1 << 40)
		if err != nil || len(buf) > 256<<10 {
			t.Fatalf("read size %d: %v", len(buf), err)
		}
		if len(buf) == 0 {
			break
		}
		dst.Write(buf)
	}
	if !bytes.Equal(dst.Bytes(), data) {
		t.Fatal("file data changed")
	}
	a.Close()
	if _, err := a.ReadChunk(100); err == nil {
		t.Fatal("read after close")
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenAttachment(readerID, part.Token); err == nil {
		t.Fatal("accepted corrupt data")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE folders SET valid=16"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenAttachment(readerID, part.Token); err == nil {
		t.Fatal("accepted stale UIDVALIDITY")
	}
}

func TestReaderUnavailableParts(t *testing.T) {
	for _, mode := range []string{"missing", "path", "huge", "symlink", "hardlink", "folder-link"} {
		t.Run(mode, func(t *testing.T) {
			data := []byte("sample")
			key := fmt.Sprintf("%x", sha256.Sum256(data))
			if mode == "path" {
				key = "../" + key
			}
			m, _ := storedCard(t, `<img src="kotletter-image://local/`+key+`">`, storedPart{Key: key, Name: "data", Media: "image/png"})
			dir := filepath.Join(m.root, testProfile)
			path := filepath.Join(dir, key)
			externalDir := t.TempDir()
			outside := filepath.Join(externalDir, key)
			if err := os.WriteFile(outside, data, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch mode {
			case "path":
				err = os.WriteFile(path, data, 0600)
			case "huge":
				if err = os.WriteFile(path, data, 0600); err == nil {
					err = os.Truncate(path, maxAttachmentSize+1)
				}
			case "symlink":
				err = os.Symlink(outside, path)
			case "hardlink":
				err = os.Link(outside, path)
			case "folder-link":
				if err = os.Remove(dir); err == nil {
					err = os.Symlink(externalDir, dir)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			c := getCard(t, m)
			if len(c.Files) != 1 || c.Files[0].Size != -1 || c.Files[0].Inline || strings.Contains(c.HTML, key) {
				t.Fatalf("access to unavailable file: %+v", c)
			}
			if _, err := m.OpenAttachment(readerID, c.Files[0].Token); err == nil {
				t.Fatal("opened unavailable attachment")
			}
		})
	}
}

func TestReaderFilenames(t *testing.T) {
	for input, want := range map[string]string{"\\..\\.": "Вложение", "../../☕.txt": "☕.txt", "report\n\r\t.pdf": "report.pdf"} {
		if got := displayFilename(input); got != want {
			t.Errorf("%q -> %q", input, got)
		}
	}
	long := displayFilename(strings.Repeat("✒️", 100) + ".txt")
	if !utf8.ValidString(long) || len(long) > 200 || !strings.HasSuffix(long, ".txt") {
		t.Fatalf("broken filename: %q", long)
	}
}
