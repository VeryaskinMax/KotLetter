package bridge

import (
	"encoding/json"
	"testing"
)

func localEdit(m *Mailbox, action, path, value string, paths ...string) error {
	raw, _ := json.Marshal(paths)
	return m.EditFolder("", 0, "", "", action, path, value, false, raw)
}

func TestFolderEditLocalBranch(t *testing.T) {
	m, db := moveFixture(t)
	moveOK(t, localEdit(m, "create", "Архив", "Договоры"))
	checkError(t, localEdit(m, "create", "Архив", "Договоры"), "invalid")
	moveOK(t, m.BatchMove(sourceBox, "Архив/Договоры", moveIDs(-2)))
	requireMoves(t, m, 0)
	moveOK(t, localEdit(m, "rename", "Архив", "Проекты", "Архив/Договоры", "Архив"))
	moveOK(t, localEdit(m, "move", "Проекты", sourceBox, "Проекты", "Проекты/Договоры"))
	const root = "Входящие/Проекты"
	const child = root + "/Договоры"
	if rows := moveRows(t, m, child); len(rows) != 1 || rows[0].ID != -2 {
		t.Fatal(rows)
	}
	s, err := m.readSummary(false)
	moveOK(t, err)
	if len(s.localOnly) != 1 || s.localOnly[0].Local != child || s.localOnly[0].LocalLoaded != 1 || s.localOnly[0].LocalUnread != 1 {
		t.Fatal(s)
	}
	moveOK(t, m.BatchSeen(child, moveIDs(-2), true))
	requireFlags(t, m, -2, true, false, 1)
	moveOK(t, localEdit(m, "delete", root, targetBox, root, child))
	requireMoves(t, m, 0)
	if rows := moveRows(t, m, targetBox); len(rows) != 2 {
		t.Fatal(rows)
	}
	s, err = m.readSummary(false)
	moveOK(t, err)
	if len(s.localOnly) != 0 {
		t.Fatal(s)
	}
	var remote string
	moveOK(t, db.QueryRow("SELECT remote FROM messages WHERE id=-2").Scan(&remote))
	if remote != "INBOX" {
		t.Fatal(remote)
	}
	for _, f := range s.Folders {
		if f.Remote == "Archive" && (!f.Hidden || f.Local != root) {
			t.Fatal(f)
		}
		if f.Local == targetBox && (f.LocalLoaded != 2 || f.LocalUnread != 1) {
			t.Fatal(f)
		}
	}
	moveOK(t, m.BatchSeen(targetBox, moveIDs(-2), false))
}

func TestFolderEditRejectsChangedBranch(t *testing.T) {
	m, _ := moveFixture(t)
	checkError(t, localEdit(m, "rename", sourceBox, "Inbox", sourceBox), "invalid")
	checkError(t, localEdit(m, "create", "", "Спам"), "invalid")
	checkError(t, localEdit(m, "create", "Архив", "foo/bar"), "invalid")
	moveOK(t, localEdit(m, "create", "Архив", "A"))
	checkError(t, localEdit(m, "delete", "Архив", targetBox, "Архив"), "stale")
	checkError(t, localEdit(m, "move", "Архив", "Архив/A", "Архив", "Архив/A"), "invalid")
	checkError(t, localEdit(m, "delete", "Архив", "Архив/A", "Архив", "Архив/A"), "move_target")
	moveOK(t, m.BatchMove(sourceBox, "Архив", moveIDs(-2)))
	checkError(t, localEdit(m, "rename", "Архив", "B", "Архив", "Архив/A"), "move_pending")
}

func TestFolderEditReadAll(t *testing.T) {
	m, db := moveFixture(t)
	_, err := db.Exec("UPDATE folders SET local='Входящие' WHERE remote IN ('Other','Trash'); UPDATE messages SET pending='Архив' WHERE id=-2")
	moveOK(t, err)
	moveOK(t, localEdit(m, "seen", sourceBox, ""))
	moveOK(t, localEdit(m, "seen", sourceBox, ""))
	for _, id := range []int64{largeID, -4, -3} {
		requireFlags(t, m, id, true, false, 2)
	}
	for _, id := range []int64{-2, -5, -6, -7, -8} {
		var seen bool
		moveOK(t, db.QueryRow("SELECT seen FROM messages WHERE id=?", id).Scan(&seen))
		if seen {
			t.Fatalf("changed excluded ID %d", id)
		}
	}
	checkError(t, localEdit(m, "seen", "Черновики", ""), "invalid")
}

func TestFolderEditLocalRules(t *testing.T) {
	m, db := moveFixture(t)
	draftSQL(t, db, `DELETE FROM draft_links; DELETE FROM messages WHERE id<>-2;
	UPDATE messages SET content='{"Address":"buyer@example.test"}'`)
	moveOK(t, localEdit(m, "create", "", "Projects"))
	data := []byte(`{"rules":[{"field":"sender","op":"equals","value":"buyer@example.test","target":"Projects","enabled":true}]}`)
	for _, want := range []int64{1, 0} {
		n, err := m.ApplyRules(data, "", nil)
		moveOK(t, err)
		if n != want {
			t.Fatalf("got %d changes, want %d", n, want)
		}
	}
	requireMoves(t, m, 0)
	if rows := moveRows(t, m, "Projects"); len(rows) != 1 || rows[0].ID != -2 {
		t.Fatal(rows)
	}
	moveOK(t, localEdit(m, "delete", "Projects", targetBox, "Projects"))
	moveOK(t, m.BatchSeen(targetBox, moveIDs(-2), true))
}
