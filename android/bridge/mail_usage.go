package bridge

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// MailUsage reads a single existing profile. Opening a new Mailbox here
// would create missing directories and run inbox preparation.
func MailUsage(filesDir, profileID string) ([]byte, error) {
	if !filepath.IsAbs(filesDir) || filepath.Clean(filesDir) != filesDir || !accountID.MatchString(profileID) {
		return nil, errors.New("invalid")
	}
	base := filepath.Join(filesDir, "accounts")
	m := Mailbox{root: filepath.Join(base, profileID)}
	mail := filepath.Join(m.root, "mail")
	for _, dir := range []string{base, m.root, mail} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, errors.New("storage")
		}
	}
	file := filepath.Join(mail, profileID+".sqlite")
	var bytes, messages int64
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := os.Lstat(file + suffix)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("storage")
		}
		bytes += info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT count(*) FROM messages").Scan(&messages)
	db.Close()
	if err != nil {
		return nil, errors.New("storage")
	}
	parts, err := m.attachmentBytes()
	if err != nil {
		bytes = -1 // Keep the independent count, never report a partial size.
	} else {
		bytes += parts
	}
	return json.Marshal(map[string]int64{"messages": messages, "bytes": bytes})
}

// Count allocated blocks per stored file, not references in the messages.
// Drafts may have extra copies of identically named attachment content.
func (m *Mailbox) attachmentBytes() (int64, error) {
	var total int64
	id := filepath.Base(m.root)
	for i := 0; i < composeMaxFiles; i++ {
		name := id
		if i > 0 {
			name += "-copy-" + strconv.Itoa(i)
		}
		path := filepath.Join(m.root, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() {
			return 0, errAttachment
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return 0, errAttachment
		}
		for _, entry := range entries {
			key := entry.Name()
			if len(key) != 64 || key != strings.ToLower(key) {
				continue
			}
			if _, err := hex.DecodeString(key); err != nil {
				continue
			}
			part, err := entry.Info()
			if err != nil || !validPart(part) {
				return 0, errAttachment
			}
			total += part.Sys().(*syscall.Stat_t).Blocks * 512
		}
	}
	return total, nil
}
