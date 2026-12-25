package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type demoItem struct {
	ID, Date                       int64
	Sender, Subject, Address, Body string
	Seen, Flagged                  bool
}

func demoView(t *testing.T, box *Mailbox, query string, unreadOnly, importantOnly bool, total, unread int) []demoItem {
	t.Helper()
	raw, err := box.Inbox(query, unreadOnly, importantOnly)
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Page struct {
			Items []demoItem
			Total int
		}
		Counts struct{ Unread map[string]int }
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view.Page.Total != total || len(view.Page.Items) != total || view.Counts.Unread["Входящие"] != unread {
		t.Fatalf("query %q: total %d, rows %d, unread %v", query, view.Page.Total, len(view.Page.Items), view.Counts.Unread)
	}
	return view.Page.Items
}

func TestDemoInbox(t *testing.T) {
	box, err := OpenDemo(filepath.Join(t.TempDir(), "profile #1?"))
	if err != nil {
		t.Fatal(err)
	}
	items := demoView(t, box, "", false, false, 12, 4)
	for i, item := range items {
		if item.ID >= -(1<<53) || item.Sender == "" || !strings.HasSuffix(item.Address, "@example.test") ||
			item.Subject == "" || item.Body == "" || item.Date <= 0 || (i > 0 && item.Date >= items[i-1].Date) {
			t.Fatalf("invalid message or ordering at row %d", i)
		}
	}
	if items[0].Sender != "Анна Соколова" || items[0].Seen || items[0].Flagged || !items[1].Flagged {
		t.Fatal("wrong initial state")
	}
	demoView(t, box, "", true, false, 4, 4)
	demoView(t, box, "", false, true, 2, 4)
	demoView(t, box, "", true, true, 1, 4)
	for query, expected := range map[string]int{" МАКЕТЫ ": 0, "Воронов": 1, "кофейня": 3} {
		found := demoView(t, box, query, false, false, 1, 4)
		if found[0].ID != items[expected].ID {
			t.Fatalf("unexpected match for %q", query)
		}
	}
	demoView(t, box, "несуществующее письмо", false, false, 0, 4)
}

func TestDemoPreservesEditsOnRestart(t *testing.T) {
	dir := t.TempDir()
	box, err := OpenDemo(dir)
	if err != nil {
		t.Fatal(err)
	}
	items := demoView(t, box, "", false, false, 12, 4)
	raw, err := box.OpenMessage(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var opened []demoItem
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0].ID != items[0].ID || !opened[0].Seen ||
		opened[0].Body != demoLetters[0].body || opened[0].Body == items[0].Body {
		t.Fatal("opening the first letter should return the full text and mark it read")
	}
	if err := box.SetImportant(items[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := box.SetImportant(items[1].ID, false); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDemo(dir)
	if err != nil {
		t.Fatal(err)
	}
	again := demoView(t, reopened, "", false, false, 12, 3)
	if !again[0].Seen || !again[0].Flagged || again[1].Flagged || again[0].Date != items[0].Date {
		t.Fatal("reopening the demo reset the message state")
	}
	if err := reopened.SetSeen(items[0].ID, false); err != nil {
		t.Fatal(err)
	}
	demoView(t, reopened, "", true, false, 4, 4)
}

func TestDemoRejectsOtherRoots(t *testing.T) {
	dir := t.TempDir()
	for _, root := range []string{demoProfile, dir, filepath.Join(dir, "other")} {
		if err := seedDemo(root); err == nil {
			t.Fatalf("accepted non-demo root %q", root)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected files in other profile: %v, %v", entries, err)
	}
}
