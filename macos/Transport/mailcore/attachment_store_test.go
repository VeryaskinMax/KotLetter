package mailcore

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRoot(t testing.TB, path string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func testIdentity(t testing.TB, path string) *attachmentIdentity {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	id := identityOf(info)
	return &id
}

func TestRejectUnverifiedAttachments(t *testing.T) {
	r, s, _ := setup(t)
	s.Close()
	old := filepath.Join(t.TempDir(), "unplugged")
	// Stay under the temporary parent, including when an assertion fails.
	if err := os.Rename(r.Attachments, old); err != nil {
		t.Fatal(err)
	}
	r.Action = "folderState"
	stale := r.AttachmentRoot
	r.AttachmentRoot = nil
	if _, err := run(r, nil); err != nil {
		t.Fatal("offline database", err)
	}
	if _, err := os.Stat(r.Attachments); !os.IsNotExist(err) {
		t.Fatal("created a replacement")
	}
	if err := os.Mkdir(r.Attachments, 0700); err != nil {
		t.Fatal(err)
	}
	for _, proof := range []*attachmentIdentity{nil, stale} {
		r.AttachmentRoot = proof
		for _, action := range []string{"sync", "restore", "send", "sendMailing", "syncDrafts", "cleanDiscardedFiles", "resolvePendingSent", "removeFolders"} {
			r.Action = action
			if bad, err := openStore(r); err != attachmentUnavailable {
				if bad != nil {
					bad.Close()
				}
				t.Fatalf("unverified %s accepted: %v", action, err)
			}
		}
	}
	if entries, err := os.ReadDir(r.Attachments); err != nil || len(entries) != 0 {
		t.Fatal("wrote to other store", err)
	}
}

func TestAttachmentDirectoryHeldAcrossSwap(t *testing.T) {
	r, s, _ := setup(t)
	key := strings.Repeat("c", 64)
	path := filepath.Join(s.dir, key)
	if err := s.files.WriteFile(key, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("INSERT INTO discarded_files VALUES(?)", key); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	held := filepath.Join(other, "original")
	if err := os.Rename(r.Attachments, held); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanDiscardedFiles(r); err != attachmentUnavailable {
		t.Fatal("cleared a stale queue", err)
	}
	if count(t, s, "SELECT count(*) FROM discarded_files") != 1 {
		t.Fatal("lost cleanup")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "sentinel" {
		t.Fatal("wrong attachment removed", err)
	}
	if _, err := saveFile(s.files, "file.txt", strings.NewReader("only on A")); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(s.dir); err != nil || len(entries) != 1 {
		t.Fatal("redirected write", err)
	}
}

func TestManagedDraftAttachmentIsBound(t *testing.T) {
	r, s, _ := setup(t)
	key := strings.Repeat("b", 64)
	sibling := filepath.Join(r.Attachments, "sibling")
	if err := os.Mkdir(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sibling, key)
	if err := os.WriteFile(path, []byte("forward"), 0600); err != nil {
		t.Fatal(err)
	}
	d := draft{Paths: []string{path}, Filenames: map[string]string{path: "photo.jpg"}}
	file, err := s.draftOpener(d)(path)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	// Both draft formats must read the new copy even when the old file
	// still exists. A missing verified copy must not fall back to that file.
	old := filepath.Join(t.TempDir(), "sibling", key)
	if err := os.Mkdir(filepath.Dir(old), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("obsolete"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{old, "sibling/" + key} {
		body := draft{Paths: []string{ref}, Filenames: map[string]string{ref: "photo.jpg"}}
		f, err := s.draftOpener(body)(ref)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(data) != "forward" {
			t.Fatal("wrong copy", err)
		}
	}
	r.Action = "createMailing"
	r.AttachmentRoot = nil
	local, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if _, err := local.draftOpener(d)(path); err == nil {
		t.Fatal("unverified forward")
	}
	if err := os.Rename(sibling, filepath.Join(r.Attachments, "different")); err != nil {
		t.Fatal(err)
	}
	if fallback, err := s.draftOpener(draft{Filenames: map[string]string{old: "photo.jpg"}})(old); err == nil {
		fallback.Close()
		t.Fatal("reopened old attachment")
	}
	if err := os.Symlink("different", sibling); err != nil {
		t.Fatal(err)
	}
	if _, err := s.draftOpener(d)(path); err == nil {
		t.Fatal("linked profile accepted")
	}
}
