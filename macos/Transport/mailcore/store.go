package mailcore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mattn/go-sqlite3"
)

func init() {
	sql.Register("kotletter-sqlite3", &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		return conn.RegisterFunc("kotletter_contains", func(value, lowerQuery string) bool { return strings.Contains(strings.ToLower(value), lowerQuery) }, true)
	}})
}

type store struct {
	*sql.DB
	volume, files *os.Root
	dir           string
	draftDir      string
	gmail         bool
}

var profileKey = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

func openStore(r request) (*store, error) {
	if r.Profile == "." || r.Profile == ".." || !profileKey.MatchString(r.Profile) || !filepath.IsAbs(r.Root) || !filepath.IsAbs(r.Attachments) {
		return nil, notice("Некорректный путь к локальной почте.")
	}
	dir := filepath.Join(r.Attachments, r.Profile)
	mail := filepath.Join(r.Root, "mail")
	// SQLite-only actions must work offline without even creating the attachment folder.
	s := &store{dir: dir, draftDir: filepath.Join(r.Root, "settings", r.Profile)}
	if err := s.openAttachments(r); err != nil {
		return nil, err
	}
	defer func() {
		if s.DB == nil {
			s.closeAttachments()
		}
	}()
	if err := os.MkdirAll(mail, 0700); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(mail, r.Profile+".sqlite")}
	db, err := sql.Open("kotletter-sqlite3", u.String()+"?_journal_mode=WAL&_busy_timeout=10000&_foreign_keys=on&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS folders(remote TEXT PRIMARY KEY,local TEXT NOT NULL,delimiter TEXT NOT NULL,selectable INTEGER NOT NULL,selected INTEGER NOT NULL,present INTEGER DEFAULT 1,valid INTEGER DEFAULT 0,baseline INTEGER DEFAULT 0);
 CREATE TABLE IF NOT EXISTS folder_change(id INTEGER PRIMARY KEY CHECK(id=1),src TEXT,dest TEXT,local TEXT,valid INTEGER,renames TEXT);
 CREATE TABLE IF NOT EXISTS folder_routes(source TEXT PRIMARY KEY,target TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS folder_retire_jobs(job TEXT PRIMARY KEY,dest TEXT,destvalid INTEGER,first_uid INTEGER,complete INTEGER DEFAULT 0);
 CREATE TABLE IF NOT EXISTS folder_retire(job TEXT,remote TEXT,stage TEXT,valid INTEGER,was_selected INTEGER,phase INTEGER DEFAULT 0,PRIMARY KEY(job,remote));
 CREATE TABLE IF NOT EXISTS label_palette(name TEXT UNIQUE NOT NULL);
 CREATE TABLE IF NOT EXISTS move_scan(remote TEXT PRIMARY KEY,valid INTEGER NOT NULL,first_uid INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS offline_mailboxes(remote TEXT PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS discarded_files(key TEXT PRIMARY KEY NOT NULL);
 CREATE TABLE IF NOT EXISTS initial_import(id INTEGER PRIMARY KEY CHECK(id=1));
 CREATE TABLE IF NOT EXISTS draft_links(
   key TEXT PRIMARY KEY, remote TEXT NOT NULL, valid INTEGER NOT NULL, uid INTEGER NOT NULL,
   digest TEXT NOT NULL DEFAULT '', pending_mid TEXT NOT NULL DEFAULT '', pending_uid INTEGER NOT NULL DEFAULT 0, pending_digest TEXT NOT NULL DEFAULT '',
   retire INTEGER NOT NULL DEFAULT 0);
 CREATE UNIQUE INDEX IF NOT EXISTS draft_identity ON draft_links(remote,valid,uid) WHERE uid>0;
 CREATE TABLE IF NOT EXISTS skipped_fetch(remote TEXT NOT NULL, valid INTEGER NOT NULL, uid INTEGER NOT NULL, refused_at INTEGER NOT NULL, PRIMARY KEY(remote,valid,uid)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS inventory(remote TEXT PRIMARY KEY, history INTEGER NOT NULL, incoming INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY,remote TEXT NOT NULL,valid INTEGER NOT NULL,uid INTEGER NOT NULL,thread TEXT NOT NULL,stamp INTEGER NOT NULL,sender TEXT NOT NULL,subject TEXT NOT NULL,seen INTEGER NOT NULL,content TEXT NOT NULL,local_override TEXT, pending TEXT NOT NULL DEFAULT '',UNIQUE(remote,valid,uid));
 CREATE INDEX IF NOT EXISTS message_placement ON messages(local_override,remote);
 CREATE INDEX IF NOT EXISTS message_order ON messages(remote,stamp DESC);
 CREATE INDEX IF NOT EXISTS message_sync_state ON messages(remote,valid,uid,seen,coalesce(json_extract(content,'$.Version'),0));
 CREATE INDEX IF NOT EXISTS message_unread ON messages(remote,local_override) WHERE seen=0;
 CREATE INDEX IF NOT EXISTS message_chronology ON messages(stamp DESC,id DESC);
 CREATE INDEX IF NOT EXISTS message_threads ON messages(thread);
 CREATE TABLE IF NOT EXISTS links(ref TEXT PRIMARY KEY,thread TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS link_threads ON links(thread);
 CREATE TABLE IF NOT EXISTS importance(message INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,marked INTEGER NOT NULL,dirty INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS seen_queue(message INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE);
 CREATE TABLE IF NOT EXISTS tags(message INTEGER REFERENCES messages(id) ON DELETE CASCADE,name TEXT NOT NULL,PRIMARY KEY(message,name));
 CREATE TABLE IF NOT EXISTS mailings(job TEXT PRIMARY KEY, created INTEGER NOT NULL, sender TEXT NOT NULL, subject TEXT NOT NULL, delay INTEGER NOT NULL, template BLOB);
 CREATE TABLE IF NOT EXISTS mailing_titles(job TEXT PRIMARY KEY REFERENCES mailings ON DELETE CASCADE,title TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS mailing_items(job TEXT NOT NULL REFERENCES mailings ON DELETE CASCADE, pos INTEGER NOT NULL, name TEXT NOT NULL, address TEXT NOT NULL COLLATE NOCASE, state TEXT NOT NULL DEFAULT 'ready', mid TEXT UNIQUE, issue TEXT NOT NULL DEFAULT '', PRIMARY KEY(job,pos), UNIQUE(job,address));
 CREATE TABLE IF NOT EXISTS mailing_files(job TEXT NOT NULL REFERENCES mailings ON DELETE CASCADE, path TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(job,path));
 `)
	gmail := gmailIMAP(r.Endpoint.Host)
	if err == nil && gmail {
		// Keep Message-ID in the index. Reading it from the full MIME JSON
		// for every label on every page would reparse the entire mailbox.
		_, err = db.Exec(`CREATE INDEX IF NOT EXISTS gmail_identity ON messages(
			thread,stamp,json_extract(content,'$.MessageID'),remote,local_override,sender,subject,seen)`)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	s.DB, s.gmail = db, gmail
	return s, nil
}
func transaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *store) catalog(list []folder, confirm bool) error {
	return s.updateCatalog(list, confirm, false)
}
func (s *store) updateCatalog(list []folder, confirm, initial bool) error {
	return s.saveCatalog(list, confirm, initial, nil, nil)
}
func (s *store) saveCatalog(list []folder, confirm, initial bool, keep, discard []string) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		if initial {
			if _, e := tx.Exec("INSERT OR IGNORE INTO initial_import VALUES(1)"); e != nil {
				return e
			}
		}
		names := make([]string, len(list))
		for i, f := range list {
			names[i] = f.Remote
		}
		live, err := json.Marshal(names)
		if err != nil {
			return err
		}
		if _, e := tx.Exec("UPDATE folders SET present=0 WHERE present=1 AND remote NOT IN (SELECT value FROM json_each(?))", string(live)); e != nil {
			return e
		}
		for _, f := range list {
			if strings.TrimSpace(f.Local) == "" {
				return notice("Укажите локальную папку.")
			}
			selected := confirm && f.Selectable && f.Selected
			query := `INSERT INTO folders(remote,local,delimiter,selectable,selected) VALUES(?,?,?,?,?) ON CONFLICT(remote) DO UPDATE SET present=1,delimiter=excluded.delimiter,selectable=excluded.selectable`
			if confirm {
				query += ",local=excluded.local,selected=excluded.selected"
			} else {
				query += " WHERE present<>1 OR delimiter<>excluded.delimiter OR selectable<>excluded.selectable"
			}
			if _, e := tx.Exec(query, f.Remote, f.Local, f.Delimiter, f.Selectable, selected); e != nil {
				return e
			}
		}
		if confirm {
			return saveFolderRetention(tx, list, keep, discard)
		}
		return nil
	})
}

// Inventory records the last server snapshot, including messages not yet
// downloaded. A missing snapshot is different from an empty folder.
func (s *store) folderSettings() (map[string]any, error) {
	list, err := s.folders()
	if err != nil {
		return nil, err
	}
	rows, err := s.Query(`SELECT remote, history + incoming FROM inventory
		JOIN folders USING(remote) WHERE present AND selectable`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		counts[name] = n
	}
	return map[string]any{"folders": list, "counts": counts}, rows.Err()
}

func (s *store) folders() ([]folder, error) {
	rows, e := s.Query("SELECT remote,local,delimiter,selectable,selected FROM folders WHERE present=1 ORDER BY lower(remote)!='inbox',remote")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []folder{}
	for rows.Next() {
		var f folder
		if e = rows.Scan(&f.Remote, &f.Local, &f.Delimiter, &f.Selectable, &f.Selected); e != nil {
			return nil, e
		}
		list = append(list, f)
	}
	return list, rows.Err()
}
func (s *store) insert(f folder, valid, uid uint32, m letter, pending, local string) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		if err := insertLetter(tx, f, valid, uid, m, pending, local); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM skipped_fetch WHERE remote=? AND valid=? AND uid=?", f.Remote, valid, uid)
		return err
	})
}
func insertLetter(tx *sql.Tx, f folder, valid, uid uint32, m letter, pending, local string) error {
	if local == "" {
		var routed string
		err := tx.QueryRow("SELECT target FROM folder_routes WHERE source=?", f.Local).Scan(&routed)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			local = routed
		}
	}
	refs := append([]string{}, m.Refs...)
	if m.MessageID != "" {
		refs = append(refs, m.MessageID)
	}
	// A draft reply belongs in its editor, never in the reader's conversation.
	if f.Local == systemFolders[2] {
		refs = nil
	}
	identity := fmt.Sprintf("uid:%s:%d:%d", f.Remote, valid, uid)
	// An outstanding selection must never refer to a replacement mailbox after
	// expunge or UIDVALIDITY rollover. Legacy row IDs occupy the positive range.
	digest := sha256.Sum256([]byte(identity))
	id := int64(binary.BigEndian.Uint64(digest[:8]) | (uint64(1) << 63))
	thread := identity
	if len(refs) > 0 {
		thread = refs[0]
	}
	// A later message can connect two previously independent conversations.
	for _, ref := range refs {
		var other string
		e := tx.QueryRow("SELECT thread FROM links WHERE ref=?", ref).Scan(&other)
		if e != nil && e != sql.ErrNoRows {
			return e
		}
		if e == nil && other != thread {
			if _, e = tx.Exec("UPDATE messages SET thread=? WHERE thread=?", thread, other); e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE links SET thread=? WHERE thread=?", thread, other); e != nil {
				return e
			}
		}
		if _, e = tx.Exec("INSERT OR REPLACE INTO links VALUES(?,?)", ref, thread); e != nil {
			return e
		}
	}
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content,pending,local_override) VALUES(?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,'')) ON CONFLICT(remote,valid,uid) DO UPDATE SET content=excluded.content", id, f.Remote, valid, uid, thread, m.Date, m.Sender+" "+m.Address, m.Subject, m.Seen, string(b), pending, local)
	if e == nil && m.Flagged {
		_, e = tx.Exec("INSERT OR IGNORE INTO importance SELECT id,1,0 FROM messages WHERE remote=? AND valid=? AND uid=?", f.Remote, valid, uid)
	}
	return e
}

// Drafts have their own reconciliation by explicit draft links.
// A cleared query must never broaden a list or bulk selection.
func (r request) searchesProfile() bool {
	return r.AllFolders && r.Query != ""
}

func (s *store) mergeLabels(r request) bool {
	return s.gmail && (r.searchesProfile() || r.UnreadOnly || r.Tag != "" || r.Folder != systemFolders[2])
}

func (s *store) pageFilter(r request) (string, []any) {
	// Folder membership is independent of grouping. Only the conversation
	// preview and reader look up related messages in other folders.
	filter := `(m.local_override=?1 OR (m.local_override IS NULL AND
		m.remote IN (SELECT remote FROM folders WHERE local=?1)))`
	args := []any{r.Folder}
	if r.searchesProfile() {
		filter, args = "1", nil
		if r.Action == "folderIDs" {
			// Drafts have a separate editor and deletion workflow.
			filter, args = "coalesce(m.local_override,f.local)<>?", []any{systemFolders[2]}
		}
	} else if r.UnreadOnly {
		filter = "m.seen=0 AND coalesce(m.local_override,f.local) NOT IN (?,?,?)"
		args = []any{systemFolders[2], systemFolders[3], systemFolders[4]}
	} else if r.Tag != "" {
		filter = "EXISTS(SELECT 1 FROM tags WHERE message=m.id AND name=?)"
		args = []any{r.Tag}
	}
	const source = " FROM messages m JOIN folders f ON m.remote=f.remote WHERE "
	where := source + filter
	if r.hiddenDrafts != "" {
		where += " AND m.id NOT IN (SELECT value FROM json_each(?))"
		args = append(args, r.hiddenDrafts)
	}
	if r.ImportantOnly {
		where += " AND EXISTS (SELECT 1 FROM importance i WHERE i.message=m.id AND i.marked=1)"
	}
	if r.Query != "" {
		where += " AND kotletter_contains(m.sender||' '||m.subject||' '||coalesce(json_extract(m.content,'$.To'),'')||' '||coalesce(json_extract(m.content,'$.CC'),'')||' '||coalesce(json_extract(m.content,'$.Body'),''),?)"
		args = append(args, strings.ToLower(r.Query))
	}
	if s.mergeLabels(r) {
		if r.Tag != "" || r.Query != "" || r.ImportantOnly {
			// Filter first. A tag, flag or searchable body can exist on just
			// one label. Evaluate the text predicate once for both sides.
			where = source + "m.id IN (WITH matches AS MATERIALIZED (SELECT m.id" + where +
				") SELECT m.id" + source + "m.id IN (SELECT id FROM matches) AND " +
				gmailVisible(" AND x.id IN (SELECT id FROM matches)") + ")"
		} else if r.UnreadOnly {
			where += " AND " + gmailVisible(" AND x.seen=0")
		} else {
			where = " FROM messages m INDEXED BY gmail_identity JOIN folders f ON m.remote=f.remote WHERE " +
				filter + " AND " + gmailVisible("")
		}
	}
	return where, args
}

// Return the zero-based position in the ordinary folder list. A grouped row
// sorts by the newest member of its conversation, including other folders.
func (s *store) locate(r request) (any, error) {
	var thread string
	err := s.QueryRow("SELECT coalesce(m.local_override,f.local),m.thread FROM messages m JOIN folders f USING(remote) WHERE m.id=?", r.ID).Scan(&r.Folder, &thread)
	if err != nil {
		return nil, err
	}
	if s.gmail && r.Folder != systemFolders[2] {
		// Related mail can refer to a label hidden in the destination list.
		err = s.QueryRow("SELECT coalesce((SELECT x.id"+gmailPreferred+
			" ORDER BY lower(x.remote)='inbox' DESC,x.id DESC LIMIT 1),m.id) FROM messages m JOIN folders f USING(remote) WHERE m.id=?", r.ID).Scan(&r.ID)
		if err != nil {
			return nil, err
		}
	}
	r.Tag, r.Query, r.ImportantOnly, r.UnreadOnly = "", "", false, false
	where, args := s.pageFilter(r)
	ordered := "SELECT m.id AS target, row_number() OVER (ORDER BY m.stamp DESC,m.id DESC)-1 AS position" + where
	var target any = r.ID
	if r.Group {
		ordered = "WITH members AS (SELECT DISTINCT m.thread" + where + "), latest AS (SELECT thread,(SELECT id FROM messages x WHERE x.thread=g.thread ORDER BY x.stamp DESC,x.id DESC LIMIT 1) AS id FROM members g) SELECT l.thread AS target,row_number() OVER (ORDER BY m.stamp DESC,m.id DESC)-1 AS position FROM latest l JOIN messages m USING(id)"
		target = thread
	}
	var position int
	err = s.QueryRow("SELECT position FROM ("+ordered+") WHERE target=?", append(args, target)...).Scan(&position)
	return map[string]any{"folder": r.Folder, "position": position, "id": r.ID}, err
}
func (s *store) page(r request) (any, error) {
	if err := s.excludeDraftCopies(&r); err != nil {
		return nil, err
	}
	if r.UnreadOnly {
		// Each row contributes exactly one to the badge, even in a thread
		// with newer read messages or copies in excluded folders.
		r.Group = false
		r.LocalDraftCount = 0
	}
	if r.Size <= 0 || r.Size > 200 {
		r.Size = 100
	}
	if r.Page < 1 {
		r.Page = 1
	}
	count := "count(*)"
	if r.Group {
		count = "count(DISTINCT m.thread)"
	}
	where, args := s.pageFilter(r)
	var total, mailCount int
	if r.Query != "" || (s.mergeLabels(r) && !r.UnreadOnly) {
		// Evaluate search and label resolution once. Only row IDs cross the two queries,
		// even for messages containing large HTML documents.
		var matches string
		if err := s.QueryRow("SELECT "+count+",count(*),json_group_array(m.id)"+where, args...).Scan(&total, &mailCount, &matches); err != nil {
			return nil, err
		}
		where = " FROM messages m WHERE m.id IN (SELECT value FROM json_each(?))"
		args = []any{matches}
	} else if err := s.QueryRow("SELECT "+count+",count(*)"+where, args...).Scan(&total, &mailCount); err != nil {
		return nil, err
	}
	offset, limit := (r.Page-1)*r.Size, r.Size*max(1, r.PageCount)
	var localStart, localCount int
	if (r.searchesProfile() || r.Folder == systemFolders[2]) && r.Tag == "" && !r.ImportantOnly && !r.UnreadOnly && len(r.DraftTimes) > 0 {
		times, err := json.Marshal(r.DraftTimes)
		if err != nil {
			return nil, err
		}
		// Merge timestamps before pagination. Keep large draft content out of SQLite.
		query := "WITH entries AS (SELECT m.stamp AS t,0 AS local" + where + " UNION ALL SELECT value,1 FROM json_each(?)), ranked AS (SELECT local,row_number() OVER (ORDER BY t DESC,local DESC) AS pos FROM entries) SELECT count(*) FILTER(WHERE pos<=?),count(*) FILTER(WHERE pos>? AND pos<=?) FROM ranked WHERE local=1"
		if err = s.QueryRow(query, append(args, string(times), offset, offset, offset+limit)...).Scan(&localStart, &localCount); err != nil {
			return nil, err
		}
		offset -= localStart
		limit -= localCount
	} else if r.Folder == systemFolders[2] && r.Tag == "" && r.LocalDraftCount > 0 && !r.ImportantOnly {
		limit -= min(limit, max(0, r.LocalDraftCount-offset))
		offset = max(0, offset-r.LocalDraftCount)
	}
	// Resolve ordering and membership before decoding message content for the requested page.
	cte := "WITH page AS MATERIALIZED (SELECT m.id AS preview,json_array(m.id) AS ids,m.seen AS thread_seen,1 AS thread_size,m.stamp AS sortStamp,m.id AS sortID" + where + " ORDER BY m.stamp DESC,m.id DESC LIMIT ? OFFSET ?) "
	if r.Group {
		members := "x.thread=g.thread"
		all := "x.thread=l.thread"
		if r.ImportantOnly {
			members = "x.id IN (SELECT value FROM json_each(g.ids))"
			all = "x.id IN (SELECT value FROM json_each(l.ids))"
		}
		cte = "WITH groups AS (SELECT m.thread,json_group_array(m.id) AS ids" + where + " GROUP BY m.thread)," +
			`latest AS (SELECT g.thread,g.ids,(SELECT id FROM messages x WHERE ` + members + ` ORDER BY x.stamp DESC,x.id DESC LIMIT 1) AS preview FROM groups g),
          recent AS MATERIALIZED (SELECT l.* FROM latest l JOIN messages m ON m.id=l.preview ORDER BY m.stamp DESC,m.id DESC LIMIT ? OFFSET ?),
          page AS (SELECT coalesce((SELECT i.id FROM json_each(l.ids) j JOIN messages i ON i.id=j.value
                      WHERE i.id=m.id OR ` + s.threadKey("i") + "=" + s.threadKey("m") + `
                      ORDER BY i.stamp DESC,i.id DESC LIMIT 1),l.preview) AS preview,l.ids,m.stamp AS sortStamp,m.id AS sortID,
                   (SELECT min(seen) FROM messages x WHERE ` + all + `) AS thread_seen,
                   (SELECT count(DISTINCT ` + s.threadKey("x") + `) FROM messages x WHERE ` + all + `) AS thread_size
                   FROM recent l JOIN messages m ON m.id=l.preview) `
	}
	// Keep folder-wide actions scoped to g.ids. Clicking an individual thread
	// selects its displayed conversation, including replies in other folders.
	threadIDs := "NULL"
	if r.Group && !r.ImportantOnly {
		threadIDs = "(CASE WHEN g.thread_size>1 THEN (SELECT json_group_array(x.id) FROM messages x WHERE x.thread=m.thread) END)"
		if s.gmail {
			threadIDs = "(CASE WHEN g.thread_size>1 THEN (SELECT json_group_array(m.id) FROM messages m JOIN folders f USING(remote) WHERE m.thread=(SELECT thread FROM messages WHERE id=g.preview) AND " + gmailVisible("") + ") END)"
		}
	}
	seen := "g.thread_seen"
	if s.mergeLabels(r) && !r.Group && !r.UnreadOnly {
		// Snapshots of different labels can arrive at different times.
		seen += " AND NOT EXISTS (SELECT 1" + gmailPeers + " AND x.seen=0)"
	}
	rows, e := s.Query(cte+`SELECT m.id,m.subject,m.stamp,`+seen+`,g.ids,`+threadIDs+`,EXISTS(SELECT 1 FROM json_each(g.ids) j JOIN importance i ON j.value=i.message WHERE i.marked=1),json_extract(m.content,'$.Sender'),json_extract(m.content,'$.Address'),
      substr(json_extract(m.content,'$.Body'),1,200),coalesce(json_array_length(m.content,'$.Files'),0)>0,
      (SELECT json_group_array(name) FROM tags WHERE message=m.id),g.thread_size,f.local='Отправленные',coalesce(json_extract(m.content,'$.To'),''),coalesce(json_extract(m.content,'$.CC'),''),
      coalesce(nullif(json_extract(m.content,'$.ParentID'),''),json_extract(m.content,'$.Refs[#-1]'),''),coalesce(m.local_override,f.local)
      FROM page g JOIN messages m ON m.id=g.preview JOIN folders f ON m.remote=f.remote ORDER BY g.sortStamp DESC,g.sortID DESC`, append(args, limit, offset)...)

	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []letter{}
	for rows.Next() {
		var m letter
		var ids, tags string
		var threadIDs sql.NullString
		if e = rows.Scan(&m.ID, &m.Subject, &m.Date, &m.Seen, &ids, &threadIDs, &m.Flagged, &m.Sender, &m.Address, &m.Body, &m.HasFiles, &tags, &m.Count, &m.FromSent, &m.To, &m.CC, &m.ParentID, &m.LocalFolder); e != nil {
			return nil, e
		}
		if !r.UnreadOnly && !r.searchesProfile() {
			m.LocalFolder = ""
		}
		if e = json.Unmarshal([]byte(ids), &m.Members); e != nil {
			return nil, e
		}
		if threadIDs.Valid {
			if e = json.Unmarshal([]byte(threadIDs.String), &m.ThreadMembers); e != nil {
				return nil, e
			}
		}
		if e = json.Unmarshal([]byte(tags), &m.Tags); e != nil {
			return nil, e
		}
		if addresses, err := mail.ParseAddressList(m.To); err == nil && len(addresses) > 0 {
			m.Recipients = []string{addresses[0].Address}
			names := make([]string, 0, len(addresses))
			for _, address := range addresses {
				name := address.Name
				if name == "" {
					name = address.Address
				}
				names = append(names, name)
			}
			m.To = strings.Join(names, ", ")
		}
		list = append(list, m)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	missing := 0
	if r.Query == "" && r.Tag == "" && !r.ImportantOnly && !r.UnreadOnly {
		e = s.QueryRow(`SELECT coalesce(sum(
          CASE WHEN f.local=?1 THEN max(0,i.history-
          (SELECT count(*) FROM skipped_fetch k WHERE k.remote=f.remote AND k.valid=f.valid AND (lower(f.remote)!='inbox' OR k.uid<=f.baseline))-
          (SELECT count(*) FROM messages m WHERE m.remote=f.remote AND m.valid=f.valid AND (lower(f.remote)!='inbox' OR m.uid<=f.baseline))) ELSE 0 END +
          CASE WHEN ?1='Входящие' AND lower(f.remote)='inbox' THEN max(0,i.incoming-
          (SELECT count(*) FROM skipped_fetch k WHERE k.remote=f.remote AND k.valid=f.valid AND k.uid>f.baseline)-
          (SELECT count(*) FROM messages m WHERE m.remote=f.remote AND m.valid=f.valid AND m.uid>f.baseline)) ELSE 0 END),0)
          FROM folders f JOIN inventory i USING(remote) WHERE f.selected AND f.present AND f.selectable`, r.Folder).Scan(&missing)
	}
	result := map[string]any{"items": list, "total": total, "mailCount": mailCount, "remaining": missing}
	if len(r.DraftTimes) > 0 {
		result["localStart"], result["localCount"] = localStart, localCount
	}
	if r.UnreadOnly && len(r.IDs) > 0 {
		// A sync can mark selected messages read on any page. Exclude them
		// from subsequent bulk actions without dropping selections on other pages.
		ids, err := json.Marshal(r.IDs)
		if err != nil {
			return nil, err
		}
		var removed string
		err = s.QueryRow("SELECT json_group_array(value) FROM (SELECT value FROM json_each(?) EXCEPT SELECT m.id"+where+")",
			append([]any{string(ids)}, args...)...).Scan(&removed)
		if err != nil {
			return nil, err
		}
		result["removedSelection"] = json.RawMessage(removed)
	}
	return result, e
}

// Opening a reply draft must not mark the original as read. Its local ID is
// the draft key; Message-ID also finds another copy after a server move.
func (s *store) draftOriginal(id int64, parent string) ([]letter, error) {
	var raw string
	err := s.QueryRow("SELECT content FROM messages WHERE id=? AND (?='' OR json_extract(content,'$.MessageID')=?)", id, parent, parent).Scan(&raw)
	if err == sql.ErrNoRows && parent != "" {
		err = s.QueryRow("SELECT id,content FROM messages WHERE thread=(SELECT thread FROM links WHERE ref=?) AND json_extract(content,'$.MessageID')=? ORDER BY stamp DESC,id DESC LIMIT 1", parent, parent).Scan(&id, &raw)
	}
	if err == sql.ErrNoRows {
		return []letter{}, nil
	}
	if err != nil {
		return nil, err
	}
	var msg letter
	if err = json.Unmarshal([]byte(raw), &msg); err != nil {
		return nil, err
	}
	msg.ID = id
	return []letter{msg}, nil
}

// Some senders reuse Message-ID for different letters. Keep the thread
// counter, preview and expanded cards consistent with the folder list.
func (s *store) threadKey(alias string) string {
	key := "coalesce(nullif(json_extract(" + alias + ".content,'$.MessageID'),'')," + alias + ".id)"
	if s.gmail {
		return "json_array(" + key + "," + alias + ".stamp," + alias + ".sender," + alias + ".subject)"
	}
	return key
}

// The reader and the outline use the same representative for duplicate mailbox copies.
func (s *store) threadCopies(limited, includeIDs bool) string {
	source := " FROM messages m"
	scope := "m.thread=(SELECT thread FROM messages WHERE id=?1)"
	if limited {
		scope += " AND m.id IN (SELECT value FROM json_each(?2))"
	} else if s.gmail && includeIDs {
		// Do not reintroduce hidden UIDs in the expanded checkboxes.
		source += " JOIN folders f ON f.remote=m.remote"
		scope += " AND " + gmailVisible("")
	}
	partition := "PARTITION BY " + s.threadKey("m")
	columns := ""
	if includeIDs {
		columns = ",json_group_array(m.id) OVER (" + partition + ") AS ids"
	}
	return "WITH copies AS (SELECT m.id,row_number() OVER (" + partition +
		" ORDER BY (m.id=?1) DESC,m.stamp DESC,m.id DESC) AS position" + columns + source + " WHERE " + scope + ") "
}

func (s *store) threadOutline(r request) ([]letter, error) {
	args := []any{r.ID}
	if r.ImportantOnly {
		ids, err := json.Marshal(r.IDs)
		if err != nil {
			return nil, err
		}
		args = append(args, string(ids))
	}
	rows, err := s.Query(s.threadCopies(r.ImportantOnly, true)+`SELECT m.id,m.stamp,m.seen,c.ids,
      json_extract(m.content,'$.Sender'),json_extract(m.content,'$.Address'),
      substr(json_extract(m.content,'$.Body'),1,200),f.local='Отправленные'
      FROM copies c JOIN messages m USING(id) JOIN folders f USING(remote)
      WHERE c.position=1 ORDER BY m.stamp,m.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []letter{}
	for rows.Next() {
		var m letter
		var ids string
		if err = rows.Scan(&m.ID, &m.Date, &m.Seen, &ids, &m.Sender, &m.Address, &m.Body, &m.FromSent); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(ids), &m.Members); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func (s *store) read(id int64) ([]letter, error) {
	return s.readThread(id, false)
}

// Keep the headers required for reply addressing, parent links and previews.
// The full body and attachment list belong to an expanded card only.
const collapsedContent = `json_object(
  'BodyDeferred',json('true'),
  'Sender',json_extract(m.content,'$.Sender'),'Address',json_extract(m.content,'$.Address'),
  'Subject',json_extract(m.content,'$.Subject'),'To',json_extract(m.content,'$.To'),
  'CC',json_extract(m.content,'$.CC'),'MessageID',json_extract(m.content,'$.MessageID'),
  'ParentID',coalesce(nullif(json_extract(m.content,'$.ParentID'),''),json_extract(m.content,'$.Refs[#-1]')),
  'Date',m.stamp,'Body',substr(ltrim(json_extract(m.content,'$.Body'),char(9,10,13,32)),1,512))`

const cardState = `,m.seen,EXISTS(SELECT 1 FROM importance WHERE message=m.id AND marked=1),
  (f.local='Отправленные'),(SELECT json_group_array(name) FROM tags WHERE message=m.id),coalesce(m.local_override,f.local) `

func (s *store) readThread(id int64, compact bool) ([]letter, error) {
	content := "m.content"
	if compact {
		// Choose the latest *after* deduplication. The selected mailbox copy
		// can be older than a duplicate in Sent.
		content = `CASE WHEN m.id=?1 OR m.id=(SELECT x.id FROM copies d JOIN messages x ON x.id=d.id
		  WHERE d.position=1 ORDER BY x.stamp DESC,x.id DESC LIMIT 1)
		  THEN m.content ELSE ` + collapsedContent + ` END`
	}
	return s.readCards(s.threadCopies(false, false)+"SELECT m.id,CAST("+content+" AS BLOB)"+cardState+`
      FROM copies c JOIN messages m ON m.id=c.id JOIN folders f ON f.remote=m.remote
      WHERE c.position=1 ORDER BY m.stamp,m.id`, id)
}

// Reading a collapsed card must not implicitly mark it as read.
func (s *store) readMessage(id int64) ([]letter, error) {
	return s.readCards("SELECT m.id,CAST(m.content AS BLOB)"+cardState+
		"FROM messages m JOIN folders f ON f.remote=m.remote WHERE m.id=?1", id)
}

func (s *store) readCards(query string, id int64) ([]letter, error) {
	rows, e := s.Query(query, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []letter{}
	for rows.Next() {
		var key int64
		var raw sql.RawBytes
		var tags, folder string
		var seen, flagged, fromSent bool
		if e = rows.Scan(&key, &raw, &seen, &flagged, &fromSent, &tags, &folder); e != nil {
			return nil, e
		}
		var m letter
		if e = json.Unmarshal(raw, &m); e != nil {
			return nil, e
		}
		m.ID = key
		m.LocalFolder = folder
		m.FromSent = fromSent
		m.Recipients = mailAddresses(m.To)
		m.Copies = mailAddresses(m.CC)
		m.Seen = seen
		m.Flagged = flagged
		if e = json.Unmarshal([]byte(tags), &m.Tags); e != nil {
			return nil, e
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

func mailAddresses(header string) []string {
	list, _ := mail.ParseAddressList(header)
	addresses := make([]string, 0, len(list))
	for _, entry := range list {
		addresses = append(addresses, entry.Address)
	}
	return addresses
}
