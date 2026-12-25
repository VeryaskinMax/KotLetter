package mailcore

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

type countedServer struct {
	*fixture
	counts int
}

func TestServerFolderCounts(t *testing.T) {
	c, probe := probeMailbox(t, 12, 0)
	list := []folder{
		{Remote: "Container"},
		{Remote: "Gone", Local: "Shared", Selectable: true, Selected: true},
		{Remote: "INBOX", Local: "Shared", Selectable: true},
	}
	var updates []progress
	reportFolderCounts(t.Context(), list, c.messageCount, func(p progress) { updates = append(updates, p) })
	if len(updates) != 2 || updates[0].Folder != "Gone" || updates[0].Counted ||
		updates[1].Folder != "INBOX" || !updates[1].Counted || updates[1].Total != 12 {
		t.Fatalf("expected failed STATUS followed by an unchecked folder: %+v", updates)
	}
	if probe.body.Load()+probe.sizes.Load()+probe.all.Load()+probe.flags.Load() != 0 {
		t.Fatal("counting should not search or fetch mail")
	}
}

func TestFolderSettingsUseServerInventory(t *testing.T) {
	_, s, _ := setup(t)
	if _, err := s.Exec("INSERT INTO inventory VALUES('INBOX', 54, 3), ('Junk', 0, 0), ('Gone', 8, 0)"); err != nil {
		t.Fatal(err)
	}
	settings, err := s.folderSettings()
	if err != nil {
		t.Fatal(err)
	}
	counts := settings["counts"].(map[string]int)
	zero, found := counts["Junk"]
	if len(counts) != 2 || counts["INBOX"] != 57 || !found || zero != 0 {
		t.Fatalf("missing snapshot, zero, or incoming count confused: %v", counts)
	}
}

func (c *countedServer) messageCount(box string) (int, error) {
	c.counts++
	return c.fixture.messageCount(box)
}

func TestRoutineSyncUsesSnapshotsForCounts(t *testing.T) {
	r, s, f := setup(t)
	c := &countedServer{fixture: f}
	var last progress
	sync := func() {
		t.Helper()
		if err := s.synchronize(r, c, func(p progress) { last = p }); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	if c.counts != len(f.boxes) || !last.Counted || last.Total != 6 {
		t.Fatal("initial import must report totals", c.counts, last)
	}
	c.counts = 0
	f.boxes["INBOX"].data[8] = raw(8)
	f.boxes["INBOX"].data[9] = raw(9)
	delete(f.boxes["Filed"].data, 1)
	sync()
	if c.counts != 0 || !last.Counted || last.Total != 7 || last.Loaded != 7 || last.Processed != 2 {
		t.Fatal("routine sync", c.counts, last)
	}
	sync()
	if c.counts != 0 || last.Total != 7 || last.Loaded != 7 || last.Processed != 0 {
		t.Fatal("idle sync", c.counts, last)
	}
}

func TestLargeSelectionAndSearch(t *testing.T) {
	r, s, _ := setup(t)
	_, err := s.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1200)
 INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
 SELECT -9007199254740992-i,'INBOX',1,i,CAST(i AS TEXT),i,'sender','subject',0,
 json_object('Sender','sender','Address','a@example.test','Body','Пример '||i,'CC','Почта') FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	r.Query = "ПОЧТА"
	r.Action = "folderIDs"
	result, err := run(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.IDs = result.([]int64)
	if len(r.IDs) != 1200 {
		t.Fatal(len(r.IDs))
	}
	r.IDs = append(r.IDs, r.IDs[0], 42)
	r.Action = "setImportant"
	r.Flagged = true
	if _, err = run(r, nil); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM importance WHERE marked=1 AND dirty=1") != 1200 {
		t.Fatal("importance lost")
	}
	r.Seen = true
	r.Action = "batchSeen"
	if err = s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM seen_queue") != 1200 {
		t.Fatal("lost flag changes")
	}
	r.ImportantOnly = true
	r.Size = 100
	r.Page = 12
	for _, group := range []bool{false, true} {
		r.Group = group
		v, err := s.page(r)
		if err != nil {
			t.Fatal(err)
		}
		page := v.(map[string]any)
		rows := page["items"].([]letter)
		if page["total"] != 1200 || len(rows) != 100 || rows[99].ID != -9007199254740993 || !rows[99].Seen || !rows[99].Flagged {
			t.Fatal("last page", page["total"], len(rows))
		}
	}
	r.Action = "batchMove"
	r.LocalOnly = []string{"Local"}
	r.Target = "Local"
	if err = s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE local_override='Local'") != 1200 {
		t.Fatal("local move lost IDs")
	}
}

