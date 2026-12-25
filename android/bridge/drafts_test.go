package bridge

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func draftSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func draftFixture(t *testing.T) (*Mailbox, *sql.DB) {
	t.Helper()
	m, db := summaryFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES ('Drafts','Черновики','/',1,1,71)`)
	return m, db
}

func listDrafts(t *testing.T, m *Mailbox, query string, want int) []draftPreview {
	t.Helper()
	b, err := m.DraftList(query)
	var list []draftPreview
	if err != nil || json.Unmarshal(b, &list) != nil || list == nil || len(list) != want {
		t.Fatalf("draft list: %s %v, want %d", b, err, want)
	}
	return list
}

func openDraftForTest(t *testing.T, m *Mailbox, key string) mobileDraft {
	t.Helper()
	b, err := m.OpenDraft(key)
	var d mobileDraft
	if err != nil || json.Unmarshal(b, &d) != nil || d.Key != key {
		t.Fatal("open", key, err)
	}
	return d
}

func TestDraftLocalRevisionAndRestart(t *testing.T) {
	root := t.TempDir()
	m := account(t, root)
	other := account(t, root)
	if m.HasDraftWork() {
		t.Fatal("empty account")
	}
	d := mobileDraft{Key: newDraftKey(), From: composeFrom, To: "work in progress", Body: strings.Repeat("Я", 300) + "Искомое", HTML: "<b>Text</b>"}
	d = saveOutgoing(t, m, d)
	if !other.HasDraftWork() {
		t.Fatal("offline draft wasn't queued")
	}
	checkError(t, other.SyncDrafts("127.0.0.1", 993, "user", "secret", composeFrom), "draft_mapping")
	row := listDrafts(t, other, "искомое", 1)[0]
	if row.Key != d.Key || row.Revision != d.Revision || row.Synced || !row.Local || row.Pending || len([]rune(row.Body)) != 200 {
		t.Fatal(row)
	}
	if loaded := openDraftForTest(t, other, d.Key); loaded.HTML != d.HTML || loaded.To != d.To || loaded.Body != d.Body || loaded.Revision != d.Revision {
		t.Fatal("lost draft")
	} else if saveOutgoing(t, other, loaded).Revision != d.Revision {
		t.Fatal("unchanged draft produced a new revision")
	}
	path, _ := m.draftPathForKey(d.Key)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("wrong draft mode", err)
	}
	var group sync.WaitGroup
	results := make(chan error, 2)
	for i, box := range []*Mailbox{m, other} {
		group.Go(func() {
			update := d
			update.Subject = []string{"First", "Second"}[i]
			raw, _ := json.Marshal(update)
			_, err := box.SaveDraft(raw)
			results <- err
		})
	}
	group.Wait()
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if first != errDraftChanged || second != nil {
		t.Fatalf("lost edit %v %v", first, second)
	}
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "draft_changed")
	latest := openDraftForTest(t, m, d.Key)
	if err := other.DeleteDraft(latest.Key, latest.Revision); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(latest)
	_, err := m.SaveDraft(raw)
	checkError(t, err, "draft_changed")
	listDrafts(t, m, "", 0)
	if m.HasDraftWork() {
		t.Fatal("deleted local draft was queued")
	}
}

func TestDraftServerIdentityAndRetirement(t *testing.T) {
	m, db := draftFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=71 WHERE remote='INBOX';
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(3,'INBOX',71,4,'t',100,'a','Same',0,'{}'),
		(4,'Drafts',70,4,'t',100,'a','Same',0,'{}'),
		(-900000000000000001,'Drafts',71,4,'t',100,'a','Same',0,
		'{"Subject":"Same","Address":"a@example.test","To":"bob@example.test","CC":"copy@example.test","HTML":"<b>body</b>","ParentID":"<id@sample>","Refs":["<old@sample>"]}'),
		(5,'Drafts',71,5,'t',101,'a','Same',1,'{"NeedsDownload":true}')`)
	const key = "server--900000000000000001"
	listDrafts(t, m, "same", 2)
	listDrafts(t, m, "copy", 1)
	_, err := m.OpenDraft("server-5")
	checkError(t, err, "draft_large")
	for _, bad := range []string{"server-4", "server-3", "server-99"} {
		_, err := m.OpenDraft(bad)
		checkError(t, err, "draft_changed")
		checkError(t, m.DeleteDraft(bad, ""), "draft_changed")
	}
	d := openDraftForTest(t, m, key)
	if d.CC != "copy@example.test" || d.HTML != "<b>body</b>" || d.Parent != "<id@sample>" || len(d.Refs) != 1 || d.Revision != "" || d.From != "a@example.test" {
		t.Fatal("lost server fields", d)
	}
	d.From, d.Body = composeFrom, "change"
	d = saveOutgoing(t, m, d)
	listDrafts(t, m, "", 2)
	listDrafts(t, m, "change", 1)
	checkError(t, m.DeleteDraft(key, ""), "draft_changed")
	if err := m.DeleteDraft(key, d.Revision); err != nil {
		t.Fatal(err)
	}
	if !m.HasDraftWork() {
		t.Fatal("missing retirement")
	}
	listDrafts(t, m, "", 1)
	var uid, count int
	if err := db.QueryRow("SELECT uid FROM draft_links WHERE key=? AND remote='Drafts' AND valid=71 AND retire=1", key).Scan(&uid); err != nil || uid != 4 {
		t.Fatal("retiring wrong message", err)
	}
	if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil || count != 4 {
		t.Fatal("removed unconfirmed rows", err)
	}
}

