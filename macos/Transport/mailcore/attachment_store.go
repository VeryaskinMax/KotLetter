package mailcore

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const attachmentUnavailable = notice("Подключите и подтвердите исходное хранилище вложений.")

// The app keeps its verified directory open for this request. These are
// transient identifiers of the same open directory, never persisted on disk.
type attachmentIdentity struct {
	Device int64
	Inode  uint64
}

func identityOf(info os.FileInfo) attachmentIdentity {
	st := info.Sys().(*syscall.Stat_t)
	return attachmentIdentity{int64(st.Dev), uint64(st.Ino)}
}

func (s *store) openAttachments(r request) error {
	if r.AttachmentRoot == nil {
		switch r.Action {
		case "sync", "syncDrafts", "removeFolders", "send", "sendMailing", "restore", "resolvePendingSent", "cleanDiscardedFiles":
			return attachmentUnavailable
		}
		return nil
	}
	volume, err := os.OpenRoot(r.Attachments)
	if err != nil {
		return attachmentUnavailable
	}
	s.volume = volume
	defer func() {
		if s.files == nil {
			s.closeAttachments()
		}
	}()
	info, err := volume.Stat(".")
	if err != nil || identityOf(info) != *r.AttachmentRoot || !sameDirectory(volume, r.Attachments) {
		return attachmentUnavailable
	}
	if err = volume.Mkdir(r.Profile, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	files, err := s.profileDirectory(r.Profile)
	if err != nil {
		return err
	}
	s.files = files
	return nil
}

func (s *store) profileDirectory(profile string) (*os.Root, error) {
	if s.volume == nil || !profileKey.MatchString(profile) || profile == "." || profile == ".." {
		return nil, attachmentUnavailable
	}
	entry, err := s.volume.Lstat(profile)
	if err != nil || !entry.IsDir() {
		return nil, attachmentUnavailable
	}
	base, err := s.volume.Stat(".")
	if err != nil || identityOf(entry).Device != identityOf(base).Device {
		return nil, attachmentUnavailable
	}
	dir, err := s.volume.OpenRoot(profile)
	if err != nil {
		return nil, attachmentUnavailable
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(entry, actual) {
		dir.Close()
		return nil, attachmentUnavailable
	}
	return dir, nil
}

func sameDirectory(root *os.Root, path string) bool {
	if root == nil {
		return false
	}
	opened, err := root.Stat(".")
	if err != nil {
		return false
	}
	current, err := os.Lstat(path)
	return err == nil && current.IsDir() && os.SameFile(opened, current)
}

func (s *store) currentAttachments() bool {
	return sameDirectory(s.volume, filepath.Dir(s.dir)) && sameDirectory(s.files, s.dir)
}

func (s *store) closeAttachments() {
	if s.files != nil {
		s.files.Close()
	}
	if s.volume != nil {
		s.volume.Close()
	}
}

func (s *store) Close() error {
	s.closeAttachments()
	return s.DB.Close()
}

func temporaryAttachment(dir *os.Root, prefix string) (*os.File, string, error) {
	if dir == nil {
		return nil, "", attachmentUnavailable
	}
	name := prefix + rand.Text()
	f, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	return f, name, err
}

// A named mail attachment is identified by source profile and content key.
// Older drafts stored a full path. Ignore its old root, even if it still exists.
// Sending, draft sync and cleanup must interpret the same reference alike.
func draftAttachment(root, path string, names map[string]string) (profile, key string, err error) {
	_, named := names[path]
	rel := path
	if named && filepath.IsAbs(path) {
		rel = filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
	} else if !named {
		if !filepath.IsAbs(path) {
			return "", "", attachmentUnavailable
		}
		rel, err = filepath.Rel(root, path)
		if err != nil {
			return "", "", attachmentUnavailable
		}
		if !filepath.IsLocal(rel) {
			return "", "", nil // A user-selected local file.
		}
	}
	profile, key, ok := strings.Cut(rel, "/")
	if !ok || !profileKey.MatchString(profile) || len(key) != 64 || strings.ToLower(key) != key {
		return "", "", attachmentUnavailable
	}
	if _, err = hex.DecodeString(key); err != nil {
		return "", "", attachmentUnavailable
	}
	return profile, key, nil
}

func (s *store) draftOpener(d draft) func(string) (io.ReadCloser, error) {
	return func(path string) (io.ReadCloser, error) {
		profile, key, err := draftAttachment(filepath.Dir(s.dir), path, d.Filenames)
		if err != nil {
			return nil, err
		}
		var f *os.File
		if profile != "" {
			dir, e := s.profileDirectory(profile)
			if e != nil {
				return nil, e
			}
			defer dir.Close()
			f, err = dir.OpenFile(key, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		} else {
			f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		}
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil, draftChanged
		}
		return f, nil
	}
}
