package mailcore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryPastMalformedMessage(t *testing.T) {
	r, s, c := setup(t)
	bad := raw(3)
	bad = strings.Split(bad, "\r\n\r\n")[0] + "\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\nwrong$encoding"
	c.boxes["INBOX"].data[3] = bad
	syncOK(t, r, s, c)
	syncOK(t, r, s, c)
	var id int64
	if e := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=3").Scan(&id); e != nil {
		t.Fatal(e)
	}
	msgs, e := s.read(id)
	if e != nil || len(msgs) != 1 {
		t.Fatal(e)
	}
	m := msgs[0]
	if m.Warning == "" || len(m.Files) != 1 {
		t.Fatal("missing recovery attachment")
	}
	original, e := os.ReadFile(filepath.Join(s.dir, m.Files[0].Key))
	if e != nil || string(original) != bad {
		t.Fatal("incorrect original MIME")
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX'") != 5 || len(c.fetches) != 6 {
		t.Fatal("gap or duplicate after malformed message")
	}
}
func TestHTMLAndInlineImagesSurviveRestart(t *testing.T) {
	r, s, c := setup(t)
	markup := `<table><tr><td>Receipt</td></tr></table><img src="cid:image%40local"><img src="https://example.test/receipt.png"><script>ignore()</script>`
	c.boxes["INBOX"].data[5] = fmt.Sprintf("From: a@example.test\r\nSubject: Receipt\r\nContent-Type: multipart/related; boundary=edge\r\n\r\n--edge\r\nContent-Type: text/html; charset=utf-8\r\n\r\n%s\r\n--edge\r\nContent-Type: image/png\r\nContent-ID: <image@local>\r\nContent-Disposition: inline; filename=receipt.png\r\n\r\nimage bytes\r\n--edge--", markup)
	syncOK(t, r, s, c)
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var id int64
	s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=5").Scan(&id)
	msgs, e := s.read(id)
	if e != nil || len(msgs) != 1 {
		t.Fatal(e)
	}
	m := msgs[0]
	if !strings.Contains(m.HTML, "<table>") || len(m.Files) != 1 || !strings.Contains(m.HTML, "kotletter-image://local/"+m.Files[0].Key) || strings.Contains(m.HTML, "<script") || !m.ExternalImages {
		t.Fatal("HTML or image mapping failed")
	}
	if b, e := os.ReadFile(filepath.Join(s.dir, m.Files[0].Key)); e != nil || string(b) != "image bytes" {
		t.Fatal("missing offline image")
	}
}
func TestUpgradePreservesTagsAndPendingRead(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	var id int64
	s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=5").Scan(&id)
	if _, e := s.Exec("UPDATE messages SET content=json_remove(content,'$.Version') WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Exec("INSERT INTO tags VALUES(?,?)", id, "tag"); e != nil {
		t.Fatal(e)
	}
	if e := s.markOpened(id); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	syncOK(t, r, s, c)
	msgs, e := s.read(id)
	if e != nil || len(msgs) != 1 || !msgs[0].Seen || msgs[0].Version != 2 || len(msgs[0].Tags) != 1 {
		t.Fatal("lost read flag, ID, or tags on upgrade", e)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE seen=1") != 1 || count(t, s, "SELECT count(*) FROM seen_queue") != 1 || len(c.fetches) != 7 {
		t.Fatal("stale snapshot undid read flag, or other messages changed")
	}
}

func TestProgressIncludesServerTotalAndSurvivesRestart(t *testing.T) {
	r, s, c := setup(t)
	// Exclude the sixth message in Filed and use non-contiguous UIDs.
	if _, e := s.Exec("UPDATE folders SET selected=0 WHERE remote='Filed'"); e != nil {
		t.Fatal(e)
	}
	c.boxes["INBOX"].data[1000] = c.boxes["INBOX"].data[5]
	delete(c.boxes["INBOX"].data, 5)
	c.fail = 3
	var events []progress
	report := func(p progress) { events = append(events, p) }
	if e := s.synchronize(r, c, report); e == nil {
		t.Fatal("expected interruption")
	}
	last := events[len(events)-1]
	if !last.Counted || last.Loaded != 2 || last.Total != 5 {
		t.Fatal("wrong interrupted progress", last)
	}
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.Exec("UPDATE messages SET content=json_remove(content,'$.Version') WHERE uid=1000"); e != nil {
		t.Fatal(e)
	}
	events = nil
	c.fail = 0
	if e = s.synchronize(r, c, report); e != nil {
		t.Fatal(e)
	}
	if events[0].Loaded != 2 || events[0].Counted {
		t.Fatal("resume reset before count", events[0])
	}
	prev := 2
	for _, p := range events[1:] {
		if !p.Counted || p.Total != 5 || p.Loaded < prev || p.Loaded > 5 {
			t.Fatal("count inflated by refresh or missing UIDs", p)
		}
		prev = p.Loaded
	}
	if prev != 5 {
		t.Fatal("final progress incomplete")
	}
	events = nil
	if e = s.synchronize(r, c, report); e != nil {
		t.Fatal(e)
	}
	last = events[len(events)-1]
	if last.Processed != 0 || last.Loaded != 5 || last.Total != 5 {
		t.Fatal("idle sync reset count", last)
	}
}

func TestOutgoingImagesAreRelatedMIMEParts(t *testing.T) {
	d := draft{From: "from@test.invalid", To: "to@test.invalid", Subject: "Pictures", HTML: `<h2>Title</h2><span style="font-size: 24px; color: red; background-color: yellow"><s>Edited</s></span><a href="https://example.test/">Link</a><img alt="one.png" width="140" style="width: 140px; max-width: 100%; height: auto;" src="data:image/png;base64,cGl4ZWw="><img src="data:image/gif;base64,Z2lm">`}
	wire, _, err := outgoing(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "data:image") || !strings.Contains(string(wire), "multipart/related") {
		t.Fatal("incorrect MIME")
	}
	dir := t.TempDir()
	filesRoot := testRoot(t, dir)
	m, err := parse(strings.NewReader(string(wire)), 1, filesRoot)
	if err != nil || len(m.Files) != 2 || !strings.Contains(m.HTML, "kotletter-image://local/") {
		t.Fatal("image round trip failed", err)
	}
	for _, fragment := range []string{"<h2>Title</h2>", "<s>Edited</s>", "font-size: 24px", "color: red", "background-color: yellow", `href="https://example.test/"`,
		`width="140"`, "width: 140px", "max-width: 100%", "height: auto"} {
		if !strings.Contains(m.HTML, fragment) {
			t.Fatalf("missing rich content %q", fragment)
		}
	}
	for _, file := range m.Files {
		if file.CID == "" || !strings.Contains(m.HTML, file.Key) {
			t.Fatal("unreferenced image")
		}
	}
}
