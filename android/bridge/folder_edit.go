package bridge

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

func systemPath(path string) bool {
	switch path {
	case "Входящие", "Отправленные", "Черновики", "Спам", "Корзина":
		return true
	}
	return false
}
func inBranch(name, path string) bool { return name == path || strings.HasPrefix(name, path+"/") }
func childPath(parent, leaf string) string {
	if parent == "" {
		return leaf
	}
	return parent + "/" + leaf
}
func parentPath(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

type folderEdit struct {
	Action, Path, Value string
	Paths               []string
	Mirror              bool
}

func (op folderEdit) destination() string {
	switch op.Action {
	case "rename":
		return childPath(parentPath(op.Path), op.Value)
	case "move":
		return childPath(op.Value, op.Path[strings.LastIndexByte(op.Path, '/')+1:])
	case "create":
		return childPath(op.Path, op.Value)
	}
	return op.Value
}

// EditFolder uses local paths as stable inputs. On deletion Paths captures
// the visible branch the user confirmed, not an implicit prefix wildcard.
func (m *Mailbox) EditFolder(host string, port int, login, password, action, path, value string, mirror bool, paths []byte) error {
	op := folderEdit{Action: action, Path: path, Value: strings.TrimSpace(value), Mirror: mirror}
	if !accountID.MatchString(filepath.Base(m.root)) || !filepath.IsAbs(m.root) || json.Unmarshal(paths, &op.Paths) != nil {
		return errors.New("invalid")
	}
	switch action {
	case "create", "rename":
		if op.Value == "" || op.Value == "." || op.Value == ".." || len(op.Value) > 255 || strings.Contains(op.Value, "/") || strings.IndexFunc(op.Value, unicode.IsControl) >= 0 {
			return errors.New("invalid")
		}
	case "delete", "move", "seen":
	default:
		return errors.New("invalid")
	}
	if action != "create" && (path == "" || action != "seen" && systemPath(path)) || action == "seen" && path == "Черновики" {
		return errors.New("invalid")
	}
	if action != "seen" && mirror && !validConnection(host, port, login, password) {
		return errors.New("invalid")
	}
	if action != "seen" {
		if !m.beginBatch() {
			return errors.New("busy")
		}
		defer m.endBatch()
	}
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	db, err := m.writeDB()
	if err != nil {
		return err
	}
	defer db.Close()
	if action == "seen" {
		return readFolder(db, path)
	}
	fields := connection(host, port, login, password)
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS android_local_folders(path TEXT PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS android_folder_jobs(job TEXT PRIMARY KEY, payload TEXT NOT NULL)`); err != nil {
		return errors.New("storage")
	}
	slices.Sort(op.Paths)
	identity, _ := json.Marshal([]any{host, port, login})
	endpoint := sha256.Sum256(identity)
	var pending string
	err = db.QueryRow(pendingRemoval).Scan(&pending)
	if err == nil {
		var job folderRemoval
		if json.Unmarshal([]byte(pending), &job) != nil {
			return errors.New("storage")
		}
		if job.Endpoint != endpoint || !mirror || op.Action != "delete" || job.Path != op.Path || job.Value != op.Value || !slices.Equal(op.Paths, job.Paths) {
			return errors.New("move_pending")
		}
		// A mapping may have changed since the interruption. A retry may
		// never send mail to a different physical mailbox under the same label.
		var same bool
		if db.QueryRow(`SELECT count(*)=1 AND coalesce(min(remote)=(SELECT dest FROM folder_retire_jobs WHERE job=?),0)
			FROM folders WHERE local=? AND selected AND present AND selectable`, job.Job, job.Value).Scan(&same) != nil {
			return errors.New("storage")
		}
		if !same {
			return errors.New("stale")
		}
		return m.removeBranch(db, fields, job)
	}
	if err != sql.ErrNoRows {
		return errors.New("storage")
	}
	snapshot, err := m.readSummary(false)
	if err != nil {
		return err
	}
	if snapshot.PendingMoves != 0 {
		return errors.New("move_pending")
	}
	if op.Mirror && snapshot.PendingFlags != 0 {
		return errors.New("flags_pending")
	}
	list, err := savedFolders(m.root)
	if err != nil {
		return err
	}
	if err = op.validate(snapshot, list); err != nil {
		return err
	}
	if action == "delete" {
		job := folderRemoval{folderEdit: op, Job: newDraftKey(), Endpoint: endpoint}
		if mirror {
			for _, f := range list {
				if !inBranch(f.Local, path) {
					continue
				}
				if !slices.Contains(op.Paths, f.Local) || !f.Selectable || !f.Selected || strings.EqualFold(f.Remote, "INBOX") {
					return errors.New("stale")
				}
				job.Boxes = append(job.Boxes, f)
			}
			if len(job.Boxes) == 0 {
				return errors.New("move_target")
			}
		}
		return m.removeBranch(db, fields, job)
	}
	if mirror {
		fields["folder"] = path
		switch action {
		case "create":
			fields["action"], fields["folder"], fields["target"], fields["name"] = "newFolder", op.destination(), path, op.Value
		case "rename":
			fields["action"], fields["name"] = "renameFolder", op.Value
		case "move":
			fields["action"], fields["target"] = "reparentFolder", op.Value
		}
		if _, err = execute(m.root, fields); err != nil {
			return err
		}
		m.discardGmailCheckpoint()
		if action == "create" {
			return nil
		}
	}
	return op.applyLocal(db)
}

func (op folderEdit) validate(s inboxSummary, list []folder) error {
	paths := map[string]bool{}
	for _, f := range s.Folders {
		if !f.Hidden {
			paths[f.Local] = true
		}
	}
	for _, f := range s.localOnly {
		paths[f.Local] = true
	}
	if op.Path != "" && !paths[op.Path] {
		return errors.New("stale")
	}
	if op.Action != "create" {
		var branch []string
		for name := range paths {
			if inBranch(name, op.Path) {
				branch = append(branch, name)
			}
		}
		slices.Sort(branch)
		if !slices.Equal(branch, op.Paths) {
			return errors.New("stale")
		}
	}
	dest := op.destination()
	if op.Action == "delete" {
		if !paths[dest] || inBranch(dest, op.Path) || systemPath(dest) && dest != "Входящие" && dest != "Корзина" {
			return errors.New("move_target")
		}
	} else {
		if systemPath(dest) || op.Action != "create" && inBranch(dest, op.Path) || op.Action == "move" && op.Value != "" && !paths[op.Value] {
			return errors.New("invalid")
		}
		for name := range paths {
			if inBranch(name, dest) {
				return errors.New("invalid")
			}
		}
		for _, f := range list {
			if inBranch(f.Local, dest) {
				return errors.New("invalid")
			}
		}
	}
	if !op.Mirror {
		return nil
	}
	unique := func(path string) bool {
		if path == "" {
			return true
		}
		count := 0
		for _, f := range list {
			if f.Local == path {
				if !f.Selected || !f.Selectable {
					return false
				}
				count++
			}
		}
		return count == 1
	}
	if op.Action == "delete" {
		if !unique(dest) {
			return errors.New("move_target")
		}
	} else if !unique(op.Path) || op.Action == "move" && !unique(op.Value) {
		return errors.New("move_target")
	} else if op.Action != "create" {
		// IMAP RENAME changes all server descendants, including mailboxes
		// mapped elsewhere or unchecked on this device. Never edit those.
		for _, parent := range list {
			if parent.Local != op.Path || parent.Delimiter == "" {
				continue
			}
			for _, f := range list {
				if strings.HasPrefix(f.Remote, parent.Remote+parent.Delimiter) &&
					(!f.Selected || !f.Selectable || !slices.Contains(op.Paths, f.Local)) {
					return errors.New("stale")
				}
			}
		}
	}
	return nil
}

func (op folderEdit) applyLocal(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return errors.New("storage")
	}
	defer tx.Rollback()
	if op.Action == "create" {
		if _, err = tx.Exec("INSERT INTO android_local_folders(path) VALUES(?)", op.destination()); err != nil {
			return errors.New("storage")
		}
	} else {
		// Keep cached messages and local overrides under their new paths. Pending
		// IMAP targets were checked before the edit while holding the batch lock.
		for _, path := range op.Paths {
			dest := op.destination() + strings.TrimPrefix(path, op.Path)
			for _, q := range []string{
				"UPDATE android_local_folders SET path=? WHERE path=?",
				"UPDATE folders SET local=? WHERE local=? AND selected AND present",
				"UPDATE messages SET local_override=? WHERE local_override=?",
				"UPDATE folder_routes SET target=? WHERE target=?",
			} {
				if _, err = tx.Exec(q, dest, path); err != nil {
					return errors.New("storage")
				}
			}
		}
	}
	if tx.Commit() != nil {
		return errors.New("storage")
	}
	return nil
}

// Persist the exact source set and the core's job ID before the first
// network mutation. A retry must resume staged mailboxes, not rediscover
// names that may now point at newly created mailboxes.
const pendingRemoval = "SELECT payload FROM android_folder_jobs JOIN folder_retire_jobs USING(job) WHERE complete=0"

type folderRemoval struct {
	folderEdit
	Job      string
	Boxes    []folder
	Endpoint [32]byte
}

func (m *Mailbox) removeBranch(db *sql.DB, fields map[string]any, job folderRemoval) error {
	paths := slices.Clone(job.Paths)
	action := "removeLocalFolders"
	if job.Mirror {
		action = "removeFolders"
		payload, _ := json.Marshal(job)
		if _, err := db.Exec("INSERT OR IGNORE INTO android_folder_jobs VALUES(?,?)", job.Job, string(payload)); err != nil {
			return errors.New("storage")
		}
		defer m.discardGmailCheckpoint()
	} else {
		fields = map[string]any{}
	}
	fields["action"], fields["name"], fields["folder"], fields["target"] = action, job.Job, job.Path, job.Value
	fields["paths"], fields["folders"] = paths, job.Boxes
	_, err := m.executeDraft(fields)
	if err != nil {
		if job.Mirror {
			res, cleanup := db.Exec("DELETE FROM android_folder_jobs WHERE job=? AND NOT EXISTS (SELECT 1 FROM folder_retire_jobs WHERE job=?)", job.Job, job.Job)
			if cleanup == nil {
				if n, e := res.RowsAffected(); e == nil && n == 0 {
					return errors.New("move_pending")
				}
			}
		}
		return err
	}
	data, _ := json.Marshal(paths)
	if _, err = db.Exec("DELETE FROM android_local_folders WHERE path IN(SELECT value FROM json_each(?))", string(data)); err != nil {
		return errors.New("storage")
	}
	if job.Mirror {
		_, err = db.Exec("DELETE FROM android_folder_jobs WHERE job=?", job.Job)
	} else {
		// A virtual path has no future IMAP deliveries to redirect.
		_, err = db.Exec(`DELETE FROM folder_routes WHERE source IN (SELECT value FROM json_each(?))
			AND NOT EXISTS(SELECT 1 FROM folders WHERE local=source)`, string(data))
	}
	if err != nil {
		return errors.New("storage")
	}
	return nil
}

// Unlike the desktop's folderSeen this deliberately excludes unchecked
// mailboxes and previous UID generations retained in the local cache.
func readFolder(db *sql.DB, path string) error {
	tx, err := db.Begin()
	if err != nil {
		return errors.New("storage")
	}
	defer tx.Rollback()
	const ids = `SELECT m.id FROM messages m JOIN folders f ON m.remote=f.remote AND m.valid=f.valid
 WHERE coalesce(m.local_override,f.local)=? AND f.present AND f.selected AND f.selectable
 AND f.local<>'Черновики' AND m.uid BETWEEN 1 AND 4294967295 AND m.valid BETWEEN 1 AND 4294967295 AND m.seen=0 AND m.pending=''
 AND NOT EXISTS (SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
 AND (d.uid=m.uid OR d.pending_uid=m.uid OR (d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID'))))`
	if _, err = tx.Exec("INSERT OR IGNORE INTO seen_queue "+ids, path); err != nil {
		return errors.New("storage")
	}
	if _, err = tx.Exec("UPDATE messages SET seen=1 WHERE id IN ("+ids+")", path); err != nil {
		return errors.New("storage")
	}
	if tx.Commit() != nil {
		return errors.New("storage")
	}
	return nil
}

type localQuery interface {
	QueryRow(string, ...any) *sql.Row
}

func hasLocalFolders(db localQuery) (bool, error) {
	var exists bool
	err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='android_local_folders')").Scan(&exists)
	return exists, err
}
func (s *inboxSummary) loadLocalFolders(tx *sql.Tx) error {
	exists, err := hasLocalFolders(tx)
	if err != nil || !exists {
		return err
	}
	// IMAP LIST may already have hidden the original branch after staging.
	// Retain its menu entry for manual retry only. It must not participate
	// in server counts, Gmail checkpoints, rules or automatic sync.
	var payload string
	if err := tx.QueryRow(pendingRemoval).Scan(&payload); err == nil {
		var job folderRemoval
		if err := json.Unmarshal([]byte(payload), &job); err != nil {
			return err
		}
		for _, box := range job.Boxes {
			if !slices.ContainsFunc(s.Folders, func(f folderSummary) bool { return f.Remote == box.Remote }) {
				s.retiring = append(s.retiring, folderSummary{Remote: box.Remote, Local: box.Local, Server: -1, HeadersOnly: -1})
			}
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	rows, err := tx.Query(`SELECT path,0 FROM android_local_folders WHERE NOT EXISTS(SELECT 1 FROM folders f WHERE local=path AND selected AND selectable AND present)
 UNION ALL SELECT source,1 FROM folder_routes ORDER BY 1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var hidden bool
		if err := rows.Scan(&path, &hidden); err != nil {
			return err
		}
		if hidden {
			for i := range s.Folders {
				if s.Folders[i].Local == path {
					s.Folders[i].Hidden = true
				}
			}
		} else {
			s.localOnly = append(s.localOnly, folderSummary{Local: path, Server: -1, HeadersOnly: -1})
		}
	}
	return rows.Err()
}
