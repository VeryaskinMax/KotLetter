package mailcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readRequest(t *testing.T, r request) Command {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return ReadCommand(bytes.NewReader(data))
}

func TestCommandProtocol(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		cancelable  bool
	}{
		{"", `{"error":"Неверный запрос."}`, false},
		{`{"action":42}`, `{"error":"Неверный запрос."}`, false},
		{`{"action":"watchInbox"}`, `{"result":false}`, true},
		{`{"action":"watchInbox"} {"action":"send"}`, `{"result":false}`, true},
	} {
		cmd := ReadCommand(strings.NewReader(tc.input))
		var out bytes.Buffer
		err := cmd.Execute(t.Context(), &out)
		if err != nil || out.String() != tc.want+"\n" || cmd.Interruptible() != tc.cancelable {
			t.Errorf("input %q: output %q, err %v", tc.input, out.String(), err)
		}
	}
	for _, action := range []string{"send", "sendMailing", "smtp", "purge", "removeFolders"} {
		if readRequest(t, request{Action: action}).Interruptible() {
			t.Errorf("%s must report its actual outcome", action)
		}
	}
}

func TestCommandCancelBeforeStart(t *testing.T) {
	r := request{Root: t.TempDir(), Attachments: t.TempDir(), Action: "confirm", Profile: "one"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	err := readRequest(t, r).Execute(ctx, &out)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
	if _, err := os.Stat(filepath.Join(r.Root, "mail")); !os.IsNotExist(err) {
		t.Fatal("canceled command opened storage", err)
	}
}

func TestCommandCancelIsolated(t *testing.T) {
	root, files := t.TempDir(), t.TempDir()
	type pending struct {
		req    request
		cancel context.CancelFunc
		done   chan error
		out    bytes.Buffer
	}
	var jobs []*pending
	for _, action := range []string{"sync", "watchInbox", "serverFolderCounts"} {
		listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		r := request{Action: action, Profile: action, Root: root, Attachments: files,
			AttachmentRoot: testIdentity(t, files), Inbox: &inboxCursor{Valid: 1},
			Endpoint: endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "STARTTLS"}}
		cmd := readRequest(t, r)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		job := &pending{req: r, cancel: cancel, done: make(chan error, 1)}
		go func() { job.done <- cmd.Execute(ctx, &job.out) }()
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close() // Keep the reader blocked on the IMAP greeting.
		jobs = append(jobs, job)
	}
	for i, job := range jobs {
		if job.req.Action == "sync" {
			if unlock, err := lock(job.req); err == nil {
				unlock()
				t.Fatal("sync did not take the profile lock")
			}
		}
		job.cancel()
		select {
		case err := <-job.done:
			if !errors.Is(err, context.Canceled) || job.out.Len() != 0 {
				t.Fatal(job.req.Action, err, job.out.String())
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cancellation stalled", job.req.Action)
		}
		if job.req.Action == "sync" {
			unlock, err := lock(job.req)
			if err != nil {
				t.Fatal("profile still locked", err)
			}
			unlock()
		}
		for _, other := range jobs[i+1:] {
			select {
			case err := <-other.done:
				t.Fatal("another command stopped", other.req.Action, err)
			default:
			}
		}
	}
}

type stopOnProgress struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (w *stopOnProgress) Write(p []byte) (int, error) {
	w.cancel()
	return w.buf.Write(p)
}

func TestCommandCancelDuringLoginRetry(t *testing.T) {
	r, _, _ := setup(t)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	r.Action, r.MeasureSync = "sync", true
	r.Endpoint = endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "STARTTLS"}
	go func() {
		if conn, err := listener.Accept(); err == nil {
			conn.Close() // Lose the connection before the greeting.
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	out := &stopOnProgress{cancel: cancel}
	start := time.Now()
	err = readRequest(t, r).Execute(ctx, out)
	if !errors.Is(err, context.Canceled) || time.Since(start) >= 4*time.Second {
		t.Fatal("did not interrupt the five-second retry delay", err)
	}
	var event struct {
		Progress   *progress
		Diagnostic *syncDiagnostic
	}
	// The first retry is reported immediately. Cancellation must suppress
	// further events, including deferred timing data and the final envelope.
	if err := json.Unmarshal(out.buf.Bytes(), &event); err != nil || event.Progress == nil ||
		event.Progress.Status == "" || event.Diagnostic == nil || event.Diagnostic.Attempt != 1 {
		t.Fatal(err, out.buf.String())
	}
}

func TestCancelFetchAndResume(t *testing.T) {
	r, s, base := setup(t)
	c := &interruptedFetch{fixture: base, failures: map[uint32]int{4: 1}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.ctx = ctx
	err := s.synchronize(r, c, func(p progress) {
		if p.Diagnostic != nil {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || c.resumes != 0 || count(t, s, "SELECT count(*) FROM messages") != 1 {
		t.Fatal("canceled FETCH must preserve the first message without retrying", err, c.resumes)
	}
	s.Close()
	r.ctx = nil
	reopened, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	syncOK(t, r, reopened, base)
	if len(base.fetches) != 6 || count(t, reopened, "SELECT count(*) FROM messages") != 6 {
		t.Fatal("duplicate or missing messages", base.fetches)
	}
}

func TestCommandDiagnostics(t *testing.T) {
	r, _, _ := setup(t)
	r.Action, r.MeasureSync = "sync", true
	r.Endpoint = endpoint{Host: "invalid@private.example", Port: 993, Security: "TLS"}
	r.Secret = credential{Login: "private-user", Password: "private-password"}
	var out bytes.Buffer
	if err := readRequest(t, r).Execute(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Error      string
		Diagnostic *syncDiagnostic
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil || response.Error == "" || response.Diagnostic == nil ||
		response.Diagnostic.Command != "CONNECT" || strings.Contains(out.String(), "private") {
		t.Fatal("unexpected diagnostic", err, out.String())
	}
}

func TestCommandWriteError(t *testing.T) {
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	err := ReadCommand(strings.NewReader(`{"action":"watchInbox"}`)).Execute(t.Context(), w)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}
