package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var errAttachment = errors.New("attachment")

const (
	maxAttachmentSize  = 128 << 20 // Same ceiling as mailcore's explicit download.
	maxAttachmentChunk = 256 << 10
)

type storedPart struct{ Name, Key, Media string }

// The content key is shared by identical files. Instead of exposing a storage
// path, bind each token to a profile, message and position in its MIME list.
func (m *Mailbox) partToken(id int64, index int, key string) string {
	binding := fmt.Sprintf("%s:%d:%d:%s", filepath.Base(m.root), id, index, key)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(binding)))
}

// Files are written by mailcore under <account>/<profile>/<sha256>. Refuse
// links even if they point at another file inside this application's sandbox.
func (m *Mailbox) partDirectory() (*os.Root, error) {
	profile := filepath.Base(m.root)
	if !accountID.MatchString(profile) || !filepath.IsAbs(m.root) {
		return nil, errAttachment
	}
	for _, dir := range []string{filepath.Dir(m.root), m.root} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, errAttachment
		}
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return nil, errAttachment
	}
	defer root.Close()
	expected, err := root.Lstat(profile)
	if err != nil || !expected.IsDir() {
		return nil, errAttachment
	}
	dir, err := root.OpenRoot(profile)
	if err != nil {
		return nil, errAttachment
	}
	info, err := dir.Stat(".")
	if err != nil || !os.SameFile(expected, info) {
		dir.Close()
		return nil, errAttachment
	}
	return dir, nil
}

func partSize(dir *os.Root, key string) int64 {
	if dir == nil || len(key) != 2*sha256.Size {
		return -1
	}
	if _, err := hex.DecodeString(key); err != nil {
		return -1
	}
	info, err := dir.Lstat(key)
	if err != nil || !validPart(info) {
		return -1
	}
	return info.Size()
}

func validPart(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() <= maxAttachmentSize &&
		info.Sys().(*syscall.Stat_t).Nlink == 1
}

// Attachment holds only a verified file descriptor, never a network or SQLite
// connection. The Android caller closes it after streaming or cancellation.
type Attachment struct {
	mu        sync.Mutex
	file      *os.File
	remaining int64
}

// OpenAttachment rechecks membership in the selected, current IMAP generation.
// A token from a stale message or a different account cannot name another file.
func (m *Mailbox) OpenAttachment(id int64, token string) (*Attachment, error) {
	if len(token) != 2*sha256.Size {
		return nil, errAttachment
	}
	dir, err := m.partDirectory()
	if err != nil {
		return nil, errAttachment
	}
	defer dir.Close()
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, errAttachment
	}
	defer db.Close()
	var raw []byte
	err = db.QueryRow(`SELECT json_extract(m.content,'$.Files')
		FROM messages m JOIN folders f ON f.remote=m.remote AND f.valid=m.valid
		WHERE m.id=? AND f.present AND f.selected AND f.selectable`, id).Scan(&raw)
	var parts []storedPart
	if err != nil || json.Unmarshal(raw, &parts) != nil {
		return nil, errAttachment
	}
	for i, part := range parts {
		if m.partToken(id, i, part.Key) != token {
			continue
		}
		return openVerifiedPart(dir, part.Key, partSize(dir, part.Key))
	}
	return nil, errAttachment
}

// OpenDraftAttachment previews the local copy that will be sent. Forwards
// and new messages may not have an on-disk draft yet. The editor checks
// membership in its live file list before requesting a stream.
func (m *Mailbox) OpenDraftAttachment(token string, size int64) (*Attachment, error) {
	if size < 0 || size > composeLimit || !filepath.IsAbs(m.root) {
		return nil, errAttachment
	}
	for _, path := range []string{filepath.Dir(m.root), m.root} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return nil, errAttachment
		}
	}
	dir, key, err := m.draftPartDirectory(token, false)
	if err != nil {
		return nil, errAttachment
	}
	defer dir.Close()
	if partSize(dir, key) != size {
		return nil, errAttachment
	}
	return openVerifiedPart(dir, key, size)
}

func openVerifiedPart(dir *os.Root, key string, size int64) (*Attachment, error) {
	if size < 0 {
		return nil, errAttachment
	}
	f, err := dir.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errAttachment
	}
	info, err := f.Stat()
	if err != nil || !validPart(info) || info.Size() != size {
		f.Close()
		return nil, errAttachment
	}
	// Detect truncated/corrupted content before exporting any bytes.
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, size))
	if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != key {
		f.Close()
		return nil, errAttachment
	}
	return &Attachment{file: f, remaining: size}, nil
}

// ReadChunk returns at most 256 KiB per JNI call. A nil slice means EOF.
func (a *Attachment) ReadChunk(size int64) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file == nil || size <= 0 {
		return nil, errAttachment
	}
	if a.remaining == 0 {
		return nil, nil
	}
	buf := make([]byte, min(size, maxAttachmentChunk, a.remaining))
	n, err := io.ReadFull(a.file, buf)
	if err != nil {
		return nil, errAttachment
	}
	a.remaining -= int64(n)
	return buf, nil
}

// Close is safe to call more than once, including from a cancelled WebView.
func (a *Attachment) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file != nil {
		a.file.Close()
		a.file = nil
	}
}
