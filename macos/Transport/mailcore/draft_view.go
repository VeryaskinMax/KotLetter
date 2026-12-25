package mailcore

import (
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// All list, selection and badge queries share the same shadow set. Never merge
// messages merely because their subjects or addressees happen to coincide.
func (s *store) excludeDraftCopies(r *request) error {
	if !r.searchesProfile() && (r.Folder != systemFolders[2] || r.Tag != "" || r.UnreadOnly) {
		return nil
	}
	r.Group = false
	links, err := s.draftLinks()
	if err != nil {
		return err
	}
	var ids []int64
	for _, d := range links {
		_, e := os.Stat(s.draftFile(d.key))
		if e != nil && !d.retire {
			continue
		}
		if !d.retire && d.uid > 0 && d.mid == "" && d.digest != "" {
			r.mirrored = append(r.mirrored, d.key)
		}
		rows, e := s.Query("SELECT id FROM messages WHERE remote=? AND valid=? AND (uid IN (?,?) OR (?<>'' AND json_extract(content,'$.MessageID')=?))", d.box, d.valid, d.uid, d.pendingUID, d.mid, d.mid)
		if e != nil {
			return e
		}
		for rows.Next() {
			var id int64
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, id)
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
	}
	// Between the first local edit and the next sync there isn't a link yet.
	files, e := os.ReadDir(s.draftDir)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	for _, f := range files {
		if id, ok := serverDraftID(draftKeyFor(f.Name())); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		raw, e := json.Marshal(ids)
		if e != nil {
			return e
		}
		r.hiddenDrafts = string(raw)
	}
	return nil
}

func (s *store) retireDrafts(keys []string) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		for _, key := range keys {
			if !profileKey.MatchString(key) {
				return draftChanged
			}
			if err := bindServerDraft(tx, key); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE draft_links SET retire=1 WHERE key=?", key); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *store) editDraft(id int64) (letter, error) {
	var exists bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM messages m JOIN folders f USING(remote) WHERE m.id=? AND coalesce(m.local_override,f.local)=? AND m.pending='')", id, systemFolders[2]).Scan(&exists); err != nil {
		return letter{}, err
	}
	if !exists {
		return letter{}, draftChanged
	}
	rows, err := s.readMessage(id)
	if err != nil {
		return letter{}, err
	}
	if len(rows) != 1 {
		return letter{}, draftChanged
	}
	m := rows[0]
	if m.NeedsDownload {
		return m, nil // The editor requests confirmation before restoring this draft.
	}
	if m.Warning != "" {
		return letter{}, notice("Не удалось безопасно открыть повреждённый черновик для редактирования.")
	}
	// Local attachment locations are derived exclusively from content hashes.
	// Inline images return to the editor as data URLs rather than file links.
	files := []file{}
	for _, f := range m.Files {
		if b, e := hex.DecodeString(f.Key); e != nil || len(b) != 32 {
			return letter{}, draftChanged
		}
		url := "kotletter-image://local/" + f.Key
		if s.files == nil {
			return letter{}, attachmentUnavailable
		}
		info, e := s.files.Lstat(f.Key)
		if e != nil || !info.Mode().IsRegular() {
			return letter{}, notice("Не удалось открыть вложение черновика.")
		}
		if strings.Contains(m.HTML, url) {
			switch f.Media {
			case "image/png", "image/jpeg", "image/gif", "image/bmp", "image/webp":
				data, e := s.files.ReadFile(f.Key)
				if e != nil {
					return letter{}, e
				}
				m.HTML = strings.ReplaceAll(m.HTML, url, fmt.Sprintf("data:%s;base64,%s", f.Media, base64.StdEncoding.EncodeToString(data)))
				continue
			}
		}
		files = append(files, f)
	}
	m.Files = files
	return m, nil
}
