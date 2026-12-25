package bridge

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

func arrivalCheck(t *testing.T, m *Mailbox, valid, after, wantValid, wantLast int64, uids ...int64) arrivalSnapshot {
	t.Helper()
	raw, err := m.Arrivals(valid, after)
	moveOK(t, err)
	var snapshot arrivalSnapshot
	moveOK(t, json.Unmarshal(raw, &snapshot))
	if snapshot.Valid != wantValid || snapshot.Last != wantLast ||
		snapshot.Items == nil || snapshot.Pending == nil || len(snapshot.Items) != len(uids) {
		t.Fatalf("unexpected arrival snapshot %s", raw)
	}
	for i, uid := range uids {
		if snapshot.Items[i].UID != uid {
			t.Fatalf("wanted UIDs %v, got %s", uids, raw)
		}
	}
	return snapshot
}

func TestArrivalsCursor(t *testing.T) {
	m, db := summaryFixture(t)
	arrivalCheck(t, m, 0, 0, 0, 0)
	_, err := db.Exec(`UPDATE folders SET valid=1, baseline=27;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(1,'INBOX',1,21,'t',0,'sender','history',0,'{}')`)
	moveOK(t, err)
	arrivalCheck(t, m, 0, 0, 1, 27)
	arrivalCheck(t, m, 1, 0, 1, 27)
	_, err = db.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(2,'INBOX',1,27,'t',0,'sender','previously missing',0,'{}'),
		(3,'INBOX',1,28,'t',0,'sender','new',0,'{}');
		INSERT INTO skipped_fetch VALUES('INBOX',1,29,0),('INBOX',2,1000,0),('Archive',1,41,0)`)
	moveOK(t, err)
	arrivalCheck(t, m, 0, 0, 1, 29)
	arrivalCheck(t, m, 1, 27, 1, 29, 28)
	m = account(t, filepath.Dir(filepath.Dir(m.root)))
	_, err = db.Exec(`DELETE FROM skipped_fetch;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(4,'INBOX',1,29,'t',0,'sender','recovered',0,'{}')`)
	moveOK(t, err)
	arrivalCheck(t, m, 1, 29, 1, 29)
	_, err = db.Exec("DELETE FROM messages")
	moveOK(t, err)
	arrivalCheck(t, m, 1, 29, 1, 29)
	_, err = db.Exec("UPDATE folders SET valid=4294967295, baseline=0")
	moveOK(t, err)
	arrivalCheck(t, m, 1, 29, math.MaxUint32, 0)
	_, err = db.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(5,'INBOX',4294967295,1,'t',0,'sender','first',0,'{}')`)
	moveOK(t, err)
	arrivalCheck(t, m, 1, 29, math.MaxUint32, 1)
	arrivalCheck(t, m, math.MaxUint32, 0, math.MaxUint32, 1, 1)
	_, err = m.Arrivals(-1, 0)
	checkError(t, err, "invalid")
	_, err = m.Arrivals(1, math.MaxUint32+1)
	checkError(t, err, "invalid")
}

func TestArrivalsOnlyAfterCompleteSnapshot(t *testing.T) {
	m, db := moveFixture(t)
	arrivalCheck(t, m, 10, 0, 10, 4, 2, 1)
	_, err := db.Exec("INSERT INTO initial_import VALUES(1)")
	moveOK(t, err)
	arrivalCheck(t, m, 10, 0, 10, 4)
	_, err = db.Exec("DELETE FROM initial_import; INSERT INTO move_scan VALUES('INBOX',10,2)")
	moveOK(t, err)
	arrivalCheck(t, m, 10, 0, 10, 4)
	_, err = db.Exec("UPDATE move_scan SET valid=9")
	moveOK(t, err)
	arrivalCheck(t, m, 10, 0, 10, 4, 2, 1)
	_, err = db.Exec("UPDATE folders SET selected=0 WHERE remote='INBOX'")
	moveOK(t, err)
	arrivalCheck(t, m, 10, 0, 0, 0)
}

