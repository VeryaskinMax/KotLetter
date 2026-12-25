package bridge

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func summaryFixture(t *testing.T) (*Mailbox, *sql.DB) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "test ? #")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := account(t, dir)
	u := url.URL{Scheme: "file", Path: filepath.Join(m.root, "mail", testProfile+".sqlite")}
	db, err := sql.Open("sqlite3", u.String()+"?mode=rw&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return m, db
}

func checkSummary(t *testing.T, m *Mailbox, want inboxSummary) {
	t.Helper()
	raw, err := m.Summary()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 11 {
		t.Fatal("unexpected summary fields")
	}
	for _, key := range []string{"loaded", "server", "skipped", "headersOnly", "pendingFlags", "pendingMoves", "validity", "idDigest", "flagDigest", "contentDigest", "folders"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing %q", key)
		}
	}
	var got inboxSummary
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Folders) != 1 || got.Folders[0].Remote != "INBOX" || got.Folders[0].ContentDigest != want.ContentDigest {
		t.Fatal("missing inbox details", err)
	}
	got.Folders = nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v: %v", got, want, err)
	}
}

func TestSummaryUnknownAndEmptyServer(t *testing.T) {
	m, db := summaryFixture(t)
	empty := inboxSummary{Server: -1, IDDigest: "e3b0c44298fc1c14", FlagDigest: "e3b0c44298fc1c14", ContentDigest: "e3b0c44298fc1c14"}
	checkSummary(t, m, empty)
	if _, err := db.Exec(`UPDATE folders SET valid=42;
		INSERT INTO inventory VALUES('INBOX',0,0)`); err != nil {
		t.Fatal(err)
	}
	empty.Validity, empty.Server = 42, 0
	checkSummary(t, m, empty)
}

func TestSummaryCurrentInboxSnapshot(t *testing.T) {
	m, db := summaryFixture(t)
	_, err := db.Exec(`UPDATE folders SET valid=4294967294;
		INSERT INTO inventory VALUES('INBOX',7,4);
		INSERT INTO skipped_fetch VALUES('INBOX',4294967294,3,1),('INBOX',777,6,1),('Sent',4294967294,1,1);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content,local_override) VALUES
		(-9000000000000000001,'INBOX',4294967294,5,'t',99,'a','s',0,'{}',NULL),
		(-9000000000000000002,'INBOX',4294967294,4294967295,'t',1,'a','s',0,'{"NeedsDownload":true}','Archive'),
		(-9000000000000000003,'INBOX',4294967294,117,'t',70,'a','s',1,'{"NeedsDownload":false}',NULL),
		(-4,'INBOX',777,8,'t',80,'a','s',0,'{"NeedsDownload":true}',NULL),
		(-5,'Sent',4294967294,6,'t',90,'a','s',1,'{"NeedsDownload":true}','Входящие');
		INSERT INTO importance VALUES(-9000000000000000002,1,0),(-9000000000000000003,0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	// Independent reference vectors for "4294967295\n117\n5\n" and
	// "4294967295,0,1\n117,1,0\n5,0,0\n" encoded as UTF-8.
	want := inboxSummary{Loaded: 3, Server: 11, Skipped: 1, HeadersOnly: 1, PendingFlags: 1, Validity: 4294967294,
		IDDigest: "1c7a5f5eaf68522d", FlagDigest: "0b4e446d6496346a", ContentDigest: "b29094e0c07bb2c1"}
	checkSummary(t, m, want)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE importance SET marked=1"); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, m, want)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	want.FlagDigest = "d02e812785720e3a"
	checkSummary(t, m, want)
}

func TestSummaryIncludesHistoryBeyondFirstPage(t *testing.T) {
	m, db := summaryFixture(t)
	_, err := db.Exec(`UPDATE folders SET valid=1;
		INSERT INTO inventory VALUES('INBOX',202,0);
		WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<202)
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		SELECT -n,'INBOX',1,n,'t',-n,'a','s',n%2,
		    CASE WHEN n<=2 THEN '{"NeedsDownload":true}' ELSE '{}' END FROM ids`)
	if err != nil {
		t.Fatal(err)
	}
	checkSummary(t, m, inboxSummary{Loaded: 202, Server: 202, Validity: 1, HeadersOnly: 2,
		IDDigest: "1d0865b2030de05a", FlagDigest: "cb1c9aa8ec6bb176", ContentDigest: "e9c9d5810284288e"})
	raw, err := m.Counters()
	if err != nil {
		t.Fatal(err)
	}
	var quick inboxSummary
	if json.Unmarshal(raw, &quick) != nil || len(quick.Folders) != 1 || quick.Folders[0].HeadersOnly != -1 || quick.Folders[0].IDDigest != "" {
		t.Fatal("unexpected folder diagnostics")
	}
	quick.Folders = nil
	if !reflect.DeepEqual(quick, inboxSummary{Loaded: 202, Server: 202, Validity: 1, HeadersOnly: -1}) {
		t.Fatalf("wrong lightweight snapshot: %+v", quick)
	}
}

func TestContentDigestUsesUTF8Lengths(t *testing.T) {
	m, db := summaryFixture(t)
	if _, err := db.Exec(`UPDATE folders SET valid=1;
		INSERT INTO inventory VALUES('INBOX',1,0);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES (-1,'INBOX',1,9,'t',1,'a','Привет:123',1,'{"Body":"Яблоко 🎀"}')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ update, want string }{
		{"", "0aca2b91bad452e5"},
		{`UPDATE messages SET content='{"Body":"Яблоко 🎈"}'`, "533c63c2399f3a42"},
		{`UPDATE messages SET subject='Привет:124'`, "a9c16f6c461d7b3a"},
	} {
		if tc.update != "" {
			if _, err := db.Exec(tc.update); err != nil {
				t.Fatal(err)
			}
		}
		got, err := m.readSummary(true)
		if err != nil || got.ContentDigest != tc.want {
			t.Fatalf("content digest %q, want %q: %v", got.ContentDigest, tc.want, err)
		}
	}
}

