package mailcore

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestCompactFlagsAndSafeFallback(t *testing.T) {
	for _, outcome := range []string{"ok", "partial", "unsupported", "eof"} {
		t.Run(outcome, func(t *testing.T) {
			m := snapshotPeer(t, 1, outcome)
			m.compactFlags = true
			m.timings = newSyncTimings()
			got, err := m.snapshot("INBOX")
			if outcome == "eof" {
				if err == nil || detailFor(err).Command != "UID_FETCH_FLAGS" {
					t.Fatalf("lost connection: %v", err)
				}
				return
			}
			if err != nil || !got.flagged[1] || got.unread[1] != (outcome != "ok") {
				t.Fatalf("flags: %v %v", got, err)
			}
			want := 3 // EXAMINE, ALL, FLAGS
			if outcome != "ok" {
				want += 2
			}
			if len(m.timings.rows) != want {
				t.Fatal(m.timings.rows)
			}
		})
	}
}

func TestCompactSyncWithVerifiedCache(t *testing.T) {
	r, s, _ := setup(t)
	c, _ := probeMailbox(t, 101, 0)
	check := func() *syncTimings {
		t.Helper()
		m, err := c.reconnect()
		if err != nil {
			t.Fatal(err)
		}
		defer m.finishSync()
		r.timings = newSyncTimings()
		m.compactFlags = true
		m.timings = r.timings
		var last progress
		if err = s.synchronize(r, m, func(p progress) { last = p }); err != nil {
			t.Fatal(err)
		}
		r.Checkpoints = last.Checkpoints
		if r.Checkpoints["INBOX"].Count != 101 {
			t.Fatal("incorrect checkpoint")
		}
		return m.timings
	}
	has := func(v *syncTimings, cmd string) bool {
		for _, row := range v.rows {
			if row.Folder == "inbox" && row.Command == cmd {
				return true
			}
		}
		return false
	}
	first := check()
	if !has(first, "UID_FETCH_FLAGS") || has(first, "UID_SEARCH_FLAGGED") || !has(first, "PREPARE") || !has(first, "FOLDER") {
		t.Fatal(first.rows)
	}
	var ids []uint32
	for i := uint32(1); i <= 101; i++ {
		ids = append(ids, i)
	}
	if err := c.markSeen("INBOX", 1, ids, true); err != nil {
		t.Fatal(err)
	}
	if err := c.markImportant("INBOX", 1, ids[:1], true); err != nil {
		t.Fatal(err)
	}
	again := check()
	if !has(again, "STATUS") || has(again, "UID_SEARCH_ALL") || has(again, "UID_SEARCH_UNSEEN") || !has(again, "UID_SEARCH_FLAGGED") || count(t, s, "SELECT count(*) FROM messages WHERE seen=0") != 0 {
		t.Fatal(again.rows)
	}
	if err := c.markSeen("INBOX", 1, ids[:1], false); err != nil {
		t.Fatal(err)
	}
	third := check()
	if !has(third, "UID_FETCH_FLAGS") || count(t, s, "SELECT count(*) FROM messages JOIN importance i ON i.message=id WHERE uid=1 AND NOT seen AND marked") != 1 {
		t.Fatal(third.rows)
	}
	if _, err := s.Exec("UPDATE messages SET uid=1999 WHERE uid=101"); err != nil {
		t.Fatal(err)
	}
	if !has(check(), "UID_SEARCH_ALL") {
		t.Fatal("trusted stale local UIDs")
	}
}

func TestYandexEmptyCheckpointRequiresUnchangedFolder(t *testing.T) {
	r, s, _ := setup(t)
	c, _ := probeMailbox(t, 0, 0)
	r.Endpoint.Host = "imap.yandex.ru"
	check := func() progress {
		t.Helper()
		m, err := c.reconnect()
		if err != nil {
			t.Fatal(err)
		}
		defer m.finishSync()
		r.timings = newSyncTimings()
		m.timings = r.timings
		m.compactFlags = true
		var last progress
		if err = s.synchronize(r, m, func(p progress) { last = p }); err != nil {
			t.Fatal(err)
		}
		r.Checkpoints = last.Checkpoints
		return last
	}
	check()
	cp := r.Checkpoints["INBOX"]
	if cp.Next == 0 || cp.Count != 0 || s.cachedIDs("INBOX", cp) == nil {
		t.Fatal(cp)
	}
	check()
	seenStatus := false
	for _, v := range r.timings.rows {
		if v.Command == "STATUS" {
			seenStatus = true
		}
		if strings.HasPrefix(v.Command, "UID_SEARCH") || v.Command == "EXAMINE" && v.Folder == "inbox" {
			t.Fatal(v)
		}
	}
	if !seenStatus {
		t.Fatal("missing STATUS validation")
	}
	if err := c.Append("INBOX", nil, time.Now(), strings.NewReader(raw(1))); err != nil {
		t.Fatal(err)
	}
	last := check()
	if last.Loaded != 1 || last.Total != 1 || s.cachedIDs("INBOX", cp) != nil {
		t.Fatal("first delivery missed")
	}
}

