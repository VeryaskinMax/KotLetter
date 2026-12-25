package bridge

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestFetchInterruption(t *testing.T) {
	m := &Mailbox{}
	for _, reason := range []string{"session", "disconnected", "connection", "timeout"} {
		m.observeProgress([]byte(`{"diagnostic":{"stage":"fetch","reason":"` + reason + `"}}`))
		if !progressSnapshot(t, m).Interrupted {
			t.Fatal(reason)
		}
	}
	for _, msg := range []string{
		`{"stage":"connect","reason":"session"}`,
		`{"stage":"fetch","reason":"tls"}`,
		`{"stage":"fetch","reason":"authentication"}`,
		`{"stage":"fetch","reason":"disk_full"}`,
		`{"stage":"move","reason":"timeout"}`,
	} {
		m.observeProgress([]byte(`{"diagnostic":` + msg + `}`))
		if progressSnapshot(t, m).Interrupted {
			t.Fatal(msg)
		}
	}
}

func TestImportResumePoint(t *testing.T) {
	m, db := summaryFixture(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE folders SET valid=42;
		INSERT OR IGNORE INTO initial_import VALUES(1);
		INSERT INTO inventory VALUES('INBOX',3,0);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-1,'INBOX',42,3,'t',1,'a','s',1,'{}')`)
	check := func(before inboxSummary, total int64, want bool) {
		t.Helper()
		if p, ok := m.resumePoint(before, total); ok != want || ok && p.Loaded != 1 {
			t.Fatalf("resume %v, loaded %d", ok, p.Loaded)
		}
	}
	start := inboxSummary{}
	check(start, 3, true)
	check(inboxSummary{Loaded: 1}, 3, false)
	check(inboxSummary{PendingMoves: 1}, 3, false)
	check(inboxSummary{PendingFlags: 1}, 3, false)
	check(start, -1, false)
	check(start, 1, false)
	exec("INSERT INTO skipped_fetch VALUES('INBOX',42,1,1)")
	check(start, 2, false)
	exec("UPDATE messages SET pending='Trash'")
	check(start, 3, false)
	exec("UPDATE messages SET pending=''; INSERT INTO importance VALUES(-1,1,1)")
	check(start, 3, false)
	exec("DELETE FROM importance; CREATE TABLE IF NOT EXISTS sent_queue(seq INTEGER PRIMARY KEY,mid TEXT,wire BLOB,stage INTEGER); INSERT INTO sent_queue(mid,wire,stage) VALUES('test',x'00',1)")
	check(start, 3, false)
	exec("DELETE FROM sent_queue")
	check(start, 3, true)
	exec("DELETE FROM initial_import")
	check(start, 3, false)
}

func TestImportWaitAndCancel(t *testing.T) {
	m := &Mailbox{stats: syncProgress{Limit: fullInbox, Interrupted: true, Processed: 10, previous: 10, Diagnostic: "fetch / session"}}
	if !m.waitForImport(t.Context(), inboxSummary{Loaded: 12}, 0) {
		t.Fatal("ready")
	}
	m.observeProgress([]byte(`{"progress":{"Loaded":23,"Processed":11}}`))
	if p := progressSnapshot(t, m); p.Interrupted || p.Reconnecting || p.Diagnostic != "" || p.Processed != 21 {
		t.Fatal(p)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.cancel = cancel
	done := make(chan bool, 1)
	go func() { done <- m.waitForImport(ctx, inboxSummary{Loaded: 27}, time.Minute) }()
	until := time.Now().Add(2 * time.Second)
	for !progressSnapshot(t, m).Reconnecting {
		if time.Now().After(until) {
			t.Fatal("not waiting")
		}
		time.Sleep(time.Millisecond)
	}
	m.CancelSync()
	select {
	case ok := <-done:
		if ok || progressSnapshot(t, m).Reconnecting || progressSnapshot(t, m).Loaded != 27 {
			t.Fatal("cancel ignored")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pause blocked")
	}
}

func progressSnapshot(t *testing.T, m *Mailbox) syncProgress {
	t.Helper()
	var p syncProgress
	if err := json.Unmarshal(m.Progress(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertProgress(t *testing.T, m *Mailbox, limit, processed, loaded, server int, success bool) {
	t.Helper()
	p := progressSnapshot(t, m)
	if p.Running || p.Success != success || p.Limit != limit || p.Processed != processed ||
		p.Loaded != loaded || p.Server != server || p.ElapsedMs < p.DownloadMs || p.DownloadMs < 0 {
		t.Fatalf("unexpected sync progress: %s", m.Progress())
	}
}

func TestSyncDiagnosticOnlyIncludesClassifiedCodes(t *testing.T) {
	m := &Mailbox{}
	m.observeProgress([]byte(`{"error":"server text","diagnostic":{"stage":"fetch","command":"UID FETCH","reason":"session","code":"EXPIRED","folder":"sensitive","status":"private","transport":"eof","closure":"server text"}}`))
	if got := progressSnapshot(t, m).Diagnostic; got != "fetch / UID FETCH / session / EXPIRED / eof" {
		t.Fatalf("unexpected diagnostic: %q", got)
	}
	checkError(t, syncError("fetch", "UID FETCH", "session"), "network")
}

func TestProgressEvents(t *testing.T) {
	events := `{"progress":{"Loaded":100,"Processed":0}}
{"progress":{"Loaded":101,"Processed":1,"Inbox":{"Count":550}}}
{"diagnostic":{"reason":"ответ сервера"},"progress":{"Status":"retry","Loaded":0,"Processed":0}}
{"progress":{"Loaded":110,"Processed":10,"Inbox":{"Count":550}}}
{"progress":{"Loaded":110,"Processed":10,"Counted":true,"Total":548,"Skipped":2,"Inbox":{"Count":550}}}
{"progress":{"Timings":[{"command":"DOWNLOAD","totalMs":18},{"command":"DIAL","totalMs":41},{"command":"DOWNLOAD","totalMs":30}],"Loaded":0,"Processed":0}}
{"error":"server details"}
`
	// Exercise arbitrary stream fragmentation, including splits inside UTF-8
	// or an envelope and multiple envelopes within a single write.
	for _, size := range []int{1, 3, 31, len(events)} {
		m := &Mailbox{stats: syncProgress{Limit: 200, ElapsedMs: 99}}
		out := commandOutput{onLine: m.observeProgress}
		for b := []byte(events); len(b) > 0; {
			n, err := out.Write(b[:min(len(b), size)])
			if err != nil {
				t.Fatal(err)
			}
			b = b[n:]
		}
		if _, err := out.result(); err == nil {
			t.Fatal("expected final error after progress")
		}
		const want = `{"running":false,"success":false,"processed":10,"loaded":110,"server":550,"elapsedMs":99,"downloadMs":48,"limit":200}`
		if got := string(m.Progress()); got != want {
			t.Fatalf("unexpected progress %s", got)
		}
	}
}

func TestProgressRetry(t *testing.T) {
	m := &Mailbox{}
	assertProgress(t, m, 0, 0, -1, -1, false)
	m.stats = syncProgress{Running: true, Limit: 100, start: time.Now().Add(-time.Second)}
	m.observeProgress([]byte(`{"progress":{"Loaded":1,"Processed":1,"Inbox":{"Count":5}}}`))
	m.observeProgress([]byte(`{"progress":{"Loaded":1,"Processed":0}}`))
	m.observeProgress([]byte(`{"progress":{"Loaded":5,"Processed":4,"Inbox":{"Count":5}}}`))
	if p := progressSnapshot(t, m); !p.Running || p.Success || p.Processed != 5 || p.ElapsedMs < 1000 {
		t.Fatalf("lost retry or elapsed time: %s", m.Progress())
	}
}