func TestArrivalsBoundedInUIDOrder(t *testing.T) {
	m, db := summaryFixture(t)
	_, err := db.Exec(`UPDATE folders SET valid=1;
		WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<15)
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		SELECT n,'INBOX',1,n,'t',-n,'sender','subject',0,'{}' FROM ids;
		UPDATE messages SET pending='Корзина' WHERE id=13;
		UPDATE messages SET local_override='Спам' WHERE id=14;
		UPDATE messages SET seen=1 WHERE id=15`)
	moveOK(t, err)
	arrivalCheck(t, m, 1, 1, 1, 15, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3)
	_, err = db.Exec(`UPDATE messages SET pending='', local_override=NULL, seen=0`)
	moveOK(t, err)
	arrivalCheck(t, m, 1, 15, 1, 15)
}

func TestArrivalExactUnreadPreview(t *testing.T) {
	m, db := moveFixture(t)
	body := strings.Repeat("А", 230)
	_, err := db.Exec(`UPDATE messages SET subject='Встреча',local_override='Входящие',
		content=json_object('Sender','Анна','Address','user@example.test','Body',?,'HTML','sensitive') WHERE uid=1 AND remote='INBOX';
		INSERT INTO importance VALUES(-9043372036854775891,1,0)`, body)
	moveOK(t, err)
	s := arrivalCheck(t, m, 10, 0, 10, 4, 2, 1)
	item := s.Items[1]
	if item.ID != largeID || item.Subject != "Встреча" || item.Sender != "Анна" {
		t.Fatal(item)
	}
	raw, err := m.Arrivals(10, 0)
	moveOK(t, err)
	if bytes.Contains(raw, []byte("sensitive")) || bytes.Contains(raw, []byte(body)) || bytes.Contains(raw, []byte("user@example.test")) {
		t.Fatal("leaked message content in notification snapshot")
	}
	card, err := m.Arrival(10, 1, largeID)
	moveOK(t, err)
	page, err := m.FolderPage(sourceBox, "Встреча", false, false, 1)
	moveOK(t, err)
	var view struct {
		Page struct{ Items []json.RawMessage }
	}
	moveOK(t, json.Unmarshal(page, &view))
	if len(view.Page.Items) != 1 || !bytes.Equal(view.Page.Items[0], card) {
		t.Fatalf("preview mismatch %s / %s", page, card)
	}
	requireFlags(t, m, largeID, false, true, 0)
	for _, key := range [][3]int64{
		{0, 1, largeID}, {10, 1, 0}, {10, 2, largeID}, {10, 1, -2},
		{10, 1, -4}, {9, 7, -5}, {10, 3, -3}, {10, 4, -8},
	} {
		_, err = m.Arrival(key[0], key[1], key[2])
		checkError(t, err, "stale")
	}
	for _, sql := range []string{
		"UPDATE messages SET pending='Корзина'",
		"UPDATE messages SET pending='', seen=1",
		"UPDATE messages SET seen=0, local_override='Спам'",
		"UPDATE messages SET local_override=NULL; UPDATE folders SET present=0",
		"UPDATE folders SET present=1, valid=11",
	} {
		_, err = db.Exec(sql)
		moveOK(t, err)
		_, err = m.Arrival(10, 1, largeID)
		checkError(t, err, "stale")
		_, err = m.NotificationLetter(10, 1, largeID)
		if strings.Contains(sql, "seen=1") {
			moveOK(t, err)
		} else {
			checkError(t, err, "stale")
		}
	}
}

