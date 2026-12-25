package bridge

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode"
)

// CreateMappedFolder is an explicit, confirmed operation. Saving a display
// name in the folder mapping never renames an IMAP mailbox.
func (m *Mailbox) CreateMappedFolder(host string, port int, login, password, name string) error {
	name = strings.TrimSpace(name)
	if !accountID.MatchString(filepath.Base(m.root)) || !validConnection(host, port, login, password) ||
		name == "" || name == "." || name == ".." || strings.Contains(name, "/") ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || len(name) > 255 {
		return errors.New("invalid")
	}
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := savedFolders(m.root)
	if err != nil {
		return err
	}
	for _, f := range list {
		if strings.EqualFold(f.Local, name) || strings.EqualFold(f.Remote, name) ||
			(f.Delimiter != "" && strings.Contains(name, f.Delimiter)) {
			return errors.New("invalid")
		}
	}
	fields := connection(host, port, login, password)
	fields["action"], fields["folder"], fields["name"] = "newFolder", name, name
	_, err = execute(m.root, fields)
	return err
}
