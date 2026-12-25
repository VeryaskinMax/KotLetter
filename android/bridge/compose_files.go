package bridge

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const (
	composeLimit    = 20 << 20
	composeMaxFiles = 64
)

// Upload accepts chunks from the Android document picker, not file paths.
// Only Finish makes a complete object available to the outgoing message.
type Upload struct {
	box        *Mailbox
	mu         sync.Mutex
	dir        *os.Root
	file       *os.File
	digest     hash.Hash
	name, temp string
	size       int64
}

func (m *Mailbox) BeginUpload(name string) (*Upload, error) {
	profile := filepath.Base(m.root)
	if !accountID.MatchString(profile) || !filepath.IsAbs(m.root) {
		return nil, errAttachment
	}
	for _, dir := range []string{filepath.Dir(m.root), m.root} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, errAttachment
		}
	}
	if err := os.Mkdir(filepath.Join(m.root, profile), 0700); err != nil && !os.IsExist(err) {
		return nil, errAttachment
	}
	dir, err := m.partDirectory()
	if err != nil {
		return nil, errAttachment
	}
	temp := ".upload-" + rand.Text()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		dir.Close()
		return nil, errAttachment
	}
	return &Upload{box: m, dir: dir, file: f, temp: temp, digest: sha256.New(), name: displayFilename(name)}, nil
}

// WriteChunk invalidates the upload on any failure instead of allowing a
// truncated attachment to be sent if a provider misreports a document size.
func (u *Upload) WriteChunk(data []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.file == nil {
		return errAttachment
	}
	if len(data) > maxAttachmentChunk || u.size+int64(len(data)) > composeLimit {
		u.abort()
		return errOversize
	}
	if _, err := u.file.Write(data); err != nil {
		u.abort()
		return errAttachment
	}
	u.digest.Write(data)
	u.size += int64(len(data))
	return nil
}

func (u *Upload) Finish() ([]byte, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.file == nil {
		return nil, errAttachment
	}
	defer u.abort()
	if err := u.file.Sync(); err != nil {
		return nil, errAttachment
	}
	if err := u.file.Close(); err != nil {
		return nil, errAttachment
	}
	u.file = nil
	key := hex.EncodeToString(u.digest.Sum(nil))
	// This is the same content-addressed namespace as received parts. Never
	// overwrite an unrelated existing entry, even if it has the expected size.
	if _, err := u.dir.Lstat(key); os.IsNotExist(err) {
		if u.box.trackImport(key) != nil || u.dir.Rename(u.temp, key) != nil {
			return nil, errAttachment
		}
		u.temp = ""
	} else if err != nil || verifyPart(u.dir, key, u.size, io.Discard) != nil {
		return nil, errAttachment
	}
	return json.Marshal(draftPart{Token: key, Name: u.name, Size: u.size})
}

func (u *Upload) Close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.abort()
}
func (u *Upload) abort() {
	if u.file != nil {
		u.file.Close()
		u.file = nil
	}
	if u.dir != nil {
		if u.temp != "" {
			u.dir.Remove(u.temp)
		}
		u.dir.Close()
		u.dir = nil
	}
}

func verifyPart(dir *os.Root, key string, size int64, dst io.Writer) error {
	// Validate before using a token as a path. Reject symlinks, hard links,
	// directories and special files, including replacements during an edit.
	if size < 0 || partSize(dir, key) != size {
		return errAttachment
	}
	file, err := dir.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return errAttachment
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !validPart(info) || info.Size() != size {
		return errAttachment
	}
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(digest, dst), io.LimitReader(file, size+1))
	if err != nil || n != size || hex.EncodeToString(digest.Sum(nil)) != key {
		return errAttachment
	}
	return nil
}

func (m *Mailbox) draftPath(token string) (string, error) {
	profile := filepath.Base(m.root)
	key, suffix, copy := strings.Cut(token, ".")
	if !accountID.MatchString(profile) || len(key) != sha256.Size*2 || key != strings.ToLower(key) {
		return "", errAttachment
	}
	if _, err := hex.DecodeString(key); err != nil {
		return "", errAttachment
	}
	if copy {
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 1 || n >= composeMaxFiles || strconv.Itoa(n) != suffix {
			return "", errAttachment
		}
		profile += "-copy-" + suffix
	}
	return profile + "/" + key, nil
}