func TestDraftMirrorsAndReconciliation(t *testing.T) {
	m, db := draftFixture(t)
	d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Subject: "Same"})
	draftSQL(t, db, `INSERT INTO draft_links(key,remote,valid,uid,digest) VALUES(?,'Drafts',71,18,?)`, d.Key, d.Revision)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(11,'Drafts',71,18,'t',100,'a','Same',1,'{}'), (12,'Drafts',71,19,'t',101,'a','Same',1,'{"MessageID":"<append@sample>"}');
		INSERT INTO inventory VALUES('Drafts',2,0)`)
	if m.HasDraftWork() {
		t.Fatal("unchanged mirror requeued")
	}
	listDrafts(t, m, "", 2)
	_, err := m.OpenDraft("server-11")
	checkError(t, err, "draft_changed")
	draftSQL(t, db, "UPDATE draft_links SET pending_mid='<append@sample>'")
	if !m.HasDraftWork() {
		t.Fatal("pending append was forgotten")
	}
	if listDrafts(t, m, "", 1)[0].Synced {
		t.Fatal("pending copy shown as confirmed")
	}
	draftSQL(t, db, "UPDATE draft_links SET pending_mid=''; DELETE FROM messages WHERE uid=18")
	if err := m.ReconcileDrafts(""); err != nil {
		t.Fatal(err)
	}
	openDraftForTest(t, m, d.Key)
	draftSQL(t, db, "UPDATE inventory SET history=1")
	checkError(t, m.ReconcileDrafts(d.Key), "draft_changed")
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "draft_changed")
	checkError(t, m.checkDraft(d.Key), "draft_changed")
	openDraftForTest(t, m, d.Key)
	if err := m.ReconcileDrafts(""); err != nil {
		t.Fatal(err)
	}
	listDrafts(t, m, "", 1)
	dir, _ := m.draftDir()
	if backups, err := os.ReadDir(filepath.Join(dir, "draft-backups")); err != nil || len(backups) != 1 {
		t.Fatal("missing archived version", err)
	}
	if err := m.ReconcileDrafts(""); err != nil {
		t.Fatal("not idempotent", err)
	}
}

func TestDraftUnchangedServerCopy(t *testing.T) {
	m, db := draftFixture(t)
	part := uploadPart(t, m, "source.pdf", []byte("original"))
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-99,'Drafts',71,33,'t',100,'a','Original',1,
		json_object('Subject','Original','Address',?,'To','user@example.test','CC','copy@example.test',
		'Files',json_array(json_object('Name',?,'Key',?,'Media','application/pdf')))),
		(100,'Drafts',71,34,'t',101,'a','No sender',1,'{"Subject":"No sender"}')`, composeFrom, part.Name, part.Token)
	d := openDraftForTest(t, m, "server--99")
	if len(d.Files) != 1 || d.Files[0] != part {
		t.Fatal("lost original attachment")
	}
	d = saveOutgoing(t, m, d)
	if m.HasDraftWork() {
		t.Fatal("force-save must preserve an unchanged server UID")
	}
	var uid int
	var digest string
	if err := db.QueryRow("SELECT uid,digest FROM draft_links WHERE key=? AND remote='Drafts' AND valid=71 AND retire=0", d.Key).Scan(&uid, &digest); err != nil || uid != 33 || digest != d.Revision {
		t.Fatal("incorrect server baseline", err)
	}
	m = &Mailbox{root: m.root}
	d.Subject = "Changed"
	d = saveOutgoing(t, m, d)
	if !m.HasDraftWork() {
		t.Fatal("real edit was ignored")
	}
	d.Subject = "Original"
	d = saveOutgoing(t, m, d)
	if m.HasDraftWork() || d.Revision != digest {
		t.Fatal("undo created an unnecessary APPEND")
	}
	d = openDraftForTest(t, m, "server-100")
	d.From = composeFrom
	saveOutgoing(t, m, d)
	if !m.HasDraftWork() {
		t.Fatal("sender correction was ignored")
	}
}

