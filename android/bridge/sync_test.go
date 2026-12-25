//go:build integration

package bridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run only over loopback, with a fresh CA trusted by this test process alone.
// No certificate or special trust path is compiled into the Android library.
func TestSyncIMAPS(t *testing.T) {
	// SetFallbackRoots is process-wide and can only be set once.
	if os.Getenv("KOTLETTER_IMAPS_CHILD") != "1" {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSyncIMAPS$", "-test.timeout=90s")
		child.Env = append(os.Environ(), "KOTLETTER_IMAPS_CHILD=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	dir := t.TempDir()
	bin, cert := filepath.Join(dir, "fixture"), filepath.Join(dir, "ca.pem")
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", bin, "../tests/imap_fixture.go")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	server := exec.CommandContext(ctx, bin, "-port", "0", "-ca", cert)
	out, err := server.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		server.Wait()
	}()
	ready, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var port int
	if _, err := fmt.Sscanf(ready, "READY 127.0.0.1:%d", &port); err != nil {
		t.Fatal(err)
	}

	const host, login, password = "127.0.0.1", "reader@example.test", "Fixture123"
	files := t.TempDir()
	m := account(t, files)
	_, err = CheckFolders(host, port, login, password)
	checkError(t, err, "tls")
	checkError(t, m.SyncInbox(host, port, login, password), "tls")
	assertProgress(t, m, 100, 0, -1, -1, false)
	ca, err := os.ReadFile(cert)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		t.Fatal("missing fixture CA")
	}
	x509.SetFallbackRoots(pool)
	_, err = CheckFolders(host, port, login, "wrong")
	checkError(t, err, "authentication")
	checkError(t, m.SyncInbox(host, port, login, "wrong"), "authentication")
	demoView(t, m, "", false, false, 0, 0)
	if more, err := m.SyncPreview(host, port, login, password); err != nil || more {
		t.Fatalf("small inbox preview: more=%v, err=%v", more, err)
	}
	assertProgress(t, m, 5, 3, 3, 3, true)
	items := demoView(t, m, "", false, false, 3, 2)
	if items[0].Sender != "Ольга Крылова" || items[0].Seen || !items[1].Flagged {
		t.Fatal("wrong message order or server flags")
	}
	m = account(t, files)
	raw, err := m.OpenMessage(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var opened []demoItem
	if err := json.Unmarshal(raw, &opened); err != nil || len(opened) != 1 ||
		opened[0].ID != items[0].ID || opened[0].Seen || !strings.Contains(opened[0].Body, "До встречи на набережной!") ||
		bytes.Contains(raw, []byte(`"HTML"`)) || bytes.Contains(raw, []byte(`"Files"`)) {
		t.Fatal("unexpected text reader result")
	}
	demoView(t, m, "", true, false, 2, 2)
	// The fixture refuses all flag updates. A queued write would fail this sync.
	if err := os.WriteFile(filepath.Join(dir, "new-mail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncInbox(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	after := demoView(t, m, "", false, false, 4, 3)
	if after[1].ID != items[0].ID || after[0].Subject != "Новое письмо" {
		t.Fatal("refresh changed a stored ID or missed new mail")
	}
	other, err := OpenAccount(files, "b642135a-134e-48fc-b455-ad50cb0713db")
	if err != nil {
		t.Fatal(err)
	}
	demoView(t, other, "", false, false, 0, 0)
	cache, err := os.ReadFile(filepath.Join(m.root, "mail", testProfile+".sqlite"))
	if err != nil || bytes.Contains(cache, []byte(password)) {
		t.Fatal("expected a mail database without the fixture's app password")
	}
	// Each marker affects the next connection only. Never reuse a profile
	// across these distinct server histories.
	large := account(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "large-mailbox"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if more, err := large.SyncPreview(host, port, login, password); err != nil || !more {
		t.Fatalf("large inbox preview: more=%v, err=%v", more, err)
	}
	preview := demoView(t, large, "", false, false, 5, 5)
	if preview[0].Subject != "Заказ 108" || preview[4].Subject != "Заказ 104" {
		t.Fatal("wrong first page")
	}
	if err := large.SyncInbox(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, large, 100, 95, 100, 108, true)
	full := demoView(t, large, "", false, false, 100, 100)
	if full[0].ID != preview[0].ID || full[99].Subject != "Заказ 9" {
		t.Fatal("full page did not extend the preview")
	}
	if err := large.SyncMore(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, large, 200, 8, 108, 108, true)
	extended := demoView(t, large, "", false, false, 108, 107)
	if extended[0].ID != preview[0].ID || extended[107].Subject != "Встреча в пятницу" {
		t.Fatal("the manual extension changed the first page or missed older mail")
	}
	if err := large.SyncInbox(host, port, login, password); err != nil {
		t.Fatal(err)
	}
	assertProgress(t, large, 100, 0, 108, 108, true)
	demoView(t, large, "", false, false, 108, 107)
	empty := account(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "empty-mailbox"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if more, err := empty.SyncPreview(host, port, login, password); err != nil || more {
		t.Fatalf("empty inbox preview: more=%v, err=%v", more, err)
	}
	assertProgress(t, empty, 5, 0, 0, 0, true)
	demoView(t, empty, "", false, false, 0, 0)
}

func TestParallelProfileCancellation(t *testing.T) {
	dir := t.TempDir()
	first := account(t, dir)
	same := account(t, dir)
	second, err := OpenAccount(dir, "5f175cde-788c-450d-b913-71e9bfc8b404")
	if err != nil {
		t.Fatal(err)
	}
	// Keep both TLS handshakes pending, with no external mail or credentials.
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	start := func(box *Mailbox) <-chan error {
		t.Helper()
		if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- box.SyncAll("127.0.0.1", port, "reader", "fixture") }()
		t.Cleanup(box.CancelSync)
		conn, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return done
	}
	stop := func(box *Mailbox, done <-chan error) {
		t.Helper()
		box.CancelSync()
		select {
		case err := <-done:
			checkError(t, err, "cancelled")
		case <-time.After(3 * time.Second):
			t.Fatal("profile did not stop")
		}
	}
	one, two := start(first), start(second)
	checkError(t, same.SyncAll("127.0.0.1", port, "reader", "fixture"), "busy")
	stop(first, one)
	if progressSnapshot(t, first).Running || !progressSnapshot(t, second).Running {
		t.Fatal("cancelling one profile affected the other")
	}
	stop(second, two)
}

func TestCancelSync(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	m := account(t, t.TempDir())
	port := listener.Addr().(*net.TCPAddr).Port
	run := func() error { return m.SyncInbox("127.0.0.1", port, "reader", "fixture") }
	for range 2 {
		// Hold the TLS handshake open until cancellation. The second pass
		// checks that the first command released its lock and socket.
		if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- run() }()
		defer m.CancelSync()
		conn, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		checkError(t, run(), "busy")
		if p := progressSnapshot(t, m); !p.Running || p.Success || p.Limit != 100 {
			t.Fatal("concurrent call replaced the active measurement")
		}
		m.CancelSync()
		select {
		case err := <-done:
			checkError(t, err, "cancelled")
		case <-time.After(3 * time.Second):
			t.Fatal("sync did not return after cancellation")
		}
		assertProgress(t, m, 100, 0, -1, -1, false)
		// Drain the TLS ClientHello and require EOF from the cancelled client.
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, conn); err != nil {
			t.Fatalf("waiting for cancelled socket to close: %v", err)
		}
	}
}
