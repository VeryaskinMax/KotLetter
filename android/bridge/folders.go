package bridge

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

type folder struct {
	Remote, Local, Delimiter string
	Selectable, Selected     bool
}

func validConnection(host string, port int, login, password string) bool {
	return validHost(host) && port > 0 && port <= 65535 &&
		strings.TrimSpace(login) != "" && password != "" &&
		!strings.ContainsAny(login, "\x00\r\n") && !strings.ContainsAny(password, "\x00\r\n")
}

func connection(host string, port int, login, password string) map[string]any {
	return map[string]any{
		"endpoint": map[string]any{"host": host, "port": port, "security": "TLS"},
		"secret":   map[string]string{"login": login, "password": password},
	}
}

// CheckFolders performs the core's pre-profile TLS login and IMAP LIST.
// No profile, local database or copy of the credentials is persisted.
func CheckFolders(host string, port int, login, password string) ([]byte, error) {
	if !validConnection(host, port, login, password) {
		return nil, errors.New("invalid")
	}
	fields := connection(host, port, login, password)
	fields["action"] = "checkFolders"
	data, err := execute("", fields)
	if err != nil {
		return nil, err
	}
	var list []folder
	if json.Unmarshal(data, &list) != nil {
		return nil, errors.New("folders")
	}
	for _, f := range list {
		if f.Remote == "INBOX" && f.Selectable {
			return data, nil
		}
	}
	return nil, errors.New("folders")
}

func savedFolders(root string) ([]folder, error) {
	raw, err := execute(root, map[string]any{"action": "folders"})
	if err != nil {
		return nil, err
	}
	var list []folder
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errors.New("storage")
	}
	return list, nil
}

// Keep INBOX as the bootstrap destination when upgrading an earlier profile.
// Never replace a confirmed catalog with the single-folder default.
func prepareInbox(root string) error {
	list, err := savedFolders(root)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return confirmFolders(root, []folder{{Remote: "INBOX", Local: "Входящие", Delimiter: "/", Selectable: true, Selected: true}}, false)
	}
	for _, f := range list {
		if f.Remote == "INBOX" && f.Local == "Входящие" && f.Selectable && f.Selected {
			return nil
		}
	}
	return errors.New("storage")
}

// ConfigureFolders commits mappings and the resumable import marker together.
// A disabled mailbox keeps its cache. Only the IMAP name identifies a source.
func (m *Mailbox) ConfigureFolders(data []byte) error {
	if !accountID.MatchString(filepath.Base(m.root)) {
		return errors.New("invalid")
	}
	var list []folder
	if json.Unmarshal(data, &list) != nil {
		return errors.New("invalid")
	}
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	// Another handle can still edit flags, save the baseline for a draft,
	// or be between SMTP preflight and journalling the Sent copy. Freeze
	// these paths through confirm, without waiting on a network operation.
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	locks := m.draftLocks()
	if !locks.operation.TryLock() {
		return errors.New("busy")
	}
	defer locks.operation.Unlock()
	if !locks.files.TryLock() {
		return errors.New("busy")
	}
	defer locks.files.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("busy")
	}
	if err := m.checkPendingFolders(list); err != nil {
		return err
	}
	return confirmFolders(m.root, list, true)
}

func confirmFolders(root string, list []folder, initial bool) error {
	// A remote has one destination, but several remotes can share a local path.
	seenRemote := map[string]bool{}
	inbox := false
	var keep []string
	for i := range list {
		f := &list[i]
		if strings.TrimSpace(f.Remote) == "" || seenRemote[f.Remote] || strings.ContainsAny(f.Remote, "\x00\r\n") ||
			strings.ContainsAny(f.Delimiter, "\x00\r\n") || f.Selected && !f.Selectable {
			return errors.New("invalid")
		}
		seenRemote[f.Remote] = true
		f.Local = strings.TrimSpace(f.Local)
		if !f.Selected {
			if f.Local == "" {
				f.Local = f.Remote
			}
			if f.Selectable {
				keep = append(keep, f.Remote)
			}
			continue
		}
		if f.Local == "" || strings.ContainsAny(f.Local, "\x00\r\n") {
			return errors.New("invalid")
		}
		if strings.EqualFold(f.Remote, "INBOX") {
			if f.Remote != "INBOX" || f.Local != "Входящие" {
				return errors.New("invalid")
			}
			inbox = true
		}
	}
	if !inbox {
		return errors.New("invalid")
	}
	_, err := execute(root, map[string]any{
		"action": "confirm", "initial": initial, "folders": list, "keepFolders": keep,
	})
	return err
}