func TestDraftPreserveConcurrentEdit(t *testing.T) {
	m, db := draftFixture(t)
	d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Body: "new text"})
	draftSQL(t, db, `INSERT INTO inventory VALUES('Drafts',0,0);
		INSERT INTO draft_links(key,remote,valid,uid,digest) VALUES(?,'Drafts',71,18,'old')`, d.Key)
	checkError(t, m.ReconcileDrafts(""), "draft_changed")
	if openDraftForTest(t, m, d.Key).Body != "new text" {
		t.Fatal("overwrote local edit")
	}
	draftSQL(t, db, "UPDATE folders SET valid=101 WHERE remote='Drafts'")
	checkError(t, m.ReconcileDrafts(""), "draft_changed")
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "draft_changed")
	draftSQL(t, db, "UPDATE folders SET selected=0 WHERE remote='Drafts'")
	d = openDraftForTest(t, m, d.Key)
	d.Body = "continue editing"
	d = saveOutgoing(t, m, d)
	if openDraftForTest(t, m, d.Key).Body != d.Body {
		t.Fatal("lost text after folder mapping changed")
	}
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "draft_mapping")
	checkError(t, m.SyncDrafts("127.0.0.1", 993, "user", "secret", composeFrom), "draft_mapping")
}

func TestDraftPendingAndConfirmedSMTPRecovery(t *testing.T) {
	m, db := draftFixture(t)
	d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom})
	draftSQL(t, db, `CREATE TABLE sent_queue(seq INTEGER PRIMARY KEY, stage INTEGER);
		CREATE TABLE sent_drafts(seq INTEGER PRIMARY KEY,draft TEXT,digest TEXT);
		INSERT INTO sent_queue VALUES(1,0);
		INSERT INTO sent_drafts VALUES(1,?,?)`, d.Key, d.Revision)
	if m.HasDraftWork() || !listDrafts(t, m, "", 1)[0].Pending {
		t.Fatal("unresolved send not protected")
	}
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "pending")
	raw, _ := json.Marshal(d)
	_, err := m.SaveDraft(raw)
	checkError(t, err, "pending")
	draftSQL(t, db, "UPDATE sent_queue SET stage=2")
	checkError(t, m.checkDraft(d.Key), "pending")
	if m.HasDraftWork() {
		t.Fatal("confirmed message would be uploaded again")
	}
	draftSQL(t, db, "DELETE FROM sent_queue")
	listDrafts(t, m, "", 0)
}

func TestDraftRejectPathsAndUnsafeHeaders(t *testing.T) {
	m, db := draftFixture(t)
	for _, key := range []string{"../test", "server-0", "server-001", "server-+1", "../../", ""} {
		_, err := m.OpenDraft(key)
		checkError(t, err, "invalid")
	}
	d := mobileDraft{Key: newDraftKey(), From: composeFrom, Subject: "safe\r\nBCC: a@example.test"}
	save := func() error { raw, _ := json.Marshal(d); _, err := m.SaveDraft(raw); return err }
	checkError(t, save(), "invalid")
	d.Subject = ""
	d.Files = []draftPart{{Token: "../token", Name: "file"}}
	checkError(t, save(), "attachment")
	p := uploadPart(t, m, "name.txt", []byte("content"))
	d.Files = []draftPart{p, p}
	checkError(t, save(), "duplicate")
	d.Files = []draftPart{p}
	d.Files[0].Size++
	checkError(t, save(), "attachment")
	d.Files[0] = p
	d = saveOutgoing(t, m, d)
	w, err := m.wireDraft(d)
	if err != nil {
		t.Fatal(err)
	}
	w.Paths = []string{"/tmp/untrusted"}
	path, _ := m.draftPathForKey(d.Key)
	if err := writeDraft(path, diskDraft{w, d.Key, d.Files}); err != nil {
		t.Fatal(err)
	}
	checkError(t, m.SyncDrafts("127.0.0.1", 993, "user", "secret", composeFrom), "storage")
	draftSQL(t, db, "UPDATE folders SET selected=0 WHERE remote='Drafts'")
	d.Key, d.Revision = newDraftKey(), ""
	symlink, _ := m.draftPathForKey(d.Key)
	if err := os.Symlink(path, symlink); err != nil {
		t.Fatal(err)
	}
	checkError(t, save(), "storage")
}