func TestArrivalsPendingReturn(t *testing.T) {
	m, db := moveFixture(t)
	_, err := db.Exec(`UPDATE messages SET content='{"MessageID":"<existing@example.test>"}' WHERE id=-4`)
	moveOK(t, err)
	moveOK(t, m.BatchMove(targetBox, sourceBox, moveIDs(-4)))
	before := arrivalCheck(t, m, 10, 4, 10, 4)
	if len(before.Pending) != 1 || len(before.Pending[0]) != 64 {
		t.Fatal(before.Pending)
	}
	_, err = db.Exec(`UPDATE messages SET remote='INBOX',id=-14,uid=5,pending='',local_override='Входящие' WHERE id=-4;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-15,'INBOX',10,6,'t',1,'a','s',0,'{"MessageID":"<fresh@example.test>","Address":"a@example.test"}')`)
	moveOK(t, err)
	after := arrivalCheck(t, m, 10, 4, 10, 6, 6, 5)
	if len(after.Pending) != 0 || after.Items[1].Fingerprint != before.Pending[0] ||
		after.Items[0].Fingerprint == before.Pending[0] || after.Items[0].Sender != "a@example.test" {
		t.Fatal(after)
	}
}

func TestArrivalSelection(t *testing.T) {
	m, db := moveFixture(t)
	// The core pins a new, unrouted INBOX delivery to its local inbox.
	_, err := db.Exec(`UPDATE messages SET local_override='Входящие' WHERE id=-2;
		UPDATE messages SET local_override='Спам' WHERE id=-3;
		UPDATE messages SET local_override='Корзина' WHERE id=-4`)
	moveOK(t, err)
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2)))
	requireMoves(t, m, 1)
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-2)))
	_, err = db.Exec(`UPDATE messages SET local_override='Входящие' WHERE id=-2`)
	moveOK(t, err)
	moveOK(t, m.BatchSeen(sourceBox, moveIDs(-2), true))
	requireFlags(t, m, -2, true, false, 1)
	checkError(t, m.BatchSeen(sourceBox, moveIDs(-3), false), "stale")
	checkError(t, m.BatchSeen(targetBox, moveIDs(-4), true), "stale")
}

func checkFoldersArrival(t *testing.T, m *Mailbox, request arrivalRequest, ids ...int64) folderSnapshot {
	t.Helper()
	input, err := json.Marshal(request)
	moveOK(t, err)
	raw, err := m.FolderArrivals(input)
	moveOK(t, err)
	var got folderSnapshot
	moveOK(t, json.Unmarshal(raw, &got))
	if got.Start == nil || got.Cursors == nil || got.Pending == nil || got.Items == nil || len(got.Items) != len(ids) {
		t.Fatalf("arrival state %s, wanted %v", raw, ids)
	}
	for i, id := range ids {
		v := got.Items[i]
		if v.ID != id || v.Valid == 0 || v.UID == 0 || v.Folder == "" || len(v.Fingerprint) != 64 {
			t.Fatalf("item %d: %+v", i, v)
		}
	}
	for key := range got.Cursors {
		if len(key) != 64 || got.Start[key].Valid == 0 {
			t.Fatalf("non-opaque cursor %q", key)
		}
	}
	return got
}

