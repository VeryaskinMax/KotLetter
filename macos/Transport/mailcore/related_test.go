package mailcore

import (
	"fmt"
	"strings"
	"testing"
)

func TestRelatedBatches(t *testing.T) {
	r, s, _ := setup(t)
	box := folder{"INBOX", systemFolders[0], "/", true, true}
	const sender = "news@example.test"
	insert := func(uid uint32, date int64, address, local string, refs ...string) {
		t.Helper()
		m := letter{MessageID: fmt.Sprintf("<%d@test>", uid), Date: date, Address: address,
			Subject: fmt.Sprint(uid), Sender: "News", Seen: uid != 2, Refs: refs,
			Body: strings.Repeat("Я", 200), HTML: "<p>full message</p>"}
		if err := s.insert(box, 1, uid, m, "", local); err != nil {
			t.Fatal(err)
		}
	}
	insert(1, 100, sender, "")
	if err := s.QueryRow("SELECT id FROM messages WHERE uid=1").Scan(&r.ID); err != nil {
		t.Fatal(err)
	}
	insert(2, 1, sender, "")
	insert(3, 99, sender, "", "<2@test>")
	insert(4, 101, sender, "", "<1@test>")
	insert(5, 102, sender, systemFolders[1])
	insert(6, 103, sender, systemFolders[2])
	insert(7, 104, "othernews@example.test", "")
	insert(8, 98, "second@example.test", "")
	for uid := uint32(9); uid <= 49; uid++ {
		insert(uid, 42, sender, "")
	}
	fetch := func() relatedPage {
		t.Helper()
		page, err := s.related(r)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := fetch(); page.Total != 0 || len(page.Items) != 0 {
		t.Fatal("empty participants")
	}
	r.Addresses = []string{"NEWS@example.test", "second@example.test"}
	r.Size = 0
	page := fetch()
	if page.Total != 43 || len(page.Items) != 20 {
		t.Fatalf("first batch: %d / %d", len(page.Items), page.Total)
	}
	if page.Items[0].Subject != "3" || page.Items[0].Seen || page.Items[1].Subject != "8" {
		t.Fatal("expected latest head with unread state and second participant")
	}
	// A new arrival at the top must not shift the boundary in the middle of a tied timestamp.
	insert(50, 120, sender, "")
	seen := map[string]bool{}
	r.Size = 7
	for {
		for _, row := range page.Items {
			if seen[row.Subject] || row.HTML != "" || row.Body != strings.Repeat("Я", 160) {
				t.Fatalf("duplicate or unbounded preview for %s", row.Subject)
			}
			seen[row.Subject] = true
		}
		if len(page.Items) == 0 {
			break
		}
		last := page.Items[len(page.Items)-1]
		r.Before = &relatedCursor{Date: last.Date, ID: last.ID}
		page = fetch()
		left := 43 - len(seen)
		if page.Total != left || len(page.Items) != min(r.Size, left) {
			t.Fatalf("after %d: %d / %d", len(seen), len(page.Items), page.Total)
		}
	}
	for i := 9; i <= 49; i++ {
		if !seen[fmt.Sprint(i)] {
			t.Fatalf("missing message %d", i)
		}
	}
	r.Before = nil
	r.Size = 1
	if page = fetch(); page.Total != 44 || len(page.Items) != 1 || page.Items[0].Subject != "50" {
		t.Fatal("reopening should include new mail")
	}
	r.Addresses = []string{"missing@example.test"}
	if page = fetch(); page.Total != 0 || len(page.Items) != 0 {
		t.Fatal("no other mail")
	}
}