func TestGmailConnectionBudget(t *testing.T) {
	for i, seconds := range []int{12, 12, 35} {
		r := request{Action: "sync", Endpoint: endpoint{Host: "imap.gmail.com", Security: "TLS"}, loginAttempt: i + 1}
		if got := connectBudget(r); got != time.Duration(seconds)*time.Second {
			t.Fatal(i, got)
		}
	}
	for _, tc := range []struct {
		action, host, security string
		want                   bool
	}{
		{"sync", "IMAP.Gmail.COM.", "TLS", true}, {"sync", "imap.googlemail.com", "TLS", true},
		{"sync", "imap.gmail.com.example", "TLS", false}, {"watchInbox", "imap.gmail.com", "TLS", false},
		{"sync", "imap.gmail.com", "STARTTLS", false}, {"send", "imap.gmail.com", "TLS", false},
	} {
		if syncGmail(request{Action: tc.action, Endpoint: endpoint{Host: tc.host, Security: tc.security}}) != tc.want {
			t.Fatal(tc)
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	wire := fetchConn{Conn: a, greetingDeadline: time.Now().Add(30 * time.Millisecond)}
	if err := wire.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(400 * time.Millisecond); b.Close() }()
	before := time.Now()
	_, err := wire.Read(make([]byte, 1))
	if err == nil || !transient(err) || time.Since(before) > 300*time.Millisecond {
		t.Fatalf("bootstrap was not bounded: %v", err)
	}
	wire.greetingDeadline = time.Time{}
	if err := wire.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	go b.Write([]byte{1})
	if _, err := wire.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestDialTimingsLocalhostOnly(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	stats := newSyncTimings()
	c, err := dialServer(t.Context(), fmt.Sprintf("localhost:%d", listener.Addr().(*net.TCPAddr).Port), 3*time.Second, stats)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(stats.rows) != 2 || stats.rows[0].Command != "DNS" || stats.rows[1].Command != "DIAL" || stats.rows[0].TotalMs > stats.rows[1].TotalMs {
		t.Fatal(stats.rows)
	}
}

func TestTimingSummaryPrivacy(t *testing.T) {
	v := newSyncTimings()
	for i := 0; i < 2; i++ {
		v.add("EXAMINE", "private@example.test", time.Now().Add(-time.Second))
	}
	for i := 0; i < 700; i++ {
		v.add("STATUS", fmt.Sprintf("private%d", i), time.Now())
	}
	data, err := json.Marshal(progressResponse(progress{Timings: v.rows}))
	if err != nil || strings.Contains(string(data), "private") || len(v.rows) != 512 || v.rows[0].Count != 2 || v.rows[0].MaxMs < 1000 || v.rows[0].TotalMs < 2000 || v.rows[0].Folder != "custom" {
		t.Fatal("unsafe or unbounded timings")
	}
}

type countedMerged struct {
	*fixture
	dateCalls     int
	snapshots     map[string]int
	resetOnRepeat bool
}

func (c *countedMerged) dates(ids []uint32) (map[uint32]int64, error) {
	c.dateCalls++
	return c.fixture.dates(ids)
}

func (c *countedMerged) snapshot(name string) (snapshot, error) {
	c.snapshots[name]++
	if c.resetOnRepeat && c.snapshots[name] > 1 {
		c.boxes[name].valid++
	}
	return c.fixture.snapshot(name)
}

func TestMergedReusesOnlyFullyLoadedSources(t *testing.T) {
	r, s, f := setup(t)
	if _, err := s.Exec("UPDATE folders SET local=? WHERE remote IN ('Filed','Junk')", r.Folder); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, f)
	f.fetches = nil
	c := &countedMerged{fixture: f}
	check := func() (progress, error) {
		t.Helper()
		c.snapshots = map[string]int{}
		var last progress
		err := s.synchronize(r, c, func(p progress) { last = p })
		return last, err
	}
	f.flagged = map[string]map[uint32]bool{"INBOX": {2: true}}
	last, err := check()
	if err != nil || last.Inbox == nil || last.Inbox.Count != 5 || last.Total != 6 || last.Loaded != 6 || len(c.fetches) != 0 || c.dateCalls != 0 {
		t.Fatalf("unmodified window: %v %+v", err, last)
	}
	for _, name := range []string{"INBOX", "Filed", "Junk"} {
		if c.snapshots[name] != 1 {
			t.Fatal(c.snapshots)
		}
	}
	if count(t, s, "SELECT count(*) FROM messages JOIN importance i ON message=id WHERE remote='INBOX' AND uid=2 AND marked") != 1 {
		t.Fatal("lost external flag change")
	}
	f.boxes["Filed"].data[11] = raw(11)
	last, err = check()
	if err != nil || last.Loaded != 7 || len(c.fetches) != 1 || c.fetches[0] != "Filed:11" || c.snapshots["Filed"] != 2 || c.snapshots["INBOX"] != 1 || c.dateCalls != 2 {
		t.Fatalf("wrong download: %v %v %v", err, c.fetches, c.snapshots)
	}
	f.boxes["INBOX"].data[15] = raw(15)
	c.resetOnRepeat = true
	if _, err = check(); err == nil || !strings.Contains(err.Error(), "UIDVALIDITY") || len(c.fetches) != 1 {
		t.Fatalf("generation change: %v %v", err, c.fetches)
	}
}

func TestBackgroundPollCommandDeadline(t *testing.T) {
	r := request{Action: "sync", Endpoint: endpoint{Host: "imap.gmail.com", Security: "TLS"}}
	if pollTimeout(r) != timeout {
		t.Fatal("manual sync deadline")
	}
	r.BackgroundPoll = true
	if pollTimeout(r) != 12*time.Second {
		t.Fatal("automatic sync deadline")
	}
	m := snapshotPeer(t, 1, "ok")
	m.Timeout = timeout
	m.pollLimit = pollTimeout(r)
	func() {
		defer m.limitPoll()()
		if m.Timeout != 12*time.Second {
			t.Fatal(m.Timeout)
		}
	}()
	if m.Timeout != timeout {
		t.Fatal("changed deadline for downloads and writes")
	}
	r.Action = "watchInbox"
	if pollTimeout(r) != timeout {
		t.Fatal("IDLE changed")
	}
	r.Action = "sync"
	r.Endpoint.Host = "imap.example.org"
	if pollTimeout(r) != timeout {
		t.Fatal("changed other providers")
	}
}

func TestGmailSmallMailboxCheckpoint(t *testing.T) {
	r, s, _ := setup(t)
	r.Endpoint = endpoint{Host: "imap.gmail.com", Security: "TLS"}
	c, _ := probeMailbox(t, 3, 0)
	for i := 0; i < 2; i++ {
		m, err := c.reconnect()
		if err != nil {
			t.Fatal(err)
		}
		m.compactFlags = true
		m.timings = newSyncTimings()
		r.timings = m.timings
		var last progress
		if err := s.synchronize(r, m, func(v progress) { last = v }); err != nil {
			t.Fatal(err)
		}
		m.finishSync()
		r.Checkpoints = last.Checkpoints
		if r.Checkpoints["INBOX"].Count != 3 {
			t.Fatal("missing small mailbox hint")
		}
		if i == 1 {
			for _, v := range m.timings.rows {
				if v.Folder == "inbox" && v.Command == "UID_SEARCH_ALL" {
					t.Fatal("repeated ALL on unchanged Gmail mailbox")
				}
			}
			if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND seen=1") != 1 {
				t.Fatal("missed external change")
			}
		} else if err := c.markSeen("INBOX", 1, []uint32{2}, true); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSlowBackgroundMetadataReconnectsOnce(t *testing.T) {
	_, s, _ := setup(t)
	m := snapshotPeer(t, 1, "hang")
	m.pollLimit = 80 * time.Millisecond
	n := 0
	m.reconnect = func() (*mailbox, error) {
		n++
		return snapshotPeer(t, 1, "ok"), nil
	}
	start := time.Now()
	got, err := s.syncSnapshot(m, "INBOX", checkpoint{}, func(progress) {})
	if err != nil || len(got.ids) != 1 || n != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("expected bounded read and one fresh session: %+v %d %v", got, n, err)
	}
}
