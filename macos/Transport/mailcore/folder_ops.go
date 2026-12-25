package mailcore

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"unicode"
)

type folderServer interface {
	server
	Create(string) error
	Rename(string, string) error
	Delete(string) error
	Support(string) (bool, error)
	moveWithUID(string, uint32, uint32, string) (uint32, uint32, error)
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
func byRemote(list []folder) map[string]folder {
	names := make(map[string]folder, len(list))
	for _, f := range list {
		names[f.Remote] = f
	}
	return names
}
func mapped(list []folder, local string) (folder, error) {
	var out folder
	for _, f := range list {
		if f.Local == local {
			if out.Remote != "" {
				return folder{}, notice("Папке соответствуют несколько серверных папок. Уточните соответствие.")
			}
			out = f
		}
	}
	if out.Remote == "" {
		return out, notice("Для этой папки отсутствует соответствие на сервере.")
	}
	return out, nil
}
func unsafeLeaf(name, delim string) bool {
	return name == "" || strings.Contains(name, "/") || delim != "" && strings.Contains(name, delim) || strings.IndexFunc(name, unicode.IsControl) >= 0
}
func below(name string, parent folder) bool {
	return parent.Delimiter != "" && strings.HasPrefix(name, parent.Remote+parent.Delimiter)
}

// A rename changes remote mailbox names. The local folder identity and message row IDs are stable.
func (s *store) changeFolder(r request, c folderServer) error {
	list, e := s.folders()
	if e != nil {
		return e
	}
	current, e := c.folders()
	if e != nil {
		return e
	}
	live := byRemote(current)
	var old folder
	delim := "/"
	if f, ok := live["INBOX"]; ok {
		delim = f.Delimiter
	}
	if r.Action != "newFolder" {
		old, e = mapped(list, r.Folder)
		if e != nil {
			return e
		}
		orig, ok := live[old.Remote]
		if !ok || contains(systemFolders, old.Local) || contains(systemFolders, orig.Local) {
			return notice("Системную или недоступную папку изменить нельзя.")
		}
		delim = old.Delimiter
	}
	name := strings.TrimSpace(r.Name)
	parent := ""
	if r.Action == "renameFolder" {
		if delim != "" {
			if i := strings.LastIndex(old.Remote, delim); i >= 0 {
				parent = old.Remote[:i]
			}
		}
	} else {
		if r.Target != "" {
			f, e := mapped(list, r.Target)
			if e != nil {
				return e
			}
			if _, ok := live[f.Remote]; !ok {
				return notice("Родительская папка недоступна на сервере.")
			}
			parent = f.Remote
			delim = f.Delimiter
		}
		if r.Action == "reparentFolder" {
			name = old.Remote
			if old.Delimiter != "" {
				bits := strings.Split(name, old.Delimiter)
				name = bits[len(bits)-1]
			}
		}
	}
	if unsafeLeaf(name, delim) || parent != "" && delim == "" {
		return notice("Недопустимое название или разделитель серверной папки.")
	}
	dest := name
	if parent != "" {
		dest = parent + delim + name
	}
	if dest == old.Remote {
		return nil
	}
	if _, exists := live[dest]; exists || strings.EqualFold(dest, "INBOX") {
		return notice("Серверная папка с таким названием уже существует.")
	}
	if r.Action == "newFolder" {
		if _, e = s.Exec("INSERT INTO folder_change VALUES(1,'',?,?,0,'{}')", dest, r.Folder); e != nil {
			return e
		}
		if e = c.Create(dest); e != nil {
			return e
		}
		return s.reconcileFolderChange(c)
	}
	if below(dest, old) {
		return notice("Папку нельзя переместить внутрь её поддерева.")
	}
	renames := map[string]string{}
	for _, f := range list {
		if f.Remote == old.Remote || below(f.Remote, old) {
			if contains(systemFolders, f.Local) || contains(systemFolders, live[f.Remote].Local) {
				return notice("Поддерево содержит системную папку.")
			}
			renames[f.Remote] = dest + strings.TrimPrefix(f.Remote, old.Remote)
		}
	}
	for _, f := range current {
		if below(f.Remote, old) {
			if _, ok := renames[f.Remote]; !ok || contains(systemFolders, f.Local) {
				return notice("Состав поддерева на сервере изменился. Обновите список.")
			}
		}
	}
	for _, to := range renames {
		var occupied bool
		if e = s.QueryRow("SELECT EXISTS(SELECT 1 FROM folders WHERE remote=?)", to).Scan(&occupied); e != nil {
			return e
		}
		if occupied {
			return notice("С выбранным именем уже связана папка в локальной базе. Выберите другое имя.")
		}
	}
	var valid uint32
	if old.Selectable {
		snap, err := c.snapshot(old.Remote)
		if err != nil {
			return err
		}
		valid = snap.valid
	}
	mapping, e := json.Marshal(renames)
	if e != nil {
		return e
	}
	if _, e = s.Exec("INSERT INTO folder_change VALUES(1,?,?,?,?,?)", old.Remote, dest, r.Folder, valid, string(mapping)); e != nil {
		return e
	}
	if e = c.Rename(old.Remote, dest); e != nil {
		return e
	}
	return s.reconcileFolderChange(c)
}

// A connection may close after the server committed CREATE or RENAME. Reconcile
// the acknowledged mailbox identities before importing a fresh server catalog.
func (s *store) reconcileFolderChange(c folderServer) error {
	var src, dest, local, mapping string
	var valid uint32
	e := s.QueryRow("SELECT src,dest,local,valid,renames FROM folder_change WHERE id=1").Scan(&src, &dest, &local, &valid, &mapping)
	if e == sql.ErrNoRows {
		return nil
	}
	if e != nil {
		return e
	}
	list, e := c.folders()
	if e != nil {
		return e
	}
	live := byRemote(list)
	_, hasSource := live[src]
	box, hasDest := live[dest]
	if !hasDest && (hasSource || src == "") {
		_, e = s.Exec("DELETE FROM folder_change")
		return e
	}
	if !hasDest || hasSource {
		return notice("Состав папок изменился во время переименования. Проверьте папки на сервере.")
	}
	if valid != 0 {
		snap, err := c.snapshot(dest)
		if err != nil {
			return err
		}
		if snap.valid != valid {
			return notice("После переименования изменилась UIDVALIDITY. Проверьте папку на сервере.")
		}
	}
	renames := map[string]string{}
	if e = json.Unmarshal([]byte(mapping), &renames); e != nil {
		return e
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		if src == "" {
			if _, err := tx.Exec(`INSERT INTO folders(remote,local,delimiter,selectable,selected) VALUES(?,?,?,?,?)
     ON CONFLICT(remote) DO UPDATE SET present=1,local=excluded.local,selectable=excluded.selectable,selected=excluded.selected`, dest, local, box.Delimiter, box.Selectable, box.Selectable); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM folder_routes WHERE source=?", local); err != nil {
				return err
			}
		}
		for from, to := range renames {
			for _, table := range []string{"folders", "messages", "move_scan", "inventory", "skipped_fetch"} {
				if _, err := tx.Exec("UPDATE "+table+" SET remote=? WHERE remote=?", to, from); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec("DELETE FROM folder_change")
		return err
	})
}

func validateRemoval(r request) error {
	if len(r.Paths) == 0 || !contains(r.Paths, r.Folder) || r.Target == "" || contains(r.Paths, r.Target) ||
		contains(systemFolders, r.Target) && r.Target != systemFolders[0] && r.Target != systemFolders[4] {
		return notice("Недопустимая папка назначения.")
	}
	for _, p := range r.Paths {
		if p == "" || contains(systemFolders, p) {
			return notice("Системные папки защищены от удаления.")
		}
	}
	return nil
}
func (s *store) finishFolders(r request, remote bool) error {
	if err := validateRemoval(r); err != nil {
		return err
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		for _, p := range r.Paths {
			if _, err := tx.Exec("UPDATE folder_routes SET target=? WHERE target=?", r.Target, p); err != nil {
				return err
			}
			if !remote {
				if _, err := tx.Exec("INSERT OR REPLACE INTO folder_routes VALUES(?,?)", p, r.Target); err != nil {
					return err
				}
			}
			// A message can have been filed into this branch locally while its UID
			// still belongs to another mailbox. Queue that MOVE only in mirrored mode.
			if _, err := tx.Exec(`UPDATE messages SET local_override=?,pending=CASE
			    WHEN ? AND remote NOT IN(SELECT remote FROM folders WHERE local=?) THEN ?
			    WHEN pending=? THEN '' ELSE pending END
			    WHERE local_override=? OR (local_override IS NULL AND remote IN(SELECT remote FROM folders WHERE local=?))`,
				r.Target, remote, r.Target, r.Target, p, p, p); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE messages SET pending='' WHERE pending=?", p); err != nil {
				return err
			}
		}
		if remote {
			for _, box := range r.Folders {
				for _, table := range []string{"messages", "inventory", "move_scan", "skipped_fetch", "folders"} {
					if _, err := tx.Exec("DELETE FROM "+table+" WHERE remote=?", box.Remote); err != nil {
						return err
					}
				}
			}
			_, err := tx.Exec("UPDATE folder_retire_jobs SET complete=1 WHERE job=?", r.Name)
			return err
		}
		return nil
	})
}