func (m *Mailbox) draftPartDirectory(token string, create bool) (*os.Root, string, error) {
	path, err := m.draftPath(token)
	if err != nil {
		return nil, "", err
	}
	dir, key, _ := strings.Cut(path, "/")
	if dir == filepath.Base(m.root) {
		base, err := m.partDirectory()
		return base, key, err
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return nil, "", errAttachment
	}
	defer root.Close()
	if create {
		if err := root.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return nil, "", errAttachment
		}
	}
	entry, err := root.Lstat(dir)
	if err != nil || !entry.IsDir() {
		return nil, "", errAttachment
	}
	dst, err := root.OpenRoot(dir)
	if err != nil {
		return nil, "", errAttachment
	}
	if actual, err := dst.Stat("."); err != nil || !os.SameFile(entry, actual) {
		dst.Close()
		return nil, "", errAttachment
	}
	return dst, key, nil
}

func (m *Mailbox) draftSize(token string) (int64, error) {
	dir, key, err := m.draftPartDirectory(token, false)
	if err != nil {
		return 0, errAttachment
	}
	defer dir.Close()
	size := partSize(dir, key)
	if size < 0 {
		return 0, errAttachment
	}
	return size, nil
}

func (m *Mailbox) verifyDraftParts(files []draftPart) error {
	if len(files) == 0 {
		return nil
	}
	if len(files) > composeMaxFiles {
		return errOversize
	}
	var total int64
	seen := make(map[string]bool)
	for _, f := range files {
		if seen[f.Token] {
			return errors.New("duplicate")
		}
		seen[f.Token] = true
		if f.Size < 0 || f.Size > composeLimit-total {
			return errOversize
		}
		total += f.Size
		dir, key, err := m.draftPartDirectory(f.Token, false)
		if err != nil {
			return err
		}
		err = verifyPart(dir, key, f.Size, io.Discard)
		dir.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// The MIME builder associates one filename with each path. Preserve distinct
// MIME parts with identical bytes under separate, account-scoped paths.
func (m *Mailbox) duplicatePart(token string, size int64) error {
	src, err := m.partDirectory()
	if err != nil {
		return err
	}
	defer src.Close()
	dir, key, err := m.draftPartDirectory(token, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err := dir.Lstat(key); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return errAttachment
	}
	name := ".copy-" + rand.Text()
	file, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errAttachment
	}
	defer dir.Remove(name)
	err = verifyPart(src, key, size, file)
	if err == nil {
		err = file.Sync()
	}
	if file.Close() != nil || err != nil || m.trackImport(token) != nil || dir.Rename(name, key) != nil {
		return errAttachment
	}
	return nil
}

// Incoming and outgoing parts are addressed by the same digest within one
// account. Reuse verified bytes when forwarding, as the desktop client does.
func (m *Mailbox) copyDraftParts(id int64, files []storedPart) ([]draftPart, error) {
	parts := []draftPart{}
	if len(files) == 0 {
		return parts, nil
	}
	if _, err := m.currentFlags(id); err != nil {
		return nil, err
	}
	if len(files) > composeMaxFiles {
		return nil, errOversize
	}
	seen := map[string]int{}
	var total int64
	for _, f := range files {
		if len(f.Key) != sha256.Size*2 {
			return nil, errAttachment
		}
		size, err := m.draftSize(f.Key)
		if err != nil {
			return nil, err
		}
		if size > composeLimit-total {
			return nil, errOversize
		}
		total += size
		token := f.Key
		if count := seen[f.Key]; count > 0 {
			token += "." + strconv.Itoa(count)
			if err := m.duplicatePart(token, size); err != nil {
				return nil, err
			}
		}
		seen[f.Key]++
		parts = append(parts, draftPart{Token: token, Name: displayFilename(f.Name), Size: size})
	}
	if err := m.verifyDraftParts(parts); err != nil {
		return nil, err
	}
	return parts, nil
}
