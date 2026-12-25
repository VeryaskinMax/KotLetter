package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Run the real worker, including its process-wide settings and EOF exit,
// in a child of the test binary. Keep the test runner's output off stdout.
func TestCLIHelper(t *testing.T) {
	if os.Getenv("KOTLETTER_TEST_CLI") == "1" {
		main()
		os.Exit(0)
	}
}

func runCLI(t *testing.T, request string, stalled *net.TCPListener) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestCLIHelper$")
	cmd.Env = append(os.Environ(), "KOTLETTER_TEST_CLI=1")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	if _, err := io.WriteString(input, request+"\n"); err != nil {
		t.Fatal(err)
	}
	// Swift keeps stdin open until the worker replies, unless the app quits.
	if stalled != nil {
		deadline, _ := ctx.Deadline()
		if err := stalled.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		conn, err := stalled.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close() // Never send the IMAP greeting.
		if err := input.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("worker failed: %v, stdout %q", err, output.String())
	}
	return output.String()
}

func TestCLIResponseWithOpenInput(t *testing.T) {
	if got := runCLI(t, `{"action":"watchInbox"}`, nil); got != "{\"result\":false}\n" {
		t.Fatalf("unexpected result %q", got)
	}
	if got := runCLI(t, `{"action":}`, nil); got != "{\"error\":\"Неверный запрос.\"}\n" {
		t.Fatalf("unexpected error %q", got)
	}
}

func TestCLIExitsOnEOF(t *testing.T) {
	for _, action := range []string{"sync", "watchInbox", "watchVisible", "serverFolderCounts"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			req := map[string]any{
				"action": action, "inbox": map[string]int{"valid": 1},
				"endpoint": map[string]any{"host": "127.0.0.1", "port": listener.Addr().(*net.TCPAddr).Port, "security": "STARTTLS"},
			}
			if action == "watchVisible" {
				root := t.TempDir()
				if err := os.Mkdir(filepath.Join(root, "mail"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "mail", "fixture.sqlite"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				req["root"], req["profile"] = root, "fixture"
			}
			if action == "sync" {
				path := t.TempDir()
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				stat := info.Sys().(*syscall.Stat_t)
				req["root"], req["profile"], req["attachments"] = t.TempDir(), "fixture", path
				req["attachmentRoot"] = map[string]any{"device": stat.Dev, "inode": stat.Ino}
			}
			data, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if got := runCLI(t, string(data), listener); got != "" {
				t.Fatalf("unexpected output after EOF %q", got)
			}
		})
	}
}