func TestDraftLocksByRoot(t *testing.T) {
	dir := t.TempDir()
	a := account(t, dir)
	same, err := ExistingAccount(dir, testProfile)
	if err != nil {
		t.Fatal(err)
	}
	b := account(t, t.TempDir()) // same profile identifier, different root
	locks := a.draftLocks()
	if same.draftLocks() != locks || b.draftLocks() == locks {
		t.Fatal("draft locks must follow the account root, not the handle or identifier")
	}
	locks.lockBoth()
	defer locks.unlockBoth()
	if same.draftLocks().operation.TryLock() || same.draftLocks().files.TryLock() {
		t.Fatal("another handle bypassed the sender's reservation")
	}
	if !b.draftLocks().operation.TryLock() || !b.draftLocks().files.TryLock() {
		t.Fatal("another profile waited for an unrelated operation")
	}
	b.draftLocks().unlockBoth()
}

func TestMoveAutosaveOppositeDirections(t *testing.T) {
	a, _ := draftFixture(t)
	b, _ := draftFixture(t)
	first, second := orderedDraftLocks(a, b)
	x, y := orderedDraftLocks(b, a)
	if x != first || y != second || first == second {
		t.Fatal("opposite moves must take both profile locks in identical order")
	}
	start, done := make(chan struct{}), make(chan error, 2)
	prepare := func(src, dst *Mailbox, body string) string {
		d := saveOutgoing(t, src, mobileDraft{Key: newDraftKey(), From: composeFrom, Body: body})
		next := mobileDraft{Key: newDraftKey(), From: composeFrom, Body: body}
		data, _ := json.Marshal(next)
		go func() {
			<-start
			_, err := src.MoveAutosave(dst, d.Key, d.Revision, data)
			done <- err
		}()
		return next.Key
	}
	toB, toA := prepare(a, b, "from A"), prepare(b, a, "from B")
	close(start)
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("opposite moves blocked each other")
		}
	}
	listDrafts(t, a, "", 1)
	listDrafts(t, b, "", 1)
	if openDraftForTest(t, a, toA).Body != "from B" || openDraftForTest(t, b, toB).Body != "from A" {
		t.Fatal("opposite moves mixed draft contents")
	}
}

func TestMoveAutosave(t *testing.T) {
	source, _ := draftFixture(t)
	target, _ := draftFixture(t)
	old := saveOutgoing(t, source, mobileDraft{Key: newDraftKey(), From: composeFrom, Body: "first"})
	next := mobileDraft{Key: newDraftKey(), From: "second@example.test", To: "to@example.test", Subject: "subject", Body: "updated"}
	data, _ := json.Marshal(next)
	_, err := source.MoveAutosave(target, old.Key, "stale", data)
	checkError(t, err, "draft_changed")
	listDrafts(t, target, "", 0)
	conflict := saveOutgoing(t, target, mobileDraft{Key: newDraftKey(), From: next.From, Body: "existing"})
	duplicate, _ := json.Marshal(mobileDraft{Key: conflict.Key, From: next.From})
	_, err = source.MoveAutosave(target, old.Key, old.Revision, duplicate)
	checkError(t, err, "draft_changed")
	if openDraftForTest(t, source, old.Key).Body != old.Body || openDraftForTest(t, target, conflict.Key).Body != conflict.Body {
		t.Fatal("conflict changed a draft")
	}
	version, err := source.MoveAutosave(target, old.Key, old.Revision, data)
	if err != nil {
		t.Fatal(err)
	}
	listDrafts(t, source, "", 0)
	got := openDraftForTest(t, target, next.Key)
	if got.From != next.From || got.Body != next.Body || got.To != next.To || got.Subject != next.Subject || got.Revision != version {
		t.Fatal("wrong sender or content")
	}
}
