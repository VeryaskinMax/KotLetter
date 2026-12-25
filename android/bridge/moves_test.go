package bridge

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

const (
	sourceBox = "Входящие"
	targetBox = "Корзина"
	largeID   = -9043372036854775891
)

func moveFixture(t *testing.T) (*Mailbox, *sql.DB) {
	t.Helper()
	m, db := summaryFixture(t)
	_, err := db.Exec(`UPDATE folders SET valid=10;
	INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
	('Trash','Корзина','/',1,1,10), ('Archive','Архив','/',1,1,11),
	('Drafts','Черновики','/',1,1,12), ('Other','Другое','/',1,0,13);
	INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
	(-9043372036854775891,'INBOX',10,1,'t',1,'a','s',0,'{}'),
	(-2,'INBOX',10,2,'t',1,'a','s',0,'{}'),
	(-3,'INBOX',10,3,'t',1,'a','s',1,'{}'),
	(-4,'Trash',10,1,'t',1,'a','s',0,'{}'),
	(-5,'INBOX',9,7,'t',1,'a','s',0,'{}'),
	(-6,'Drafts',12,1,'t',1,'a','s',0,'{}'),
	(-7,'Other',13,2,'t',1,'a','s',0,'{}'),
	(-8,'INBOX',10,4,'t',1,'a','s',0,'{}');
	INSERT INTO draft_links(key,remote,valid,uid) VALUES('linked','INBOX',10,4)`)
	if err != nil {
		t.Fatal(err)
	}
	return m, db
}

func moveIDs(ids ...int64) []byte {
	raw, _ := json.Marshal(ids)
	return raw
}

func moveOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireMoves(t *testing.T, m *Mailbox, n int64) {
	t.Helper()
	s, err := m.readSummary(false)
	if err != nil || s.PendingMoves != n {
		t.Fatalf("pending moves=%d, expected %d (%v)", s.PendingMoves, n, err)
	}
}

type movePreview struct {
	ID               int64
	Subject, Pending string
	Seen, Flagged    bool
}

func moveRows(t *testing.T, m *Mailbox, folder string) []movePreview {
	t.Helper()
	data, err := m.FolderPage(folder, "", false, false, 1)
	moveOK(t, err)
	var view struct{ Page struct{ Items []movePreview } }
	moveOK(t, json.Unmarshal(data, &view))
	return view.Page.Items
}

func TestMoveRejectInvalidSelection(t *testing.T) {
	m, _ := moveFixture(t)
	for _, data := range []string{"", "null", "[]", "[null]", "[0]", "[true]", "[-2,-2]", "[1.5]", "[98765432109876543210]", "[1] [2]"} {
		checkError(t, m.BatchMove(sourceBox, targetBox, []byte(data)), "invalid")
	}
	for _, target := range []string{"", sourceBox, "Черновики", "Другое", "missing"} {
		checkError(t, m.BatchMove(sourceBox, target, moveIDs(-2)), "move_target")
	}
	checkError(t, m.BatchMove("Черновики", targetBox, moveIDs(-6)), "invalid")
	checkError(t, m.BatchMove(targetBox, targetBox, moveIDs(-4)), "move_target")
	checkError(t, m.BatchMove("Другое", targetBox, moveIDs(-7)), "stale")
	// Mismatched folder, stale generation, hidden draft, absent ID.
	for _, id := range []int64{-4, -5, -6, -7, -8, -9} {
		input := moveIDs(-2, id)
		checkError(t, m.BatchMove(sourceBox, targetBox, input), "stale")
		checkError(t, m.BatchSeen(sourceBox, input, true), "stale")
		checkError(t, m.BatchImportant(sourceBox, input, true), "stale")
	}
	requireFlags(t, m, -2, false, false, 0)
	requireMoves(t, m, 0)
}

func TestMoveWaitsForSelectedFlags(t *testing.T) {
	m, _ := moveFixture(t)
	ids := moveIDs(largeID, -2)
	// The same UID in a different mailbox and the rest of this thread
	// must remain untouched. Setting an already clear flag is a no-op.
	moveOK(t, m.BatchSeen(sourceBox, ids, false))
	moveOK(t, m.BatchImportant(sourceBox, ids, false))
	requireFlags(t, m, largeID, false, false, 0)
	moveOK(t, m.BatchSeen(sourceBox, moveIDs(largeID), true))
	checkError(t, m.BatchMove(sourceBox, targetBox, ids), "flags_pending")
	requireMoves(t, m, 0)
	moveOK(t, m.BatchImportant(sourceBox, moveIDs(-2), true))
	checkError(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2, -3)), "flags_pending")
	requireMoves(t, m, 0)
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(-3)))
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-3)))
	moveOK(t, m.BatchSeen(sourceBox, ids, true))
	moveOK(t, m.BatchImportant(sourceBox, ids, true))
	m = account(t, filepath.Dir(filepath.Dir(m.root)))
	requireFlags(t, m, largeID, true, true, 2)
	requireFlags(t, m, -2, true, true, 2)
	requireFlags(t, m, -3, true, false, 2)
	requireFlags(t, m, -4, false, false, 2)
}

