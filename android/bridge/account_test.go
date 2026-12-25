package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testProfile = "0fc2a9be-caa6-40cb-acba-097ea23b55b8"

func account(t *testing.T, dir string) *Mailbox {
	t.Helper()
	m, err := OpenAccount(dir, testProfile)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func checkError(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || err.Error() != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestAccountsAreSeparateFromDemo(t *testing.T) {
	dir := t.TempDir()
	demo, err := OpenDemo(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkError(t, demo.SyncInbox("localhost", 993, "u", "p"), "invalid")
	m := account(t, dir)
	if m.root != filepath.Join(dir, "accounts", testProfile) {
		t.Fatal("wrong profile directory")
	}
	checkError(t, m.SetSeen(1, true), "stale")
	checkError(t, m.SetImportant(1, true), "stale")
	demoView(t, account(t, dir), "", false, false, 0, 0)
	demoView(t, demo, "", false, false, 12, 4)
}

func TestInvalidProfile(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", demoProfile, "../" + testProfile, strings.ToUpper(testProfile), "/tmp"} {
		_, err := OpenAccount(dir, name)
		checkError(t, err, "invalid")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "accounts")); err != nil {
		t.Fatal(err)
	}
	_, err := OpenAccount(dir, testProfile)
	checkError(t, err, "storage")
}

func TestInvalidConnection(t *testing.T) {
	m := account(t, t.TempDir())
	for _, host := range []string{"", "imap://invalid", "user@example.test", "host:993", "a..test", "x\r\ny"} {
		checkError(t, m.SyncInbox(host, 993, "u", "p"), "invalid")
	}
	for _, port := range []int{0, -1, 65536} {
		checkError(t, m.SyncInbox("localhost", port, "u", "p"), "invalid")
	}
	for _, field := range []string{"", "invalid\x00", "bad\r\nlogin"} {
		checkError(t, m.SyncInbox("localhost", 993, field, "p"), "invalid")
		checkError(t, m.SyncInbox("localhost", 993, "u", field), "invalid")
	}
}

func TestExistingAccountMenu(t *testing.T) {
	files := t.TempDir()
	m := account(t, files)
	for _, id := range []string{"../" + testProfile, demoProfile, ""} {
		_, err := ExistingAccount(files, id)
		checkError(t, err, "invalid")
	}
	id := "0fc2a9be-caa6-40cb-acba-097ea23b55b9"
	_, err := ExistingAccount(files, id)
	checkError(t, err, "storage")
	root := filepath.Join(files, "accounts", id)
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("menu created a missing account")
	}
	if err := os.Symlink(m.root, root); err != nil {
		t.Fatal(err)
	}
	_, err = ExistingAccount(files, id)
	checkError(t, err, "storage")
	opened, err := ExistingAccount(files, testProfile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = opened.Counters(); err != nil {
		t.Fatal(err)
	}
}

func TestLastLine(t *testing.T) {
	events := "{\"progress\":{}}\n{\"diagnostic\":{\"stage\":\"connect\"}}\n{\"result\":-9000000000000000001}\n"
	for i := 0; i <= len(events); i++ {
		var out lastLine
		out.Write([]byte(events[:i]))
		out.Write([]byte(events[i:]))
		result, err := out.result()
		if err != nil || string(result) != "-9000000000000000001" {
			t.Fatalf("split %d: %q, %v", i, result, err)
		}
	}
	for raw, code := range map[string]string{
		`{"diagnostic":{"reason":"authentication"},"error":"sensitive text"}`: "authentication",
		`{"diagnostic":{"reason":"tls"},"error":"sensitive text"}`:            "tls",
		`{"diagnostic":{"stage":"connect"},"error":"sensitive text"}`:         "network",
		`{"diagnostic":{"reason":"disk_full"},"error":"sensitive text"}`:      "storage",
		`{"diagnostic":{"reason":"timeout"},"error":"sensitive text"}`:        "timeout",
		`{"diagnostic":{"reason":"sensitive text"},"error":"sensitive text"}`: "sync",
		`{"progress":{}}`: "sync",
		`{"result":`:      "sync",
	} {
		_, err := lastLine(raw).result()
		checkError(t, err, code)
	}
}
