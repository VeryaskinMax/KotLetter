package mailcore

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

type testFiling struct {
	stored    []byte
	appends   int
	loseReply bool
}

func (c *testFiling) findSent(_ *store, box, mid string) (uint32, uint32, error) {
	if box != "Sent Items" {
		return 0, 0, notice("wrong mapping")
	}
	if bytes.Contains(c.stored, []byte(mid)) {
		return 8, 14, nil
	}
	return 8, 0, nil
}
func (c *testFiling) appendSent(_ string, b []byte) error {
	c.appends++
	c.stored = bytes.Clone(b)
	if c.loseReply {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func TestSentDestination(t *testing.T) {
	sent := func(remote, delim string) folder {
		return folder{Remote: remote, Local: systemFolders[1], Delimiter: delim, Selected: true, Selectable: true}
	}
	beget := sent("INBOX.Sent", ".")
	yandex := sent("Отправленные", "|")
	outbox := sent("Исходящие", "|")
	custom := sent("Работа/Мои ответы", "/")
	disabled := sent("Sent Items", "/")
	disabled.Selected = false
	container := sent("Sent", "/")
	container.Selectable = false
	for _, tc := range []struct {
		name string
		list []folder
		want string
	}{
		{"Beget", []folder{beget}, beget.Remote},
		{"Yandex", []folder{yandex, outbox}, yandex.Remote},
		{"nested outbox", []folder{sent("INBOX.OUTBOX", "."), beget}, beget.Remote},
		{"custom mapping", []folder{disabled, custom, container}, custom.Remote},
		{"disabled", []folder{disabled}, ""},
		{"outbox only", []folder{outbox}, ""},
		{"ambiguous", []folder{yandex, custom}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sentDestination(tc.list)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("destination %q, err %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestSentFiling(t *testing.T) {
	for _, mode := range []string{"normal", "auto-saved", "lost append reply"} {
		t.Run(mode, func(t *testing.T) {
			r, s, _ := setup(t)
			r.Draft = draft{From: "from@test.invalid", To: "to@test.invalid", Subject: "Round trip", Body: "Offline copy"}
			list := []folder{{Remote: "Sent Items", Local: systemFolders[1], Selectable: true, Selected: true}}
			if e := s.catalog(list, true); e != nil {
				t.Fatal(e)
			}
			c := &testFiling{}
			var submitted []byte
			if e := s.send(r, func(_ request, wire []byte, _ []string) error {
				submitted = bytes.Clone(wire)
				return nil
			}); e != nil {
				t.Fatal(e)
			}
			if mode == "auto-saved" {
				c.stored = submitted
			}
			if mode == "lost append reply" {
				c.loseReply = true
			}
			r.Folder = systemFolders[1]
			pg, e := s.page(r)
			if e != nil {
				t.Fatal(e)
			}
			items := pg.(map[string]any)["items"].([]letter)
			if len(items) != 1 || !items[0].Seen {
				t.Fatal("missing local sent copy")
			}
			msgs, e := s.read(items[0].ID)
			if e != nil || len(msgs) != 1 || msgs[0].Body != "Offline copy" {
				t.Fatal("offline read", e)
			}
			s.Close()
			s, e = openStore(r)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if e = s.fileSent(list, c); (e != nil) != (mode == "lost append reply") {
				t.Fatal("first filing", e)
			}
			if e = s.fileSent(list, c); e != nil {
				t.Fatal(e)
			}
			if e = s.fileSent(list, c); e != nil {
				t.Fatal(e)
			}
			want := 1
			if mode == "auto-saved" {
				want = 0
			}
			if c.appends != want || !bytes.Equal(submitted, c.stored) || count(t, s, "SELECT count(*) FROM messages WHERE remote='Sent Items' AND uid=14") != 1 || count(t, s, "SELECT count(*) FROM messages") != 1 {
				t.Fatal("wrong wire, count, or identity")
			}
		})
	}
}
func TestImageSources(t *testing.T) {
	src := `<img src="http://images.test.invalid/logo.png"><img src="tg.png"><img src="cid:%3Cabc%3E"><img src="file:///tmp/private"><img src="//images.test.invalid/vk.png">`
	rendered, remote := displayHTML(src, []file{{CID: "abc", Key: "key", Media: "image/png"}}, "https://images.test.invalid/assets/mail.html")
	for _, want := range []string{"https://images.test.invalid/logo.png", "https://images.test.invalid/assets/tg.png", "kotletter-image://local/key", "https://images.test.invalid/vk.png"} {
		if !strings.Contains(rendered, want) {
			t.Fatal(want)
		}
	}
	if !remote || strings.Contains(rendered, "file:") {
		t.Fatal("unexpected resource policy")
	}
}