func TestSelectionAfterFolderDiscovery(t *testing.T) {
	m, db := summaryFixture(t)
	if _, err := db.Exec(`INSERT INTO folders(remote,local,delimiter,selectable,selected)
		VALUES ('Sent','Отправленные','/',1,0), ('Other','Входящие','/',1,0)`); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(filepath.Dir(m.root))
	m = account(t, dir)
	if _, err := db.Exec("UPDATE folders SET selected=1 WHERE remote='Sent'"); err != nil {
		t.Fatal(err)
	}
	m = account(t, dir)
	summary, err := m.readSummary(false)
	if err != nil || len(summary.Folders) != 2 || summary.Folders[1].Remote != "Sent" || summary.Server != -1 {
		t.Fatalf("selection not preserved: %+v %v", summary, err)
	}
}

func TestLargeIDsOnlyCurrentInbox(t *testing.T) {
	m, db := summaryFixture(t)
	if _, err := db.Exec(`UPDATE folders SET valid=4;
		INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES ('Other','Входящие','/',1,0,4);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(-1,'INBOX',4,1,'t',1,'a','s',0,'{"NeedsDownload":true}'),
		(-2,'INBOX',4,2,'t',2,'a','s',0,'{}'),
		(-3,'INBOX',3,3,'t',3,'a','s',0,'{"NeedsDownload":true}'),
		(-4,'Other',4,4,'t',4,'a','s',0,'{"NeedsDownload":true}')`); err != nil {
		t.Fatal(err)
	}
	ids, err := m.largeIDs(t.Context())
	if err != nil || len(ids) != 1 || ids[0] != -1 {
		t.Fatalf("wrong large body selection: %d rows, %v", len(ids), err)
	}
	if _, err := db.Exec("UPDATE folders SET valid=5 WHERE remote='INBOX'"); err != nil {
		t.Fatal(err)
	}
	ids, err = m.largeIDs(t.Context())
	if err != nil || len(ids) != 0 {
		t.Fatal("stale generation selected", err)
	}
}

func TestSummaryRejectsDemoAndMissingStore(t *testing.T) {
	dir := t.TempDir()
	m, err := OpenDemo(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Summary()
	checkError(t, err, "invalid")
	root := filepath.Join(dir, "accounts", testProfile)
	if err := os.MkdirAll(filepath.Join(root, "mail"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = (&Mailbox{root: root}).Summary()
	checkError(t, err, "storage")
	if _, err = os.Stat(filepath.Join(root, "mail", testProfile+".sqlite")); !os.IsNotExist(err) {
		t.Fatal("missing database was created by a read")
	}
}
