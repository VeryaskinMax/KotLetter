package mailcore

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func TestOversizeHeadersOnly(t *testing.T) {
	dir := t.TempDir()
	filesRoot := testRoot(t, dir)
	b := make([]byte, automaticBytes+1)
	copy(b, "From: A <a@example.test>\r\nSubject: large\r\nMessage-ID: <test@example.test>\r\nContent-Type: application/octet-stream\r\n\r\n")
	m, e := parse(bytes.NewBuffer(b), 12, filesRoot)
	files, _ := os.ReadDir(dir)
	if e != nil || !m.NeedsDownload || m.Subject != "large" || m.Address != "a@example.test" || m.MessageID != "<test@example.test>" || m.Date != 12 || len(files) != 0 || len(m.Files) != 0 {
		t.Fatal(e, m.Subject, m.Date, len(files))
	}
	for _, src := range []io.Reader{bytes.NewReader(b), io.LimitReader(bytes.NewReader(b), int64(len(b)))} {
		m, e := parse(src, 12, filesRoot)
		if e != nil || !m.NeedsDownload || m.Subject != "large" || len(m.Files) != 0 {
			t.Fatal(e, m.Subject)
		}
	}
	full, e := parse(bytes.NewBuffer(b[:automaticBytes]), 12, filesRoot)
	if e != nil || full.NeedsDownload || len(full.Files) != 1 {
		t.Fatal(e, full.Warning)
	}
}
func TestLargeDownloadLimits(t *testing.T) {
	dir := t.TempDir()
	filesRoot := testRoot(t, dir)
	for _, n := range []int{0, downloadBytes + 1} {
		_, err := downloadParts(n, filesRoot, func(int, int) (io.Reader, int64, error) { t.Fatal("unexpected request"); return nil, 0, nil })
		if err == nil {
			t.Fatal(n)
		}
	}
	for _, n := range []int{7, 9} {
		_, err := downloadParts(8, filesRoot, func(int, int) (io.Reader, int64, error) { return bytes.NewReader(make([]byte, n)), 1, nil })
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
	}
	raw := []byte("Subject: complete\r\nContent-Type: application/octet-stream\r\n\r\n" + strings.Repeat("a", importBatchBytes))
	got := 0
	m, e := downloadParts(len(raw), filesRoot, func(offset, size int) (io.Reader, int64, error) {
		if offset != got || size > importBatchBytes {
			t.Fatal(offset, size)
		}
		got += size
		return bytes.NewReader(raw[offset:got]), 42, nil
	})
	files, _ := os.ReadDir(dir)
	if e != nil || m.NeedsDownload || m.Date != 42 || m.Subject != "complete" || len(m.Files) != 1 || len(files) != 1 || got != len(raw) {
		t.Fatal(e, len(files), got)
	}
}
func TestPartAndTextBudgets(t *testing.T) {
	dir := t.TempDir()
	filesRoot := testRoot(t, dir)
	for _, size := range []int{textBytes, textBytes + 1} {
		raw := "Content-Type: text/plain\r\n\r\n" + strings.Repeat("a", size)
		m, err := parse(strings.NewReader(raw), 1, filesRoot)
		if err != nil || (m.Warning == string(contentLimit)) != (size > textBytes) {
			t.Fatal(err, size, m.Warning)
		}
		if size > textBytes {
			contents, err := os.ReadFile(dir + "/" + m.Files[0].Key)
			if err != nil || string(contents) != raw {
				t.Fatal("missing original")
			}
		}
	}
	var b strings.Builder
	fmt.Fprint(&b, "Content-Type: multipart/mixed; boundary=x\r\n\r\n")
	for range maxParts + 1 {
		fmt.Fprint(&b, "--x\r\nContent-Type: text/plain\r\n\r\na\r\n")
	}
	fmt.Fprint(&b, "--x--\r\n")
	m, err := parse(strings.NewReader(b.String()), 1, filesRoot)
	if err != nil || m.Warning != string(contentLimit) {
		t.Fatal(err, m.Warning)
	}
}

func TestLargeMessageSurvivesOfflineRestart(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["INBOX"].data[3] = raw(3) + strings.Repeat("x", automaticBytes)
	syncOK(t, r, s, c)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	syncOK(t, r, s, c)
	if len(c.fetches) != 6 {
		t.Fatal("header-only row must not be downloaded on every sync")
	}
	var id int64
	if err = s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=3").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, forward := range []bool{false, true} {
		items, err := s.selectedLetters([]int64{id}, forward)
		if err != nil || len(items) != 1 || !items[0].NeedsDownload || items[0].Subject != "Same subject" ||
			items[0].Body != "" || items[0].Warning == "" || len(items[0].Files) != 0 {
			t.Fatal("lost partial message status", forward, err)
		}
	}
	if _, err = s.Exec("UPDATE messages SET local_override=? WHERE id=?", systemFolders[2], id); err != nil {
		t.Fatal(err)
	}
	draft, err := s.editDraft(id)
	if err != nil || !draft.NeedsDownload {
		t.Fatal("editor must ask before loading a large server draft", err)
	}
}
