//go:build integration

package bridge

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

func TestSyncWithCleanup(t *testing.T) {
	// A separate process trusts only this temporary fixture CA.
	if os.Getenv("KOTLETTER_CLEANUP_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSyncWithCleanup$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_CLEANUP_CHILD=1", "GODEBUG=x509usefallbackroots=1")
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
	cmd := exec.CommandContext(t.Context(), server, "-ca", ca, "-port", "0", "-smtp-port", "0", "-moves", "-compose")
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
	inbox, junk := moveRows(t, m, sourceBox), moveRows(t, m, spam)
	if len(inbox) != 3 || len(junk) != 3 {
		t.Fatal(inbox, junk)
	}
	moveOK(t, m.BatchMove(sourceBox, targetBox, moveIDs(inbox[0].ID, inbox[1].ID)))
	moveOK(t, m.SyncAll(host, port, user, password))
	trash := moveRows(t, m, targetBox)
	if len(trash) != 2 {
		t.Fatal(trash)
	}
	epoch := time.Now().Add(-120 * time.Hour).UnixMilli()
	sync := func() {
		t.Helper()
		moveOK(t, m.SyncWithCleanup(host, port, user, password, nil, 2, 1, epoch, epoch))
	}
	// First observation never deletes old mail. Advance only the recorded
	// observation of selected rows, leaving all other clocks fresh.
	sync()
	age := func(id int64, hours int) {
		t.Helper()
		result, err := db.Exec("UPDATE cleanup_clock SET observed=? WHERE message=?", time.Now().Add(-time.Duration(hours)*time.Hour).UnixMilli(), id)
		moveOK(t, err)
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			t.Fatalf("clock for %d: %d %v", id, n, err)
		}
	}
	age(trash[0].ID, 49)
	age(trash[1].ID, 25)
	age(junk[0].ID, 73) // Older than both limits, but new to Trash after the move.
	age(junk[1].ID, 23)
	// A second client delivers messages with deliberately old Date and
	// INTERNALDATE. The first sync to see them must not move or purge them.
	peer, err := client.DialTLS(fmt.Sprintf("%s:%d", host, port), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	moveOK(t, err)
	moveOK(t, peer.Login(user, password))
	old := time.Now().UTC().Add(-365 * 24 * time.Hour)
	for _, remote := range []string{"Archive", "Trash"} {
		msg := fmt.Sprintf("From: test@example.test\r\nTo: %s\r\nMessage-ID: <fresh-%s@example.test>\r\nSubject: Fresh %s\r\nDate: %s\r\n\r\nnew arrival\r\n", user, remote, remote, old.Format(time.RFC1123Z))
		moveOK(t, peer.Append(remote, nil, old, bytes.NewBufferString(msg)))
	}
	moveOK(t, peer.Logout())
	verify := func(box *Mailbox, folder string, want ...string) {
		t.Helper()
		var got []string
		for _, row := range moveRows(t, box, folder) {
			got = append(got, row.Subject)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %q, want %q", folder, got, want)
		}
	}
	for range 2 {
		sync()
		verify(m, sourceBox, inbox[2].Subject)
		verify(m, spam, junk[1].Subject, junk[2].Subject, "Fresh Archive")
		verify(m, targetBox, trash[1].Subject, junk[0].Subject, "Fresh Trash")
	}
	// A fresh cache checks actual server state independently of local rows.
	second := account(t, t.TempDir())
	moveOK(t, second.ConfigureFolders(raw))
	moveOK(t, second.SyncAll(host, port, user, password))
	verify(second, sourceBox, inbox[2].Subject)
	verify(second, spam, junk[1].Subject, junk[2].Subject, "Fresh Archive")
	verify(second, targetBox, trash[1].Subject, junk[0].Subject, "Fresh Trash")
}