func TestMoveExactSelectionAndRestart(t *testing.T) {
	m, _ := moveFixture(t)
	ids := moveIDs(largeID, -2)
	moveOK(t, m.BatchMove(sourceBox, targetBox, ids))
	m = account(t, filepath.Dir(filepath.Dir(m.root)))
	requireMoves(t, m, 2)
	count := 0
	for _, row := range moveRows(t, m, sourceBox) {
		if row.Pending != "" {
			if (row.ID != largeID && row.ID != -2) || row.Pending != targetBox {
				t.Fatal(row)
			}
			count++
		}
	}
	if count != 2 {
		t.Fatal("missing queued moves")
	}
	checkError(t, m.SetSeen(-2, true), "move_pending")
	checkError(t, m.SetImportant(-2, true), "move_pending")
	checkError(t, m.BatchSeen(sourceBox, ids, true), "move_pending")
	checkError(t, m.BatchMove(sourceBox, "Архив", ids), "move_pending")
	checkError(t, m.BatchImportant(sourceBox, ids, true), "move_pending")
	requireFlags(t, m, -2, false, false, 0)
	checkError(t, m.CancelMoves(sourceBox, moveIDs(-2, -3)), "stale")
	requireMoves(t, m, 2)
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-2)))
	requireMoves(t, m, 1)
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(largeID)))
	requireMoves(t, m, 0)
	moveOK(t, m.BatchMove(targetBox, sourceBox, moveIDs(-4)))
	requireMoves(t, m, 1)
}

func TestMovePreservesMapping(t *testing.T) {
	m, _ := moveFixture(t)
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2)))
	list := []folder{{"INBOX", sourceBox, "/", true, true}, {"Archive", "Архив", "/", true, true}, {"Trash", targetBox, "/", true, true}}
	configure := func() error {
		raw, _ := json.Marshal(list)
		return m.ConfigureFolders(raw)
	}
	moveOK(t, configure())
	list[1].Local, list[2].Local = list[2].Local, list[1].Local
	checkError(t, configure(), "move_pending")
	list[1].Local, list[2].Local = list[2].Local, list[1].Local
	list[2].Selected = false
	checkError(t, configure(), "move_pending")
	moveOK(t, m.CancelMoves(sourceBox, moveIDs(-2)))
	moveOK(t, configure())
	checkError(t, m.BatchMove(sourceBox, targetBox, moveIDs(-2)), "move_target")
}

func TestMoveSerializesAcrossHandles(t *testing.T) {
	m, _ := moveFixture(t)
	other := account(t, filepath.Dir(filepath.Dir(m.root)))
	if !m.beginEdit() {
		t.Fatal("unexpected local operation")
	}
	checkError(t, other.BatchMove(sourceBox, targetBox, moveIDs(-2)), "busy")
	checkError(t, other.SetImportant(-2, true), "busy")
	m.endEdit()
	if !m.beginBatch() {
		t.Fatal("already running")
	}
	defer m.endBatch()
	moveOK(t, other.BatchSeen(sourceBox, moveIDs(-2, largeID), true))
	moveOK(t, other.BatchImportant(sourceBox, moveIDs(-2, largeID), true))
	for _, id := range []int64{-2, largeID} {
		flags, err := other.currentFlags(id)
		moveOK(t, err)
		if !flags.Seen || !flags.Flagged {
			t.Fatal("flag update delayed behind sync")
		}
	}
	checkError(t, other.BatchMove(sourceBox, targetBox, moveIDs(-2)), "busy")
	checkError(t, other.CancelMoves(sourceBox, moveIDs(-2)), "busy")
	checkError(t, other.ConfigureFolders([]byte("[]")), "busy")
	checkError(t, other.SyncAll("", 0, "", ""), "busy")
	independent, _ := moveFixture(t)
	moveOK(t, independent.BatchMove(sourceBox, targetBox, moveIDs(-2)))
}
