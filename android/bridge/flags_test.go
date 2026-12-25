package bridge

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func requireFlags(t *testing.T, m *Mailbox, id int64, seen, important bool, pending int64) {
	t.Helper()
	raw, err := m.MessageFlags(id)
	var result messageFlags
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Seen != seen || result.Flagged != important {
		t.Fatalf("got %s, want seen=%v important=%v, err=%v", raw, seen, important, err)
	}
	counters, err := m.readSummary(false)
	if err != nil || counters.PendingFlags != pending {
		t.Fatalf("pending=%d, want %d, err=%v", counters.PendingFlags, pending, err)
	}
}

func TestLocalFlagQueue(t *testing.T) {
	m, db := summaryFixture(t)
	_, err := db.Exec(`UPDATE folders SET valid=4;
  INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
  ('Work','Входящие/Работа','/',1,1,4), ('Other','Другое','/',1,0,4);
  INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
  (-1,'INBOX',4,1,'t',1,'a','s',0,'{}'),
  (-2,'Work',4,1,'t',1,'a','s',0,'{}'),
  (-3,'INBOX',3,1,'t',1,'a','s',0,'{}'),
  (-4,'Other',4,1,'t',1,'a','s',0,'{}')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []int64{-3, -4, -5} {
		checkError(t, m.SetSeen(stale, true), "stale")
		checkError(t, m.SetImportant(stale, true), "stale")
		_, err := m.MessageFlags(stale)
		checkError(t, err, "stale")
	}
	if err := m.SetImportant(-2, false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSeen(-2, false); err != nil {
		t.Fatal(err)
	}
	requireFlags(t, m, -2, false, false, 0)
	for range 2 {
		if err := m.SetSeen(-2, true); err != nil {
			t.Fatal(err)
		}
		if err := m.SetImportant(-2, true); err != nil {
			t.Fatal(err)
		}
	}
	requireFlags(t, m, -2, true, true, 1)
	requireFlags(t, m, -1, false, false, 1)
	inbox := folder{"INBOX", "Входящие", "/", true, true}
	selection, _ := json.Marshal([]folder{inbox, {"Work", "Входящие/Работа", "/", true, false}})
	checkError(t, m.ConfigureFolders(selection), "flags_pending")
	if err := m.SetSeen(-1, true); err != nil {
		t.Fatal(err)
	}
	m = account(t, filepath.Dir(filepath.Dir(m.root)))
	requireFlags(t, m, -2, true, true, 2)
	requireFlags(t, m, -1, true, false, 2)
	if err := m.SetImportant(-2, false); err != nil {
		t.Fatal(err)
	}
	requireFlags(t, m, -2, true, false, 2)
}
