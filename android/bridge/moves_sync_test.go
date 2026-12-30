//go:build integration

package bridge

import (
	"bufio"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMoveSync(t *testing.T) {
	// Exercise the same TLS fixture used by the emulator. Only this child
	// process trusts the temporary CA. All ports are allocated on loopback.
	if os.Getenv("KOTLETTER_MOVE_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMoveSync$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_MOVE_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	work := t.TempDir()
	server := filepath.Join(work, "imap")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", server, "../tests/imap_fixture.go")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ca := filepath.Join(work, "ca.pem")
	cmd := exec.CommandContext(t.Context(), server, "-ca", ca, "-port", "0", "-moves")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	moveOK(t, err)
	moveOK(t, cmd.Start())
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var port int
	if _, err := fmt.Fscanf(bufio.NewReader(out), "READY 127.0.0.1:%d\n", &port); err != nil {
		t.Fatal(err)
	}
	pem, err := os.ReadFile(ca)
	moveOK(t, err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("bad fixture certificate")
	}
	x509.SetFallbackRoots(roots)
	const host, user, password = "127.0.0.1", "reader@example.test", "Fixture123"
	const archive = "Archive"
	dir := t.TempDir()
	m := account(t, dir)
	syncAll := func() error { return m.SyncAll(host, port, user, password) }
	data, err := CheckFolders(host, port, user, password)
	moveOK(t, err)
	var list []folder
	moveOK(t, json.Unmarshal(data, &list))
	for i := range list {
		list[i].Selected = true
	}
	data, err = json.Marshal(list)
	moveOK(t, err)
	moveOK(t, m.ConfigureFolders(data))
	moveOK(t, syncAll())
	rows := moveRows(t, m, archive)
	if len(rows) != 3 || rows[2].Subject != "Архив 1" || len(moveRows(t, m, targetBox)) != 0 {
		t.Fatal("bad fixture", rows)
	}
	id := moveIDs(rows[0].ID, rows[2].ID)
	moveOK(t, m.BatchSeen(archive, id, true))
	moveOK(t, m.BatchImportant(archive, id, true))
	ignore := filepath.Join(work, "ignore-store")
	moveOK(t, os.WriteFile(ignore, nil, 0600))
	moveOK(t, syncAll())
	requireFlags(t, m, rows[0].ID, true, true, 2)
	checkError(t, m.BatchMove(archive, targetBox, id), "flags_pending")
	requireMoves(t, m, 0)
	moveOK(t, os.Remove(ignore))
	moveOK(t, syncAll())
	requireFlags(t, m, rows[0].ID, true, true, 0)
	moveOK(t, m.BatchMove(archive, targetBox, id))
	for _, name := range []string{"deny-move", "ignore-move"} {
		marker := filepath.Join(work, name)
		moveOK(t, os.WriteFile(marker, nil, 0600))
		checkError(t, syncAll(), "move_sync")
		requireMoves(t, m, 2)
		moveOK(t, os.Remove(marker))
	}
	// Restart with a rejected request. Two distinct UIDs move, both with
	// their flags. The unselected UID in between must remain in place.
	m = account(t, dir)
	moveOK(t, syncAll())
	if progress := m.stats.Move; progress == nil || progress.Total != 2 || progress.Moved != 2 {
		t.Fatalf("missing confirmations: %+v", progress)
	}
	requireMoves(t, m, 0)
	src, dest := moveRows(t, m, archive), moveRows(t, m, targetBox)
	if len(src) != 1 || src[0].ID != rows[1].ID || src[0].Seen || src[0].Flagged {
		t.Fatal("changed unselected message", src)
	}
	if len(dest) != 2 || dest[0].Subject != rows[0].Subject || dest[1].Subject != rows[2].Subject {
		t.Fatal("wrong destination", dest)
	}
	for _, entry := range dest {
		requireFlags(t, m, entry.ID, true, true, 0)
	}
	moveOK(t, m.BatchMove(targetBox, archive, moveIDs(dest[0].ID)))
	moveOK(t, syncAll())
	moveOK(t, syncAll())
	src, dest = moveRows(t, m, archive), moveRows(t, m, targetBox)
	if len(src) != 2 || len(dest) != 1 || src[0].ID == rows[0].ID || src[0].Subject != rows[0].Subject || dest[0].Subject != rows[2].Subject {
		t.Fatal("restore or repeat sync", src, dest)
	}
	// The server may reuse UIDs after recreating a mailbox. A queued
	// move must never act on the replacement generation.
	stale := moveIDs(src[1].ID)
	moveOK(t, m.BatchMove(archive, targetBox, stale))
	moveOK(t, os.WriteFile(filepath.Join(work, "reset-archive"), nil, 0600))
	moveOK(t, syncAll())
	requireMoves(t, m, 0)
	checkError(t, m.BatchMove(archive, targetBox, stale), "stale")
	if len(moveRows(t, m, archive)) != 2 || len(moveRows(t, m, targetBox)) != 1 {
		t.Fatal("moved a reused UID")
	}
	// A fresh folder confirmation after the rollover must move both
	// current messages while preserving the now empty server folder.
	plan, err := m.PrepareCleanup(archive)
	moveOK(t, err)
	if plan.Count() != 2 {
		t.Fatal(plan.Count())
	}
	moveOK(t, plan.QueueToTrash())
	moveOK(t, syncAll())
	requireMoves(t, m, 0)
	after, err := savedFolders(m.root)
	moveOK(t, err)
	for _, f := range after {
		if f.Remote == archive && f.Selected && len(moveRows(t, m, archive)) == 0 && len(moveRows(t, m, targetBox)) == 3 {
			return
		}
	}
	t.Fatal("expected an empty Archive and three messages in Trash")
}
