package bridge

import (
	"encoding/json"
	"testing"
)

func TestMergedRemapSerializedWithWrites(t *testing.T) {
	m, _ := moveFixture(t)
	other := &Mailbox{root: m.root}
	list, err := savedFolders(m.root)
	moveOK(t, err)
	data, err := json.Marshal(list)
	moveOK(t, err)
	if !m.beginEdit() {
		t.Fatal("unexpected edit")
	}
	err = other.ConfigureFolders(data)
	m.endEdit()
	checkError(t, err, "busy")
	locks := m.draftLocks()
	locks.operation.Lock()
	err = other.ConfigureFolders(data)
	locks.operation.Unlock()
	checkError(t, err, "busy")
	locks.files.Lock()
	err = other.ConfigureFolders(data)
	locks.files.Unlock()
	checkError(t, err, "busy")
	moveOK(t, other.ConfigureFolders(data))
}

func TestMergedMoveSourceAndCancellation(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES('All','Входящие','/',1,1,10);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-11,'All',10,2,'t',1,'a','s',0,'{}')`)
	checkError(t, m.BatchMove(targetBox, sourceBox, moveIDs(-4)), "move_target")
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2, -11)))
	list, err := savedFolders(m.root)
	moveOK(t, err)
	moveOK(t, m.checkPendingFolders(list))
	checkError(t, m.checkPendingFolders(append(list, folder{"Trash|pending", targetBox, "|", true, true})), "move_pending")
	checkError(t, m.CancelMoves(sourceBox, moveIDs(-2, -3)), "stale")
	requireMoves(t, m, 2)
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-2)))
	requireMoves(t, m, 1)
	f, err := m.currentFlags(-11)
	if err != nil || f.Pending != targetBox {
		t.Fatal("other UID was cancelled", f, err)
	}
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-11)))
	requireMoves(t, m, 0)
}

func TestMergedReadFlagsOnlyLinkMatchingGmailCopies(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES('All','Входящие','/',1,1,10);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(-11,'All',10,2,'t',1,'a','s',0,'{}'),
		(-12,'All',10,3,'t',1,'b','s',0,'{}'),
		(-13,'All',9,2,'t',1,'a','s',0,'{}'),
		(-14,'All',10,4,'t',1,'a','s',0,'{}');
		UPDATE messages SET pending='Корзина' WHERE id=-14;
		UPDATE messages SET content='{"MessageID":"<same@example.test>"}' WHERE id IN (-2,-4,-7,-11,-12,-13,-14)`)
	moveOK(t, m.SetSeen(-2, true))
	requireFlags(t, m, -11, false, false, 1)
	draftSQL(t, db, `CREATE INDEX gmail_identity ON messages(thread,stamp,json_extract(content,'$.MessageID'),remote,local_override,sender,subject,seen)`)
	// The visible row was already read. Its hidden label must still be queued.
	moveOK(t, m.SetSeen(-2, true))
	requireFlags(t, m, -11, true, false, 2)
	requireFlags(t, m, -12, false, false, 2)
	moveOK(t, m.BatchSeen(sourceBox, moveIDs(-2), false))
	requireFlags(t, m, -11, false, false, 2)
	moveOK(t, m.SetImportant(-2, true))
	requireFlags(t, m, -11, false, false, 2)
	draftSQL(t, db, `DELETE FROM seen_queue; UPDATE importance SET dirty=0`)
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2)))
	f, err := m.currentFlags(-11)
	if err != nil || f.Pending != "" {
		t.Fatal("MOVE expanded to another label", f, err)
	}
}

func TestMergedDraftsReadSourcesButNeverGuessDestination(t *testing.T) {
	m, db := draftFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES('Drafts|template','Черновики','|',1,1,55)`)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(-99,'Drafts',71,33,'t',1,'a','Original',1,json_object('Subject','Original','Address',?,'To','user@example.test')),
		(-100,'Drafts|template',55,33,'t',2,'a','Template',1,json_object('Subject','Template','Address',?,'To','user@example.test'))`, composeFrom, composeFrom)
	listDrafts(t, m, "", 2)
	if openDraftForTest(t, m, "server--100").Subject != "Template" {
		t.Fatal("wrong template")
	}
	d := openDraftForTest(t, m, "server--99")
	if d.Subject != "Original" {
		t.Fatal("wrong original")
	}
	d.Subject = "Local edit"
	d = saveOutgoing(t, m, d)
	moveOK(t, m.ReconcileDrafts(""))
	listDrafts(t, m, "", 2)
	_, err := m.submissionSource(d.Key)
	checkError(t, err, "draft_mapping")
	checkError(t, m.DeleteDraft(d.Key, d.Revision), "draft_mapping")
	_, err = m.draftWork(composeFrom)
	checkError(t, err, "draft_mapping")
	draftSQL(t, db, "UPDATE folders SET selected=0 WHERE remote='Drafts'")
	_, err = m.draftWork(composeFrom)
	checkError(t, err, "draft_mapping")
	draftSQL(t, db, "UPDATE folders SET selected=(remote='Drafts') WHERE local='Черновики'")
	ref, err := m.submissionSource(d.Key)
	if err != nil || ref.remote != "Drafts" || ref.valid != 71 || ref.uid != 33 {
		t.Fatal("lost original identity", ref, err)
	}
}

func TestMergedDraftReconciliationRequiresCompleteOriginalSource(t *testing.T) {
	m, db := draftFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES('Drafts|template','Черновики','|',1,1,55);
		INSERT INTO inventory VALUES('Drafts',0,0), ('Drafts|template',1,0)`)
	for remote, valid := range map[string]int{"Drafts": 71, "Drafts|template": 55} {
		d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Subject: remote})
		draftSQL(t, db, `INSERT INTO draft_links(key,remote,valid,uid,digest) VALUES(?,?,?,18,?)`,
			d.Key, remote, valid, d.Revision)
	}
	moveOK(t, m.ReconcileDrafts(""))
	p := listDrafts(t, m, "", 1)[0]
	if p.Subject != "Drafts|template" || !p.Synced {
		t.Fatal("an incomplete source inherited its sibling's inventory", p)
	}
	draftSQL(t, db, "UPDATE inventory SET history=0 WHERE remote='Drafts|template'")
	moveOK(t, m.ReconcileDrafts(""))
	listDrafts(t, m, "", 0)
}

func TestMergedSentIgnoresOutboxAndProtectsPendingCopy(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
		('Исходящие','Отправленные','|',1,1,1),('Отправленные','Отправленные','|',1,1,2);
		CREATE TABLE sent_queue(seq INTEGER PRIMARY KEY,mid TEXT UNIQUE NOT NULL,wire BLOB NOT NULL,stage INTEGER NOT NULL DEFAULT 0);
		INSERT INTO sent_queue VALUES(1,'id',X'00',1)`)
	moveOK(t, m.checkSentFolder())
	list, err := savedFolders(m.root)
	moveOK(t, err)
	moveOK(t, m.checkPendingFolders(list))
	checkError(t, m.checkPendingFolders(append(list, folder{"Extra", "Отправленные", "|", true, true})), "sent_folder")
	for i := range list {
		if list[i].Remote == "Отправленные" {
			list[i].Remote = "Other sent"
		}
	}
	checkError(t, m.checkPendingFolders(list), "sent_folder")
}