type retirement struct {
	remote, stage string
	valid         uint32
	selectable    bool
	phase         int
}

func (s *store) beginRetirement(r request, c folderServer) error {
	stored, err := s.folders()
	if err != nil {
		return err
	}
	target, err := mapped(stored, r.Target)
	if err != nil {
		return err
	}
	if !target.Selectable || !target.Selected {
		return notice("Выберите синхронизируемую папку назначения.")
	}
	actual, err := c.folders()
	if err != nil {
		return err
	}
	live := byRemote(actual)
	if !live[target.Remote].Selectable {
		return notice("Папка назначения недоступна на сервере.")
	}
	dest, err := c.snapshot(target.Remote)
	if err != nil {
		return err
	}
	sources := byRemote(r.Folders)
	known := byRemote(stored)
	for _, f := range stored {
		if contains(r.Paths, f.Local) {
			if _, ok := sources[f.Remote]; !ok {
				return notice("Состав поддерева изменился. Обновите список папок.")
			}
		}
	}
	entries := []retirement{}
	for _, f := range sources {
		current, ok := live[f.Remote]
		if !ok || known[f.Remote].Local != f.Local || !contains(r.Paths, f.Local) || contains(systemFolders, current.Local) || contains(systemFolders, f.Local) || f.Remote == target.Remote {
			return notice("Состав папок изменился или в поддереве есть системная папка. Обновите список.")
		}
		for _, other := range actual {
			if below(other.Remote, current) {
				if _, ok := sources[other.Remote]; !ok {
					return notice("В поддереве на сервере есть папки за пределами выбранной ветви. Обновите дерево.")
				}
			}
		}
		var valid uint32
		if current.Selectable {
			snap, e := c.snapshot(f.Remote)
			if e != nil {
				return e
			}
			valid = snap.valid
			var previous uint32
			if e = s.QueryRow("SELECT valid FROM folders WHERE remote=?", f.Remote).Scan(&previous); e != nil {
				return e
			}
			if previous != 0 && previous != valid {
				return notice("UIDVALIDITY изменилась. Сначала синхронизируйте папку.")
			}
		}
		token := make([]byte, 16)
		if _, err = rand.Read(token); err != nil {
			return err
		}
		prefix := ""
		if current.Delimiter != "" {
			if i := strings.LastIndex(f.Remote, current.Delimiter); i >= 0 {
				prefix = f.Remote[:i] + current.Delimiter
			}
		}
		entries = append(entries, retirement{f.Remote, prefix + "KotLetter-" + hex.EncodeToString(token), valid, current.Selectable, 0})
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO folder_retire_jobs(job,dest,destvalid,first_uid) VALUES(?,?,?,?)", r.Name, target.Remote, dest.valid, dest.next); e != nil {
			return e
		}
		for _, v := range entries {
			if _, e := tx.Exec("INSERT INTO folder_retire(job,remote,stage,valid,was_selected) VALUES(?,?,?,?,?)", r.Name, v.remote, v.stage, v.valid, v.selectable); e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *store) retireFolders(r request, c folderServer) error {
	if err := validateRemoval(r); err != nil {
		return err
	}
	ok, err := c.Support("MOVE")
	if err != nil {
		return err
	}
	if !ok {
		return notice("Для безопасного переноса писем сервер должен поддерживать IMAP MOVE.")
	}
	var dest string
	var valid, start uint32
	var complete bool
	read := func() error {
		return s.QueryRow("SELECT dest,destvalid,first_uid,complete FROM folder_retire_jobs WHERE job=?", r.Name).Scan(&dest, &valid, &start, &complete)
	}
	if err = read(); err == sql.ErrNoRows {
		if err = s.beginRetirement(r, c); err != nil {
			return err
		}
		err = read()
	}
	if err != nil || complete {
		return err
	}
	check, err := c.snapshot(dest)
	if err != nil {
		return err
	}
	if check.valid != valid {
		return notice("Папка назначения изменилась на сервере. Перенос остановлен.")
	}
	rows, err := s.Query("SELECT remote,stage,valid,was_selected,phase FROM folder_retire WHERE job=?", r.Name)
	if err != nil {
		return err
	}
	var items []retirement
	for rows.Next() {
		var v retirement
		if e := rows.Scan(&v.remote, &v.stage, &v.valid, &v.selectable, &v.phase); e != nil {
			rows.Close()
			return e
		}
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	sort.Slice(items, func(i, j int) bool { return len(items[i].remote) > len(items[j].remote) })
	for _, v := range items {
		if v.phase == 2 {
			continue
		}
		if err = s.drainRetired(r, c, v, dest, valid); err != nil {
			return err
		}
		if _, err = s.Exec("UPDATE folder_retire SET phase=2 WHERE job=? AND remote=?", r.Name, v.remote); err != nil {
			return err
		}
	}
	snap, err := c.snapshot(dest)
	if err != nil {
		return err
	}
	if snap.valid != valid {
		return notice("Папка назначения изменилась на сервере.")
	}
	f := folder{Remote: dest, Local: r.Target, Selected: true, Selectable: true}
	p, err := s.prepare(f, snap)
	if err != nil {
		return err
	}
	var ids []uint32
	for _, id := range p.missing {
		if id >= start {
			ids = append(ids, id)
		}
	}
	// These messages were explicitly filed by the user, including when the destination is Inbox.
	p.baseline = ^uint32(0)
	if err = s.download(r, c, p, ids, false, &progress{}, func(progress) {}); err != nil {
		return err
	}
	return s.finishFolders(r, true)
}

// Detach the original delivery name before draining. An IMAP DELETE of an active
// source after an empty SEARCH could otherwise destroy a concurrently delivered message.
func (s *store) drainRetired(r request, c folderServer, v retirement, dest string, destValid uint32) error {
	list, err := c.folders()
	if err != nil {
		return err
	}
	live := byRemote(list)
	old, original := live[v.remote]
	stage, staged := live[v.stage]
	if original && staged {
		return notice("На сервере вновь появилась исходная папка. Перенос приостановлен.")
	}
	if !original && !staged {
		if v.phase == 1 || !v.selectable {
			return nil
		}
		return notice("Серверная папка исчезла до переноса.")
	}
	if original {
		if v.phase == 1 || contains(systemFolders, old.Local) {
			return notice("Серверная папка изменилась.")
		}
		for _, f := range list {
			if below(f.Remote, old) {
				return notice("На сервере появилась новая подпапка. Обновите дерево.")
			}
		}
		if !v.selectable {
			if old.Selectable {
				return notice("Контейнер стал почтовой папкой. Обновите дерево.")
			}
			return c.Delete(v.remote)
		}
		snap, e := c.snapshot(v.remote)
		if e != nil {
			return e
		}
		if snap.valid != v.valid {
			return notice("UIDVALIDITY исходной папки изменилась.")
		}
		if e = c.Rename(v.remote, v.stage); e != nil {
			return e
		}
		stage = old
		stage.Remote = v.stage
	}
	if _, err = s.Exec("UPDATE folder_retire SET phase=1 WHERE job=? AND remote=?", r.Name, v.remote); err != nil {
		return err
	}
	snap, err := c.snapshot(stage.Remote)
	if err != nil {
		return err
	}
	if snap.valid != v.valid {
		return notice("UIDVALIDITY временной папки изменилась. Перенос остановлен.")
	}
	for _, uid := range snap.ids {
		dv, newUID, e := c.moveWithUID(stage.Remote, snap.valid, uid, dest)
		if e != nil {
			return e
		}
		if dv == destValid && newUID != 0 && snap.valid == v.valid {
			if _, e = s.Exec("UPDATE messages SET remote=?,valid=?,uid=? WHERE remote=? AND valid=? AND uid=?", dest, dv, newUID, v.remote, v.valid, uid); e != nil {
				return e
			}
		}
	}
	after, err := c.snapshot(stage.Remote)
	if err != nil {
		return err
	}
	if after.valid != snap.valid || len(after.ids) != 0 {
		return notice("В папке появились новые письма. Повторите перенос.")
	}
	// Leave the selected mailbox before deleting it (required by some servers).
	target, err := c.snapshot(dest)
	if err != nil {
		return err
	}
	if target.valid != destValid {
		return notice("Папка назначения изменилась.")
	}
	return c.Delete(stage.Remote)
}
