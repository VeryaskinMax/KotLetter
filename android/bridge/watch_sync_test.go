//go:build integration

package bridge

import (
	"bufio"
	"crypto/x509"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchIMAPS(t *testing.T) {
	// Trust the synthetic IMAPS server only in the child test process.
	if os.Getenv("KOTLETTER_WATCH_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWatchIMAPS$", "-test.timeout=60s")
		child.Env = append(os.Environ(), "KOTLETTER_WATCH_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	dir := t.TempDir()
	bin, ca := filepath.Join(dir, "fixture"), filepath.Join(dir, "ca.pem")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", bin, "../tests/imap_fixture.go")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	server := exec.CommandContext(t.Context(), bin, "-ca", ca, "-port", "0", "-idle")
	server.Stderr = os.Stderr
	out, err := server.StdoutPipe()
	moveOK(t, err)
	moveOK(t, server.Start())
	defer func() { server.Process.Kill(); server.Wait() }()
	lines := bufio.NewScanner(out)
	var port int
	if !lines.Scan() {
		t.Fatal("fixture failed to start")
	}
	_, err = fmt.Sscanf(lines.Text(), "READY 127.0.0.1:%d", &port)
	moveOK(t, err)
	waitFor := func(event string) {
		t.Helper()
		for lines.Scan() {
			if lines.Text() == event {
				return
			}
		}
		t.Fatal("missing fixture event:", event)
	}
	trigger := func(file string) { moveOK(t, os.WriteFile(filepath.Join(dir, file), nil, 0600)) }
	pem, err := os.ReadFile(ca)
	moveOK(t, err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("invalid fixture certificate")
	}
	x509.SetFallbackRoots(roots)
	const host, user, password = "127.0.0.1", "reader@example.test", "Fixture123"
	m := account(t, t.TempDir())
	syncAll := func() { moveOK(t, m.SyncAll(host, port, user, password)) }
	type result struct {
		changed bool
		err     error
	}
	watchAs := func(yandex bool, action func(*InboxWatch)) result {
		t.Helper()
		w := m.NewWatch()
		defer w.Cancel()
		done := make(chan result, 1)
		go func() {
			changed, err := w.awaitChange(host, port, user, password, yandex)
			done <- result{changed, err}
		}()
		if action != nil {
			waitFor("IDLE_READY true")
			select {
			case got := <-done:
				t.Fatal("unexpected idle wakeup before delivery", got)
			case <-time.After(100 * time.Millisecond):
			}
			action(w)
		}
		select {
		case got := <-done:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not finish")
			return result{}
		}
	}
	watch := func(action func(*InboxWatch)) result { return watchAs(false, action) }

	syncAll()
	demoView(t, m, "", false, false, 3, 2)
	arrivalCheck(t, m, 0, 0, 1, 3)
	// The host under test is always loopback. Only the retry policy changes.
	trigger("drop-idle")
	var dropped time.Time
	got := watchAs(true, func(w *InboxWatch) {
		waitFor("IDLE_DROPPED")
		dropped = time.Now()
		trigger("new-mail")
		waitFor("DELIVERY " + user + " 1")
	})
	if !got.changed || got.err != nil {
		t.Fatal("missed delivery during reconnect", got)
	}
	t.Logf("delivery detected %s after disconnection, before any full sync", time.Since(dropped))
	waitFor("IDLE_READY true")
	// IDLE itself never writes the cache or alters server flags.
	demoView(t, m, "", false, false, 3, 2)
	syncAll()
	demoView(t, m, "", false, false, 4, 3)
	arrivalCheck(t, m, 1, 3, 1, 4, 4)
	arrivalCheck(t, m, 1, 4, 1, 4)
	// With the same mailbox contents, resume waiting instead of waking a
	// full sync. The original watch must still be able to cancel the socket.
	trigger("drop-idle")
	got = watchAs(true, func(w *InboxWatch) {
		waitFor("IDLE_DROPPED")
		dropped = time.Now()
		waitFor("IDLE_READY true")
		t.Logf("listening restored after %s without a sync", time.Since(dropped))
		w.Cancel()
	})
	checkError(t, got.err, "cancelled")
	if got.changed {
		t.Fatal("cancellation signaled a delivery")
	}
	got = watch(func(*InboxWatch) { trigger("new-mail-2") })
	if !got.changed || got.err != nil {
		t.Fatal("missed idle delivery", got)
	}
	syncAll()
	demoView(t, m, "", false, false, 5, 4)
	arrivalCheck(t, m, 1, 4, 1, 5, 5)
	// Foreground cancellation (including the normal poll deadline) must
	// interrupt the reconnect delay, not wait another two seconds.
	trigger("drop-idle")
	got = watchAs(true, func(w *InboxWatch) {
		waitFor("IDLE_DROPPED")
		time.Sleep(100 * time.Millisecond)
		dropped = time.Now()
		w.Cancel()
	})
	checkError(t, got.err, "cancelled")
	if got.changed || time.Since(dropped) > time.Second {
		t.Fatal("cancellation blocked or signaled mail")
	}
	_, err = m.NewWatch().AwaitChange(host, port, user, "wrong")
	checkError(t, err, "authentication")
	trigger("no-idle")
	if got := watch(nil); got.changed || got.err != nil {
		t.Fatal("expected periodic fallback", got)
	}
}
