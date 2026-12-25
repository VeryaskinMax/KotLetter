package bridge

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDraftPreview(t *testing.T) {
	m := account(t, t.TempDir())
	data := []byte("First local attachment")
	part := uploadPart(t, m, "note.txt", data)
	open := func(token string) {
		t.Helper()
		stream, err := m.OpenDraftAttachment(token, part.Size)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		got, err := stream.ReadChunk(128)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("preview: %v, %v", got, err)
		}
	}
	reject := func(mailbox *Mailbox, token string, size int64) {
		t.Helper()
		if stream, err := mailbox.OpenDraftAttachment(token, size); err == nil {
			stream.Close()
			t.Fatal("opened invalid draft attachment")
		}
	}
	open(part.Token)
	reject(m, "../"+part.Token, part.Size)
	reject(m, part.Token, part.Size+1)
	reject(m, part.Token, -1)
	reject(m, part.Token, composeLimit+1)
	reject(account(t, t.TempDir()), part.Token, part.Size)

	// Forwarded messages can contain several names for identical bytes.
	dup := part.Token + ".1"
	dir, key, err := m.draftPartDirectory(dup, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := dir.WriteFile(key, data, 0600); err != nil {
		t.Fatal(err)
	}
	open(dup)
	full := filepath.Join(m.root, testProfile, part.Token)
	if err := os.WriteFile(full, make([]byte, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	reject(m, part.Token, part.Size)
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(m.root, testProfile+"-copy-1", key), full); err != nil {
		t.Fatal(err)
	}
	reject(m, part.Token, part.Size)
}
