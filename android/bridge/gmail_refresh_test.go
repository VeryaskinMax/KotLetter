package bridge

import (
	"bytes"
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGmailRefreshEligibility(t *testing.T) {
	for _, name := range []string{"imap.gmail.com", "IMAP.GOOGLEMAIL.COM."} {
		if !gmailHost(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"imap.beget.com", "imap.yandex.ru", "imap.gmail.com.example", "gmail.com"} {
		if gmailHost(name) {
			t.Fatal(name)
		}
	}
	s := inboxSummary{Folders: []folderSummary{
		{Remote: "INBOX", Validity: 1, Server: 2, Loaded: 2, Unread: 1},
		{Remote: "label", Validity: 3},
	}}
	g := gmailCheck{at: time.Now(), folders: map[string]gmailFolder{
		"INBOX": {Selectable: true, Valid: 1, Next: 8, Count: 2, Unseen: 1, ModSeq: 25},
		"label": {Selectable: true, Valid: 3, Next: 1, ModSeq: 17},
	}}
	for _, edit := range []inboxSummary{
		{Folders: s.Folders, PendingFlags: 1}, {Folders: s.Folders, PendingMoves: 1},
	} {
		if !edit.downloaded() || edit.complete() {
			t.Fatal("pending changes need reconciliation without an archive download")
		}
	}
	if !g.matches(s) {
		t.Fatal("invalid initial check")
	}
	for name, change := range map[string]func(*gmailFolder){
		"only flags":             func(f *gmailFolder) { f.ModSeq++ },
		"same count replacement": func(f *gmailFolder) { f.Next++ },
		"mailbox reset":          func(f *gmailFolder) { f.Valid++ },
		"expunge":                func(f *gmailFolder) { f.Count-- },
		"unread":                 func(f *gmailFolder) { f.Unseen++ },
		"delimiter":              func(f *gmailFolder) { f.Delimiter = "/" },
		"disabled":               func(f *gmailFolder) { f.Selectable = false },
	} {
		t.Run(name, func(t *testing.T) {
			next := g
			next.folders = maps.Clone(g.folders)
			f := next.folders["INBOX"]
			change(&f)
			next.folders["INBOX"] = f
			m := &Mailbox{root: t.TempDir()}
			if m.gmailFingerprint(&next, 1) == m.gmailFingerprint(&g, 1) {
				t.Fatal("accepted changed server state")
			}
		})
	}
	for name, change := range map[string]func(*inboxSummary){
		"import":                 func(v *inboxSummary) { v.importing = true },
		"flags":                  func(v *inboxSummary) { v.PendingFlags++ },
		"moves":                  func(v *inboxSummary) { v.PendingMoves++ },
		"skipped":                func(v *inboxSummary) { v.Folders[0].Skipped++ },
		"backlog":                func(v *inboxSummary) { v.Folders[1].Server++ },
		"not selected on server": func(v *inboxSummary) { v.Folders[1].Remote = "missing" },
	} {
		t.Run(name, func(t *testing.T) {
			local := s
			local.Folders = append([]folderSummary(nil), s.Folders...)
			change(&local)
			if g.matches(local) {
				t.Fatal("accepted incomplete profile")
			}
		})
	}
	delete(g.folders, "label")
	if g.matches(s) {
		t.Fatal("missing empty label")
	}
	g.folders["label"] = gmailFolder{Selectable: true, Valid: 3, Next: 1}
	if g.matches(s) {
		t.Fatal("zero modification sequence")
	}
}

func TestGmailReuseRequiresLocalAgreement(t *testing.T) {
	m, db := summaryFixture(t)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE folders SET valid=42;
		INSERT INTO inventory VALUES('INBOX',2,0);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(-1,'INBOX',42,3,'t',1,'a','s',1,'{"Version":1}'),
		(-2,'INBOX',42,5,'t',1,'a','s',0,'{"Version":1}')`)
	s, err := m.readSummary(false)
	if err != nil {
		t.Fatal(err)
	}
	prev := &gmailCheck{at: time.Now().Add(-24 * time.Hour), folders: map[string]gmailFolder{
		"INBOX": {Delimiter: "/", Selectable: true, Valid: 42, Next: 9, Count: 2, Unseen: 1, ModSeq: 8},
	}}
	if m.gmailDecision(prev, s) != "missing" || !m.saveGmailCheckpoint(prev, s) {
		t.Fatal("no revision for a complete profile")
	}
	saved, reason := m.readGmailCheckpoint()
	if reason != "" || saved.Started != prev.at.UnixMilli() {
		t.Fatal("bad saved revision", reason)
	}
	next := *prev
	next.at = time.Now()
	if !m.reuseGmail(&next, s) || m.stats.inbox == nil ||
		*m.stats.inbox != (watchCursor{42, 9, 2}) || m.stats.Loaded != 2 || m.stats.Server != 2 || m.stats.Processed != 0 {
		t.Fatal("missing IDLE cursor or incorrect counters")
	}
	if got, reason := m.readGmailCheckpoint(); reason != "" || got != saved {
		t.Fatal("fast check replaced or extended the checkpoint")
	}
	if strings.Contains(string(m.Progress()), "INBOX") {
		t.Fatal("revision leaked into progress")
	}
	other := *prev
	other.account[0]++
	if m.gmailDecision(&other, s) != "server" {
		t.Fatal("different account")
	}
	for name, q := range map[string]string{
		"uid":             "UPDATE messages SET uid=4 WHERE uid=3",
		"seen":            "UPDATE messages SET seen=1-seen",
		"flagged":         "INSERT INTO importance VALUES(-1,1,0)",
		"unconfirmed":     "INSERT INTO seen_queue VALUES(-2)",
		"changed catalog": "UPDATE folders SET present=0",
		"unfinished move": "INSERT INTO move_scan VALUES('INBOX',42,1)",
		"queued sent":     "CREATE TABLE sent_queue(seq INTEGER); INSERT INTO sent_queue VALUES(1)",
	} {
		t.Run(name, func(t *testing.T) {
			exec(q)
			if m.gmailDecision(&next, s) != "local" {
				t.Fatal("missed local change")
			}
			switch name {
			case "uid":
				exec("UPDATE messages SET uid=3 WHERE uid=4")
			case "seen":
				exec("UPDATE messages SET seen=1-seen")
			case "flagged":
				exec("DELETE FROM importance")
			case "unconfirmed":
				exec("DELETE FROM seen_queue")
			case "changed catalog":
				exec("UPDATE folders SET present=1")
			case "unfinished move":
				exec("DELETE FROM move_scan")
			case "queued sent":
				exec("DROP TABLE sent_queue")
			}
			if !m.reuseGmail(&next, s) {
				t.Fatal("failed to restore fixture")
			}
		})
	}
}

func TestGmailCheckpointRejectsUnsafeState(t *testing.T) {
	m, db := summaryFixture(t)
	if _, err := db.Exec(`UPDATE folders SET valid=1; INSERT INTO inventory VALUES('INBOX',0,0)`); err != nil {
		t.Fatal(err)
	}
	s, err := m.readSummary(false)
	if err != nil {
		t.Fatal(err)
	}
	g := &gmailCheck{at: time.Now(), folders: map[string]gmailFolder{
		"INBOX": {Delimiter: "/", Selectable: true, Valid: 1, Next: 1, ModSeq: 50},
	}}
	if !m.saveGmailCheckpoint(g, s) {
		t.Fatal("no checkpoint")
	}
	path := filepath.Join(m.root, gmailCheckpointName)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected private marker")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) != 104 || bytes.Contains(raw, []byte("INBOX")) {
		t.Fatal("unexpected saved data")
	}
	if m.gmailDecision(nil, s) != "unavailable" {
		t.Fatal("missing live status accepted")
	}
	if m.gmailDecision(g, inboxSummary{PendingFlags: 1}) != "pending" || m.gmailDecision(g, inboxSummary{importing: true}) != "incomplete" {
		t.Fatal("pending work skipped")
	}
	if m.gmailFingerprint(g, 1) == (&Mailbox{root: t.TempDir()}).gmailFingerprint(g, 1) {
		t.Fatal("profile identity ignored")
	}
	check := func(data []byte, want string) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if got := m.gmailDecision(g, s); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	check(raw[:40], "invalid")
	check(append(bytes.Clone(raw), 1), "invalid")
	for _, stamp := range []int64{0, -1, time.Now().Add(time.Hour).UnixMilli()} {
		bad := bytes.Clone(raw)
		binary.BigEndian.PutUint64(bad, uint64(stamp))
		check(bad, "invalid")
		invalid := *g
		invalid.at = time.UnixMilli(stamp)
		if m.saveGmailCheckpoint(&invalid, s) {
			t.Fatal("accepted an invalid timestamp")
		}
	}
	tampered := bytes.Clone(raw)
	binary.BigEndian.PutUint64(tampered, uint64(g.at.Add(-time.Hour).UnixMilli()))
	check(tampered, "server")
	for i, want := range map[int]string{8: "server", 40: "revision", 72: "local"} {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		check(bad, want)
	}
	check(raw, "unchanged")
	alias := filepath.Join(m.root, "alias")
	if err := os.Rename(path, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(alias, path); err != nil {
		t.Fatal(err)
	}
	if m.gmailDecision(g, s) != "invalid" {
		t.Fatal("followed a symbolic link")
	}
}
