package bridge

import (
	"testing"
	"time"
)

func TestWatchYandexReconnectPolicy(t *testing.T) {
	failure := idleFailure{Stage: "idle", Phase: "listening", Reason: "disconnected", Transport: "eof"}
	for _, transport := range []string{"eof", "reset", "truncated"} {
		d := failure
		d.Transport = transport
		if d.retryDelay(0, 4*time.Second) != 0 ||
			d.retryDelay(0, 5*time.Second) != 2*time.Second ||
			d.retryDelay(1, 30*time.Second) != time.Second ||
			d.retryDelay(2, time.Minute) != 0 {
			t.Fatal("wrong reconnect budget", transport)
		}
	}
	for _, change := range []func(*idleFailure){
		func(d *idleFailure) { d.Status = "BYE" },
		func(d *idleFailure) { d.Status = "NO" },
		func(d *idleFailure) { d.Reason = "authentication" },
		func(d *idleFailure) { d.Reason = "limit" },
		func(d *idleFailure) { d.Reason = "tls" },
		func(d *idleFailure) { d.Stage = "login" },
		func(d *idleFailure) { d.Phase = "handshake" },
		func(d *idleFailure) { d.Transport = "timeout" },
	} {
		d := failure
		change(&d)
		if d.retryDelay(0, time.Minute) != 0 {
			t.Fatal("unsafe retry", d)
		}
	}
}

func TestWatchCursor(t *testing.T) {
	m := account(t, t.TempDir())
	// UIDNEXT can be far ahead even when the mailbox is empty.
	m.observeProgress([]byte(`{"progress":{"Loaded":0,"Inbox":{"Valid":1,"Count":0,"Next":1024}}}`))
	m.stats.Success = true
	w := m.NewWatch()
	defer w.Cancel()
	if w.cursor == nil || *w.cursor != (watchCursor{1, 1024, 0}) {
		t.Fatalf("wrong IDLE baseline: %+v", w.cursor)
	}
	m.stats.Running = true
	assertNoCursor(t, m)
	m.stats.Running, m.stats.Success = false, false
	assertNoCursor(t, m)
	m.stats.Success = true
	m.observeProgress([]byte(`{"progress":{"Counted":true,"Loaded":1,"Total":3}}`))
	assertNoCursor(t, m)
	if w.cursor.Next != 1024 {
		t.Fatal("another transfer changed the active watch")
	}
}

func assertNoCursor(t *testing.T, m *Mailbox) {
	t.Helper()
	w := m.NewWatch()
	defer w.Cancel()
	if w.cursor != nil {
		t.Fatal("incomplete sync supplied an IDLE baseline")
	}
	if changed, err := w.AwaitChange("127.0.0.1", 1, "test", "test"); changed || err != nil {
		t.Fatal("expected polling without network access", changed, err)
	}
}

func TestWatchCancelBeforeStart(t *testing.T) {
	w := account(t, t.TempDir()).NewWatch()
	w.Cancel()
	w.Cancel()
	_, err := w.AwaitChange("127.0.0.1", 1, "test", "test")
	checkError(t, err, "cancelled")
	_, err = w.AwaitChange("127.0.0.1", 1, "test", "test")
	checkError(t, err, "invalid")
}
