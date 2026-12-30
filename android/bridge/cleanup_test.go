package bridge

import (
	"encoding/json"
	"testing"
)

func TestCleanupQueuesOnlyConfirmedSpam(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
	    VALUES ('Junk','Спам','/',1,1,17), ('Spam','Спам','/',1,1,17), ('Junk/child','Спам/Личное','/',1,1,17);
	    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
	    (-900000000000000001,'Junk',17,1,'t',100,'a','Same',0,'{}'),
	    (84,'Spam',17,1,'t',100,'a','Same',0,'{}'),
	    (85,'Junk/child',17,1,'t',100,'a','Same',0,'{}')`)
	_, err := m.PrepareCleanup("Черновики")
	checkError(t, err, "invalid")
	plan, err := m.PrepareCleanup("Спам")
	moveOK(t, err)
	if plan.Count() != 2 {
		t.Fatal(plan.Count())
	}
	checkError(t, plan.PurgeTrash("localhost", 993, "a", "b"), "invalid")
	// The background transfer can win the race after the confirmation is
	// shown. A busy result cannot have queued a partial set. Retry the
	// original selection only, even when the transfer delivered more spam.
	transfer := &Mailbox{root: m.root}
	if !transfer.beginBatch() {
		t.Fatal("unexpected transfer")
	}
	checkError(t, plan.QueueToTrash(), "busy")
	requireMoves(t, m, 0)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
	    VALUES (86,'Junk',17,2,'t',101,'a','New',0,'{}')`)
	transfer.endBatch()
	moveOK(t, plan.QueueToTrash())
	requireMoves(t, m, 2)
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM messages WHERE id IN (-900000000000000001,84) AND pending='Корзина'`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	plan, err = m.PrepareCleanup("Спам")
	moveOK(t, err)
	if plan.Count() != 1 {
		t.Fatal(plan.Count())
	}
	draftSQL(t, db, `UPDATE folders SET valid=18 WHERE remote='Junk'`)
	checkError(t, plan.QueueToTrash(), "stale")
}

func TestCleanupTrashSnapshot(t *testing.T) {
	m, db := moveFixture(t)
	plan, err := m.PrepareCleanup("Корзина")
	moveOK(t, err)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES (86,'Trash',10,2,'t',101,'a','New',0,'{}')`)
	var items []struct {
		ID         int64
		Remote     string
		Valid, UID uint32
	}
	moveOK(t, json.Unmarshal(plan.items, &items))
	if plan.Count() != 1 || len(items) != 1 || items[0].ID != -4 || items[0].Remote != "Trash" || items[0].Valid != 10 || items[0].UID != 1 {
		t.Fatal(items)
	}
	checkError(t, plan.QueueToTrash(), "invalid")
	if !m.beginBatch() {
		t.Fatal("busy")
	}
	defer m.endBatch()
	checkError(t, plan.PurgeTrash("localhost", 993, "a", "b"), "busy")
}

func TestDeleteDraftsValidatesEveryRevisionBeforeDeleting(t *testing.T) {
	m, db := draftFixture(t)
	local := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Subject: "local"})
	other := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Subject: "keep"})
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
	    VALUES (84,'Drafts',71,7,'t',100,'a','Same',0,'{}')`)
	listDrafts(t, m, "", 3)
	batch := func(revision string) []byte {
		data, err := json.Marshal(map[string]string{local.Key: revision, "server-84": ""})
		moveOK(t, err)
		return data
	}
	checkError(t, m.DeleteDrafts(batch("stale")), "draft_changed")
	checkError(t, m.DeleteDrafts([]byte("{}")), "draft_changed")
	listDrafts(t, m, "", 3)
	moveOK(t, m.DeleteDrafts(batch(local.Revision)))
	if left := listDrafts(t, m, "", 1)[0]; left.Key != other.Key {
		t.Fatal(left)
	}
	var retired int
	if err := db.QueryRow(`SELECT count(*) FROM draft_links WHERE key='server-84' AND remote='Drafts' AND valid=71 AND uid=7 AND retire`).Scan(&retired); err != nil || retired != 1 {
		t.Fatal(retired, err)
	}
}

func TestCleanupFolderToTrash(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid)
		VALUES ('News','Рассылки','/',1,1,11),('Second','Корзина','/',1,1,12);
		WITH RECURSIVE nums(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM nums WHERE x<47)
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		SELECT x,'News',11,x,'t',100,'a','s',0,'{}' FROM nums`)
	_, err := m.PrepareCleanup("Рассылки")
	checkError(t, err, "move_target")
	draftSQL(t, db, "UPDATE folders SET local='Вторая' WHERE remote='Second'")
	plan, err := m.PrepareCleanup("Рассылки")
	moveOK(t, err)
	if plan.Count() != 47 {
		t.Fatal(plan.Count())
	}
	checkError(t, plan.PurgeTrash("localhost", 993, "a", "b"), "invalid")
	draftSQL(t, db, "INSERT INTO importance VALUES(10,1,1)")
	checkError(t, plan.QueueToTrash(), "flags_pending")
	requireMoves(t, m, 0)
	draftSQL(t, db, "UPDATE importance SET dirty=0")
	moveOK(t, plan.QueueToTrash())
	requireMoves(t, m, 47)
	checkError(t, plan.QueueToTrash(), "stale")
	empty, err := m.PrepareCleanup("Рассылки")
	moveOK(t, err)
	if empty.Count() != 0 {
		t.Fatal(empty.Count())
	}
	checkError(t, empty.QueueToTrash(), "invalid")
}
