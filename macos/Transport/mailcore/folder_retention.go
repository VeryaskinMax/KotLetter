package mailcore

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func saveFolderRetention(tx *sql.Tx, folders []folder, keep, discard []string) error {
	if _, err := tx.Exec("DELETE FROM offline_mailboxes WHERE remote IN (SELECT remote FROM folders WHERE selected=1)"); err != nil {
		return err
	}
	disabled := make(map[string]bool)
	for _, f := range folders {
		if f.Selectable && !f.Selected {
			disabled[f.Remote] = true
		}
	}
	for _, remote := range keep {
		if !disabled[remote] {
			return notice("Выбор папок изменился. Откройте настройки заново.")
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO offline_mailboxes VALUES(?)", remote); err != nil {
			return err
		}
		delete(disabled, remote)
	}
	for _, remote := range discard {
		if !disabled[remote] {
			return notice("Очистить можно только отключённую папку этого профиля.")
		}
		// Select by IMAP mailbox, even when multiple sources share the same local destination.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO discarded_files SELECT json_extract(a.value,'$.Key')
          FROM messages m, json_each(m.content,'$.Files') a WHERE m.remote=?`, remote); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM messages WHERE remote=?", remote); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM offline_mailboxes WHERE remote=?", remote); err != nil {
			return err
		}
	}
	if len(discard) > 0 {
		_, err := tx.Exec("DELETE FROM links WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.thread=links.thread)")
		return err
	}
	return nil
}

func (s *store) offlinePaths() ([]string, error) {
	return stringRows(s.DB, `SELECT DISTINCT coalesce(m.local_override,f.local)
      FROM offline_mailboxes o JOIN folders f USING(remote) JOIN messages m USING(remote) ORDER BY 1`)
}

func stringRows(db *sql.DB, query string) ([]string, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (s *store) lockAttachmentFiles(mode int) (func(), error) {
	if s.files == nil {
		return nil, attachmentUnavailable
	}
	f, err := s.files.OpenFile(".attachment-lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Metadata and the cleanup queue commit together. Interrupting cleanup leaves a retryable queue.
func (s *store) cleanDiscardedFiles(r request) error {
	var pending bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM discarded_files)").Scan(&pending); err != nil || !pending {
		return err
	}
	if !s.currentAttachments() {
		return attachmentUnavailable
	}
	release, err := lock(r) // excludes sync, which can create MIME files before inserting the message
	if err != nil {
		return err
	}
	defer release()
	releaseFiles, err := s.lockAttachmentFiles(syscall.LOCK_EX) // concurrent send and body restore
	if err != nil {
		return err
	}
	defer releaseFiles()
	if _, err = s.Exec(`DELETE FROM discarded_files WHERE key IN
         (SELECT json_extract(a.value,'$.Key') FROM messages m,json_each(m.content,'$.Files') a)`); err != nil {
		return err
	}
	files, err := stringRows(s.DB, "SELECT key FROM discarded_files")
	if err != nil || len(files) == 0 {
		return err
	}
	protected, err := draftAttachments(filepath.Join(r.Root, "settings"), r.Attachments)
	if err != nil {
		return err
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		for _, key := range files {
			if len(key) != 64 || strings.ToLower(key) != key {
				return notice("Некорректный ключ локального вложения.")
			}
			if _, err := hex.DecodeString(key); err != nil {
				return notice("Некорректный ключ локального вложения.")
			}
			path := filepath.Join(s.dir, key)
			if protected[path] {
				continue
			}
			if err := s.files.Remove(key); err != nil && !os.IsNotExist(err) {
				return err
			}
			// Even ENOENT is a successful cleanup only on the original, still mounted store.
			if !s.currentAttachments() {
				return attachmentUnavailable
			}
			if _, err := tx.Exec("DELETE FROM discarded_files WHERE key=?", key); err != nil {
				return err
			}
		}
		return nil
	})
}

func draftAttachments(settings, root string) (map[string]bool, error) {
	protected := map[string]bool{}
	profiles, err := os.ReadDir(settings)
	if os.IsNotExist(err) {
		return protected, nil
	}
	if err != nil {
		return nil, err
	}
	for _, profile := range profiles {
		if !profile.IsDir() {
			continue
		}
		dir := filepath.Join(settings, profile.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range files {
			if !strings.HasPrefix(entry.Name(), "draft-") || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			var draft struct {
				Paths     []string
				Filenames map[string]string
			}
			if err = json.Unmarshal(raw, &draft); err != nil {
				return nil, err
			}
			for _, p := range draft.Paths {
				// Keep ordinary absolute paths protected as before. Named
				// mail references follow the current store after relocation.
				if _, named := draft.Filenames[p]; !named {
					protected[filepath.Clean(p)] = true
					continue
				}
				owner, key, err := draftAttachment(root, p, draft.Filenames)
				if err != nil {
					return nil, err
				}
				protected[filepath.Join(root, owner, key)] = true
			}
		}
	}
	return protected, nil
}
