//go:build integration

package bridge

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

func TestLiveView(t *testing.T) {
	// A separate process trusts only this temporary fixture CA.
	if os.Getenv("KOTLETTER_LIVE_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLiveView$", "-test.v", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_LIVE_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		out, err := child.CombinedOutput()
		t.Log(string(out))
		if err != nil {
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
	cmd := exec.CommandContext(t.Context(), server, "-ca", ca, "-port", "0", "-smtp-port", "0", "-moves", "-compose", "-idle")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	moveOK(t, err)
	moveOK(t, cmd.Start())
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var port, smtp int
	_, err = fmt.Fscanf(bufio.NewReader(out), "SMTP_READY 127.0.0.1:%d\nREADY 127.0.0.1:%d\n", &smtp, &port)
	moveOK(t, err)
	pem, err := os.ReadFile(ca)
	moveOK(t, err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("invalid fixture CA")
	}
	x509.SetFallbackRoots(roots)
	const host, user, password, spam = "127.0.0.1", "reader@example.test", "Fixture123", "Спам"
	// Archive contains three messages with nonconsecutive sequence/UID pairs.
	// The user's local mapping, not the remote spelling, determines the role.
	raw, err := CheckFolders(host, port, user, password)
	moveOK(t, err)
	var list []folder
	moveOK(t, json.Unmarshal(raw, &list))
	for i, f := range list {
		list[i].Selected = true
		if f.Remote == "Archive" {
			list[i].Local = spam
		}
	}
	raw, err = json.Marshal(list)
	moveOK(t, err)
	m, db := summaryFixture(t)
	moveOK(t, m.ConfigureFolders(raw))
	moveOK(t, m.SyncAll(host, port, user, password))
	var id int64
	moveOK(t, db.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=3").Scan(&id))
	view := m.NewLiveFolder()
	defer view.Cancel()
	moveOK(t, view.Connect(host, port, user, password))
	check := func(want int) {
		t.Helper()
		got, err := view.Check(sourceBox, moveIDs(id))
		if err != nil || got != want {
			t.Fatalf("check=%d want %d err %v", got, want, err)
		}
	}
	check(0)
	peer, err := client.DialTLS(fmt.Sprintf("%s:%d", host, port), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	moveOK(t, err)
	defer peer.Terminate()
	moveOK(t, peer.Login(user, password))
	_, err = peer.Select("INBOX", false)
	moveOK(t, err)
	set := new(imap.SeqSet)
	set.AddNum(3)
	start := time.Now()
	moveOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.SeenFlag, imap.FlaggedFlag}, nil))
	// This fixture does not implement cross-client IDLE flag notifications.
	moveOK(t, view.AwaitTick())
	check(1)
	flags, err := m.currentFlags(id)
	moveOK(t, err)
	if !flags.Seen || !flags.Flagged {
		t.Fatalf("new flags absent: %+v", flags)
	}
	t.Log("silent server to local SQLite:", time.Since(start))
	check(0)
	start = time.Now()
	moveOK(t, peer.UidStore(set, imap.FormatFlagsOp(imap.RemoveFlags, true), []interface{}{imap.SeenFlag, imap.FlaggedFlag}, nil))
	moveOK(t, os.WriteFile(filepath.Join(work, "flag-hint"), nil, 0600))
	watch := m.NewWatch()
	defer watch.Cancel()
	ended := make(chan struct{})
	go func() { defer close(ended); watch.AwaitChange(host, port, user, password) }()
	moveOK(t, view.AwaitTick())
	check(1)
	flags, err = m.currentFlags(id)
	moveOK(t, err)
	if flags.Seen || flags.Flagged {
		t.Fatal(flags)
	}
	t.Log("IMAP IDLE FETCH to SQLite:", time.Since(start))
	if time.Since(start) > 4*time.Second {
		t.Fatal("did not wake on IDLE")
	}
	watch.Cancel()
	<-ended
	moveOK(t, peer.UidMove(set, "Trash"))
	check(2)
	moveOK(t, m.SyncAll(host, port, user, password))
	if len(moveRows(t, m, sourceBox)) != 2 || len(moveRows(t, m, targetBox)) != 1 {
		t.Fatal("moved mail was not reconciled")
	}
	check(0)
	// A changed folder list must be noticed even when the visible mailbox is unchanged.
	_, err = db.Exec("INSERT INTO folders(remote,local,delimiter,selectable,selected) VALUES('Removed','Removed','/',1,0)")
	moveOK(t, err)
	names, err := m.UnselectedFolders()
	if err != nil || string(names) != `["Removed"]` {
		t.Fatal(string(names), err)
	}
	// EXAMINE of a removed folder can fail before the periodic catalog is due.
	_, err = db.Exec("UPDATE folders SET selected=1,valid=1 WHERE remote='Removed'")
	moveOK(t, err)
	_, err = db.Exec("INSERT INTO inventory(remote,history,incoming) VALUES('Removed',0,0)")
	moveOK(t, err)
	view.catalog = time.Now()
	if got, err := view.Check("Removed", []byte("[]")); err != nil || got != 2 {
		t.Fatal(got, err)
	}
	view.catalog = time.Time{}
	check(2)
	view.Cancel()
	if view.AwaitTick() == nil {
		t.Fatal("wait after cancel")
	}
}