func TestRuleGroupsKeepPrecedenceAndLocalRouting(t *testing.T) {
	r, s, _ := setup(t)
	f := folder{"INBOX", systemFolders[0], "/", true, true}
	for i, m := range []letter{
		{Subject: "СЧЁТ", Address: "a@example.test"},
		{Subject: "счёт", Address: "blocked@example.test"},
		{Subject: "Счёт", Address: "b@example.test"},
		{Subject: "Other", Address: "b@example.test"},
		{Address: "c@other.test"},
	} {
		if err := s.insert(f, 1, uint32(i+1), m, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	r.LocalOnly = []string{"Local"}
	r.Blocked = []string{"blocked@example.test"}
	r.Rules = []rule{
		{Field: "subject", Op: "equals", Value: "счёт", Target: "Local", Enabled: true},
		{Field: "domain", Op: "equals", Value: "@example.test", Target: "Filed", Enabled: true},
	}
	if err := s.applyRules(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE uid IN (1,3) AND local_override='Local' AND pending=''") != 2 ||
		count(t, s, "SELECT count(*) FROM messages WHERE uid=2 AND pending='Спам'") != 1 ||
		count(t, s, "SELECT count(*) FROM messages WHERE uid=4 AND pending='Filed'") != 1 ||
		count(t, s, "SELECT count(*) FROM messages WHERE uid=5 AND pending='' AND local_override IS NULL") != 1 {
		t.Fatal("incorrect routing")
	}
}

func TestForwardSelectionSnapshot(t *testing.T) {
	_, s, _ := setup(t)
	if _, err := s.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES (1,'INBOX',1,1,'t',1,'a','s',0,'{"Date":1,"Body":"Текст"}'),
		(-9007199254740993,'INBOX',1,2,'t',2,'a','s',0,'{"Date":2,"HTML":"<p>Text</p>","Files":[{"Key":"k"}]}')`); err != nil {
		t.Fatal(err)
	}
	const latest = -9007199254740993
	got, err := s.selectedLetters([]int64{1, latest, 1}, false)
	if err != nil || len(got) != 3 || got[0].ID != latest || got[0].HTML != "<p>Text</p>" ||
		len(got[0].Files) != 1 || got[0].Files[0].Key != "k" || got[1].Body != "Текст" || got[2].ID != 1 {
		t.Fatal(got, err)
	}
	got, err = s.selectedLetters([]int64{1, latest, 1}, true)
	if err != nil || len(got) != 3 || got[0].ID != latest || got[0].HTML != "" ||
		len(got[0].Files) != 1 || got[0].Files[0].Key != "k" || got[1].Body != "Текст" || got[2].ID != 1 {
		t.Fatal(got, err)
	}
	if got, err = s.selectedLetters([]int64{1, 15}, true); err != sql.ErrNoRows || got != nil {
		t.Fatal("partial forward", got, err)
	}
	if got, err = s.selectedLetters(nil, true); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestMalformedReaderKeepsOriginalBytes(t *testing.T) {
	dir := t.TempDir()
	filesRoot := testRoot(t, dir)
	wire := []byte("not a header\r\n\r\noriginal")
	reader := bytes.NewReader(append([]byte("prefix"), wire...))
	reader.Seek(6, 0)
	m, err := parse(reader, 0, filesRoot)
	if err != nil || len(m.Files) != 1 {
		t.Fatal(err, m.Warning)
	}
	got, err := os.ReadFile(filepath.Join(dir, m.Files[0].Key))
	if err != nil || !bytes.Equal(got, wire) {
		t.Fatal("wrong fallback source", err)
	}
}

func TestCleanupSignal(t *testing.T) {
	r, s, _ := setup(t)
	r.Action = "folderState"
	check := func(expected bool) {
		t.Helper()
		result, err := run(r, nil)
		if err != nil || result.(map[string]any)["cleanup"] != expected {
			t.Fatal(result, err)
		}
	}
	check(false)
	if _, err := s.Exec("INSERT INTO discarded_files VALUES('pending')"); err != nil {
		t.Fatal(err)
	}
	check(true)
}
