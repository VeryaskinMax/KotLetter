package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestMailUsageLocalCopiesAndFiles(t *testing.T) {
	m, db := summaryFixture(t)
	files := filepath.Dir(filepath.Dir(m.root))
	usage := func(want int64) int64 {
		t.Helper()
		raw, err := MailUsage(files, testProfile)
		var fields map[string]int64
		if err != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 2 || fields["messages"] != want {
			t.Fatalf("unexpected usage %q %v", raw, err)
		}
		return fields["bytes"]
	}
	if usage(0) <= 0 {
		t.Fatal("empty database still uses space")
	}
	if _, err := db.Exec(`INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
        VALUES(1,'INBOX',1,1,'t',1,'a','s',0,'{}'),(2,'Sent',1,1,'t',1,'a','s',1,'{}')`); err != nil {
		t.Fatal(err)
	}
	var want int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(filepath.Join(m.root, "mail", testProfile+".sqlite"+suffix))
		if err != nil {
			t.Fatal(err)
		}
		want += info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	if got := usage(2); got != want {
		t.Fatalf("database %d, want %d", got, want)
	}
	for _, name := range []string{testProfile, testProfile + "-copy-1"} {
		dir := filepath.Join(m.root, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{strings.Repeat("a", 64), ".staging"} {
			if err := os.WriteFile(filepath.Join(dir, key), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		part, err := os.Stat(filepath.Join(dir, strings.Repeat("a", 64)))
		if err != nil {
			t.Fatal(err)
		}
		want += part.Sys().(*syscall.Stat_t).Blocks * 512
	}
	if got := usage(2); got != want {
		t.Fatalf("including attachments %d, want %d", got, want)
	}
	if err := os.Symlink(files, filepath.Join(m.root, testProfile, strings.Repeat("b", 64))); err != nil {
		t.Fatal(err)
	}
	if usage(2) != -1 {
		t.Fatal("unsafe attachment must not result in a partial size")
	}
}

func TestMailUsageNeverPreparesMailbox(t *testing.T) {
	files := t.TempDir()
	for _, id := range []string{"../other", testProfile} {
		if _, err := MailUsage(files, id); err == nil {
			t.Fatal("nonexistent mailbox accepted")
		}
	}
	if items, err := os.ReadDir(files); err != nil || len(items) != 0 {
		t.Fatal("diagnostics must not initialize accounts")
	}
}
