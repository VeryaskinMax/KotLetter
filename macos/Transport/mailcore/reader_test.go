package mailcore

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func readerFixture(s *store, n int) error {
	inbox := folder{"INBOX", systemFolders[0], "/", true, true}
	sent := folder{"Sent", systemFolders[1], "/", true, true}
	if err := s.catalog([]folder{inbox, sent}, true); err != nil {
		return err
	}
	body := strings.Repeat("Пример ответа. ", 240)
	html := "<table><tr><td>" + strings.Repeat("x", 96<<10) + "</td></tr></table>"
	for i := 1; i <= n; i++ {
		f := inbox
		m := letter{Version: 2, Address: "a@example.test", Sender: "Анна", Subject: "Переписка", Date: int64(i), To: "max@example.test",
			Body: fmt.Sprintf("Ответ %d. ", i) + body, HTML: html, MessageID: fmt.Sprintf("<%d@test>", i),
			Files: []file{{Key: "k", Name: "Файл.pdf", Media: "application/pdf"}}}
		if i > 1 {
			m.Refs = []string{"<1@test>"}
			m.ParentID = fmt.Sprintf("<%d@test>", i-1)
		}
		if i%2 == 0 {
			f = sent
			m.Address = "max@example.test"
			m.To = "Анна <a@example.test>"
			m.Sender = "Вы"
		}
		if i == 2 {
			m.CC = "Никита <cc@example.test>"
		}
		if err := s.insert(f, 1, uint32(i), m, "", ""); err != nil {
			return err
		}
	}
	return nil
}

// Include JSON encoding: the reader receives a single envelope from the worker.
func BenchmarkReader(b *testing.B) {
	for _, n := range []int{1, 120} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			r := request{Root: b.TempDir(), Attachments: b.TempDir(), Profile: "reader"}
			s, err := openStore(r)
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			if err = readerFixture(s, n); err != nil {
				b.Fatal(err)
			}
			var id int64
			if err = s.QueryRow("SELECT id FROM messages WHERE stamp=?", n).Scan(&id); err != nil {
				b.Fatal(err)
			}
			var size int
			for b.Loop() {
				letters, err := s.readThread(id, true)
				if err != nil || len(letters) != n {
					b.Fatal(err, len(letters))
				}
				data, err := json.Marshal(map[string]any{"result": letters})
				if err != nil {
					b.Fatal(err)
				}
				size = len(data)
			}
			b.ReportMetric(float64(size), "wire-B/op")
		})
	}
}

func TestReaderDeferredCards(t *testing.T) {
	r, s, _ := setup(t)
	if err := readerFixture(s, 6); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec(`INSERT INTO tags SELECT id,'Работа' FROM messages WHERE stamp=2;
 INSERT INTO importance SELECT id,1,0 FROM messages WHERE stamp=2;
 UPDATE messages SET content=json_remove(content,'$.ParentID') WHERE stamp=2`); err != nil {
		t.Fatal(err)
	}
	r.Action = "open"
	r.CompactThread = true
	if err := s.QueryRow("SELECT id FROM messages WHERE stamp=3").Scan(&r.ID); err != nil {
		t.Fatal(err)
	}
	result, err := run(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	cards := result.([]letter)
	if len(cards) != 6 {
		t.Fatal(len(cards))
	}
	for i, card := range cards {
		expanded := i == 2 || i == 5
		if expanded == card.BodyDeferred || (card.HTML != "") != expanded || (len(card.Files) > 0) != expanded || (len(card.Body) > 2048) != expanded ||
			card.Date != int64(i+1) || card.Seen != (i == 2) {
			t.Fatalf("card %d: incorrect content or state", i)
		}
	}
	summary := cards[1]
	if !summary.FromSent || !summary.Flagged || summary.ParentID != cards[0].MessageID || len(summary.Tags) != 1 || summary.Tags[0] != "Работа" ||
		len(summary.Copies) != 1 || summary.Copies[0] != "cc@example.test" || len(summary.Recipients) != 1 || summary.Recipients[0] != "a@example.test" {
		t.Fatal("collapsed message lost replies, recipients or labels")
	}
	r.Action = "readMessage"
	r.ID = summary.ID
	value, err := run(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded := value.([]letter)
	if len(loaded) != 1 || loaded[0].ID != r.ID || loaded[0].BodyDeferred || loaded[0].Seen || len(loaded[0].HTML) < 96000 ||
		len(loaded[0].Files) != 1 || loaded[0].Files[0].Name != "Файл.pdf" || !strings.HasPrefix(loaded[0].Body, summary.Body) ||
		len(loaded[0].Tags) != 1 || !loaded[0].Flagged || !loaded[0].FromSent || count(t, s, "SELECT count(*) FROM seen_queue") != 1 {
		t.Fatal("expansion changed read status or omitted data")
	}
	if _, err = s.Exec("DELETE FROM messages WHERE id=?", r.ID); err != nil {
		t.Fatal(err)
	}
	if missing, err := s.readMessage(r.ID); err != nil || len(missing) != 0 {
		t.Fatal("missing message replaced", err)
	}
}

func TestReaderCopySelection(t *testing.T) {
	r, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=3").Scan(&r.ID); err != nil {
		t.Fatal(err)
	}
	single, err := s.readThread(r.ID, true)
	if err != nil || len(single) != 1 || single[0].ID != r.ID || single[0].BodyDeferred || single[0].FromSent {
		t.Fatal("self delivery", err)
	}
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=1").Scan(&r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
 SELECT 1,'Sent',1,5,thread,stamp+100000,sender,subject,seen,content FROM messages WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	cards, err := s.readThread(r.ID, true)
	if err != nil || len(cards) != 3 || cards[0].ID != r.ID || cards[0].BodyDeferred || !cards[1].BodyDeferred || cards[2].BodyDeferred || cards[2].MessageID != "<last@example.test>" {
		t.Fatal("incorrect last or selected copy", err)
	}
}

func BenchmarkForwardEnvelope(b *testing.B) {
	r := request{Root: b.TempDir(), Attachments: b.TempDir(), Profile: "forward"}
	s, err := openStore(r)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err = readerFixture(s, 120); err != nil {
		b.Fatal(err)
	}
	rows, err := s.Query("SELECT id FROM messages ORDER BY stamp")
	if err != nil {
		b.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			b.Fatal(err)
		}
		r.IDs = append(r.IDs, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		b.Fatal(err)
	}
	r.Action = "forwardLetters"
	var size int
	for b.Loop() {
		letters, err := run(r, nil)
		if err != nil || len(letters.([]letter)) != 120 {
			b.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"result": letters})
		if err != nil {
			b.Fatal(err)
		}
		size = len(data)
	}
	b.ReportMetric(float64(size), "wire-B/op")
}