func TestFolderArrivalsGmailLabels(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `CREATE INDEX gmail_identity ON messages(thread,stamp,json_extract(content,'$.MessageID'),remote,local_override,sender,subject,seen);
	UPDATE folders SET valid=10;
	INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES ('[Gmail]/All Mail','Входящие','/',1,1,11)`)
	before := checkFoldersArrival(t, m, arrivalRequest{})
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
	(1,'INBOX',10,1,'a',1,'alice','subject',0,'{"MessageID":"<a@example.test>"}'),
	(2,'[Gmail]/All Mail',11,1,'a',1,'alice','subject',0,'{"MessageID":"<a@example.test>"}'),
	(3,'INBOX',10,2,'b',2,'alice','subject',0,'{"MessageID":"<b@example.test>"}')`)
	state := checkFoldersArrival(t, m, arrivalRequest{Cursors: before.Start}, 3, 2)
	if len(state.Cursors) != 2 {
		t.Fatal("expected a separate cursor per source")
	}
	checkFoldersArrival(t, m, arrivalRequest{Cursors: state.Cursors})
}

func TestFolderArrivalsEligibleAndExact(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
  INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
  ('INBOX.Custom','Входящие/Личное','.',1,1,10),
  ('Archive','Архив','/',1,1,11),
  ('Project/Spam','Проект/Спам','/',1,1,12),
  ('INBOX.Sent','Мои отправленные','.',1,1,13),
  ('INBOX.Drafts','Сохранённое','.',1,1,14),
  ('INBOX.Junk','Реклама','.',1,1,15),
  ('INBOX.Trash','Удалённые','.',1,1,16),
  ('a','Отправленные','/',1,1,17), ('b','Спам','/',1,1,18),
  ('c','Черновики','/',1,1,19), ('d','Корзина','/',1,1,20),
  ('[Gmail]/Sent Mail','Исходящие','/',1,1,21),
  ('Inactive','Другое','/',1,0,22), ('NoSelect','Группа','/',0,1,23)`)
	before := checkFoldersArrival(t, m, arrivalRequest{})
	if len(before.Start) != 4 {
		t.Fatal("wrong notification folders", before)
	}
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
   SELECT rowid,remote,valid,1,'t',rowid,'a','тема',0,'{"Body":"private","Sender":"Анна"}' FROM folders`)
	state := checkFoldersArrival(t, m, arrivalRequest{Cursors: before.Start}, 4, 3, 2, 1)
	for _, item := range state.Items {
		raw, err := m.Arrival(item.Valid, item.UID, item.ID)
		moveOK(t, err)
		var card searchLetter
		moveOK(t, json.Unmarshal(raw, &card))
		if card.ID != item.ID || card.LocalFolder != item.Folder || card.Sender != "Анна" || card.Subject != item.Subject {
			t.Fatal(card, item)
		}
	}
	for id := int64(5); id <= 15; id++ {
		_, err := m.Arrival(id+8, 1, id)
		checkError(t, err, "stale")
	}
	checkFoldersArrival(t, m, arrivalRequest{Cursors: state.Cursors})
	draftSQL(t, db, `UPDATE folders SET local='Спам' WHERE remote='Archive'`)
	_, err := m.Arrival(11, 1, 3)
	checkError(t, err, "stale")
}

func TestFolderArrivalsUpgradeAndCursorIsolation(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10,baseline=19;
   INSERT INTO folders(remote,local,delimiter,selectable,selected,valid,baseline) VALUES ('Archive','Архив','/',1,1,9,8);
   INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
     (-10,'INBOX',10,21,'a',1,'a','входящее',0,'{}'),
     (-11,'Archive',9,9,'b',2,'b','история',0,'{}')`)
	upgrade := checkFoldersArrival(t, m, arrivalRequest{Valid: 10, After: 20}, -10)
	if upgrade.Start[arrivalKey("INBOX")].Last != 20 || upgrade.Start[arrivalKey("Archive")].Last != 9 {
		t.Fatal(upgrade)
	}
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
  VALUES(-12,'Archive',9,10,'c',3,'c','новое',0,'{}');INSERT INTO skipped_fetch VALUES('INBOX',10,24,0)`)
	state := checkFoldersArrival(t, m, arrivalRequest{Cursors: upgrade.Start}, -12, -10)
	if state.Cursors[arrivalKey("INBOX")].Last != 24 {
		t.Fatal(state)
	}
	draftSQL(t, db, `DELETE FROM messages;DELETE FROM skipped_fetch;
  UPDATE folders SET valid=12,baseline=45 WHERE remote='Archive';
  INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
   (-15,'Archive',12,45,'a',5,'a','новое поколение',0,'{}'),
   (-16,'INBOX',10,24,'b',6,'b','восстановлено',0,'{}')`)
	next := checkFoldersArrival(t, m, arrivalRequest{Cursors: state.Cursors})
	if next.Cursors[arrivalKey("Archive")].Valid != 12 || next.Cursors[arrivalKey("INBOX")].Last != 24 {
		t.Fatal(next)
	}
	draftSQL(t, db, `UPDATE messages SET id=-17,uid=46 WHERE remote='Archive'`)
	checkFoldersArrival(t, m, arrivalRequest{Cursors: next.Cursors}, -17)
}

func TestFolderArrivalsPartialImportAndMoveScan(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO initial_import VALUES(1)`)
	preparing := checkFoldersArrival(t, m, arrivalRequest{})
	draftSQL(t, db, `DELETE FROM initial_import;
   INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
   VALUES(-15,'Archive',11,1,'t',1,'a','история',0,'{}')`)
	after := checkFoldersArrival(t, m, arrivalRequest{Cursors: preparing.Start})
	draftSQL(t, db, `INSERT INTO move_scan VALUES('Archive',11,2);
   INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
   VALUES(-16,'Archive',11,2,'t',2,'a','перенос',0,'{}'),(-17,'INBOX',10,5,'t',3,'a','новое',0,'{}')`)
	checkFoldersArrival(t, m, arrivalRequest{Cursors: after.Cursors}, -17)
}

func TestFolderArrivalsRetryAfterPartialRefresh(t *testing.T) {
	m, db := moveFixture(t)
	start := checkFoldersArrival(t, m, arrivalRequest{})
	draftSQL(t, db, `INSERT INTO initial_import VALUES(1);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-15,'Archive',11,1,'t',1,'a','получено до сбоя',0,'{}')`)
	retry := checkFoldersArrival(t, m, arrivalRequest{Cursors: start.Start})
	if retry.Start[arrivalKey("Archive")] != start.Start[arrivalKey("Archive")] {
		t.Fatal("lost original cursor", retry)
	}
	draftSQL(t, db, `DELETE FROM initial_import;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-17,'INBOX',10,5,'t',3,'a','получено после сбоя',0,'{}')`)
	success := checkFoldersArrival(t, m, arrivalRequest{Cursors: retry.Start}, -17, -15)
	checkFoldersArrival(t, m, arrivalRequest{Cursors: success.Cursors})
}

func TestFolderArrivalsSuppressMovesBeforeProfileLimit(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `UPDATE messages SET content='{"MessageID":"<moved>"}' WHERE id=-2`)
	moveOK(t, m.BatchMove(sourceBox, "Архив", moveIDs(-2)))
	start := checkFoldersArrival(t, m, arrivalRequest{})
	if len(start.Pending) != 1 || len(start.Pending[0]) != 64 {
		t.Fatal(start)
	}
	draftSQL(t, db, `UPDATE messages SET remote='Archive',valid=11,uid=1,id=-50,stamp=100,pending='' WHERE id=-2;
  WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<12)
  INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
    SELECT n,CASE WHEN n%2=0 THEN 'INBOX' ELSE 'Archive' END,10+n%2,10+n,'t',n,'a','s',0,
      CASE WHEN n=12 THEN '{"MessageID":"<moved>"}' ELSE '{}' END FROM ids`)
	// Identical fingerprint in another destination is a legitimate notification.
	state := checkFoldersArrival(t, m, arrivalRequest{Cursors: start.Start, Pending: start.Pending}, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3)
	if len(state.Pending) != 0 {
		t.Fatal("stale pending move")
	}
	checkFoldersArrival(t, m, arrivalRequest{Cursors: state.Cursors})
}

func TestFolderArrivalsInvalidRequest(t *testing.T) {
	m, _ := summaryFixture(t)
	for _, raw := range []string{"null", "[]", "", `{"after":-1}`, `{"cursors":{"key":{"valid":4294967296}}}`} {
		_, err := m.FolderArrivals([]byte(raw))
		checkError(t, err, "invalid")
	}
}
