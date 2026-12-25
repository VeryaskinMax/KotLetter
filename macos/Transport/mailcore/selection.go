package mailcore

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
)

// Gmail assigns a different UID to each label. Narrow the lookup with the
// thread index before inspecting headers. A reply or reused Message-ID alone
// must never link flags, nor should a local move reach into another folder.
const gmailCopy = `x.thread=m.thread AND x.remote<>m.remote
	AND x.stamp=m.stamp AND x.sender=m.sender AND x.subject=m.subject
	AND coalesce(x.local_override,xf.local)=coalesce(m.local_override,f.local)
	AND json_extract(x.content,'$.MessageID')=nullif(json_extract(m.content,'$.MessageID'),'')`

// Prefer the actual inbox, then a stable ID. The caller supplies the scope
// of eligible copies (for example only unread or matching search results).
const gmailPeers = ` FROM messages x INDEXED BY gmail_identity JOIN folders xf ON xf.remote=x.remote WHERE ` + gmailCopy
const gmailPreferred = gmailPeers + ` AND (lower(x.remote)='inbox',x.id) > (lower(m.remote)='inbox',m.id)`

func gmailVisible(scope string) string {
	return "NOT EXISTS (SELECT 1" + gmailPreferred + scope + ")"
}

// Dock, collapsed profiles and the cross-folder list use the same filter.
func (s *store) unreadCounts() (map[string]int, error) {
	where, args := s.pageFilter(request{UnreadOnly: true})
	rows, err := s.Query("SELECT coalesce(m.local_override,f.local),count(*)"+where+" GROUP BY 1", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err = rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		counts[name] = n
	}
	return counts, rows.Err()
}

func (s *store) folderCounts() (map[string]any, error) {
	unread, err := s.unreadCounts()
	if err != nil {
		return nil, err
	}
	var drafts int
	r := request{Folder: systemFolders[2]}
	if err = s.excludeDraftCopies(&r); err != nil {
		return nil, err
	}
	where, args := s.pageFilter(r)
	err = s.QueryRow("SELECT count(*)"+where, args...).Scan(&drafts)
	if err != nil {
		return nil, err
	}
	labels, err := s.labelCounts()
	return map[string]any{"unread": unread, "drafts": drafts, "labels": labels, "mirrored": r.mirrored}, err
}

// A local override can sit on top of the destination mailbox. In that case
// returning to the mailbox only clears the override, without an IMAP MOVE.
func moveSelection(tx *sql.Tx, ids string, target string, localOnly []string) error {
	const selected = "id IN (SELECT value FROM json_each(?1))"
	if contains(localOnly, target) {
		_, err := tx.Exec("UPDATE messages SET pending='',local_override=?2 WHERE "+selected, ids, target)
		return err
	}
	var n int
	var remote string
	if err := tx.QueryRow("SELECT count(*),coalesce(min(remote),'') FROM folders WHERE present=1 AND selected=1 AND selectable=1 AND local=?", target).Scan(&n, &remote); err != nil {
		return err
	}
	if n != 1 {
		return notice("Выберите однозначное соответствие папке назначения в настройках профиля.")
	}
	_, err := tx.Exec(`UPDATE messages SET pending=CASE WHEN remote=?2 THEN '' ELSE ?3 END,
		local_override=CASE WHEN remote=?2 THEN NULL ELSE local_override END WHERE `+selected, ids, remote, target)
	return err
}

func (s *store) mutateSelection(r request) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		if r.Action == "folderSeen" {
			_, err := tx.Exec("INSERT OR IGNORE INTO seen_queue SELECT m.id FROM messages m JOIN folders f ON m.remote=f.remote WHERE coalesce(m.local_override,f.local)=? AND seen=0", r.Folder)
			if err != nil {
				return err
			}
			_, err = tx.Exec("UPDATE messages SET seen=1 WHERE seen=0 AND coalesce(local_override,(SELECT local FROM folders WHERE remote=messages.remote))=?", r.Folder)
			return err
		}
		// json_each preserves signed 64-bit IDs, including old positive IDs.
		// The entire selection is applied atomically without a variable per row.
		ids, err := json.Marshal(r.IDs)
		if err != nil {
			return err
		}
		if r.Action == "batchMove" {
			return moveSelection(tx, string(ids), r.Target, r.LocalOnly)
		}
		selected := "SELECT value FROM json_each(?1)"
		if s.gmail {
			// Expand only read flags. Never expand a move or deletion to
			// other IMAP mailboxes on the basis of a message header.
			selected += ` UNION SELECT x.id FROM json_each(?1) j
				JOIN messages m ON m.id=j.value JOIN folders f ON f.remote=m.remote
				JOIN messages x ON x.thread=m.thread JOIN folders xf ON xf.remote=x.remote
				WHERE ` + gmailCopy
		}
		where := " WHERE id IN (" + selected + ") AND seen<>?2"
		if _, err = tx.Exec("INSERT OR IGNORE INTO seen_queue SELECT id FROM messages"+where, string(ids), r.Seen); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE messages SET seen=?2"+where, string(ids), r.Seen)
		return err
	})
}

func (s *store) selectedLetters(ids []int64, forForward bool) ([]letter, error) {
	list := make([]letter, 0, len(ids))
	if len(ids) == 0 {
		return list, nil
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// One snapshot for the entire forward. Iterate the selection so we can
	// distinguish a missing message from a repeated ID.
	content := "m.content"
	if forForward {
		// The composer quotes the plain body and attaches the original files.
		// Exclude only the unused HTML, before copying it out of SQLite.
		content = "json_remove(m.content,'$.HTML')"
	}
	rows, err := s.Query(`SELECT m.id,CAST(`+content+` AS BLOB)
		FROM json_each(?) j CROSS JOIN messages m WHERE m.id=j.value`, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw sql.RawBytes
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var m letter
		if err = json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		m.ID = id
		list = append(list, m)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(list) != len(ids) {
		return nil, sql.ErrNoRows
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Date > list[j].Date })
	return list, nil
}

type relatedCursor struct {
	Date, ID int64
}

type relatedPage struct {
	Items []letter `json:"items"`
	Total int      `json:"total"` // Includes this batch and all older results after the cursor.
}

func (s *store) related(r request) (relatedPage, error) {
	page := relatedPage{Items: []letter{}}
	if len(r.Addresses) == 0 {
		return page, nil
	}
	addresses, err := json.Marshal(r.Addresses)
	if err != nil {
		return page, err
	}
	if r.Size < 1 {
		r.Size = 20
	}
	var stamp, id any
	if r.Before != nil {
		stamp, id = r.Before.Date, r.Before.ID
	}
	// Rank the whole conversation before applying the cursor, so older replies
	// can't surface on subsequent pages. Only decode previews for this batch.
	rows, err := s.Query(`WITH ranked AS (
		SELECT m.id, m.stamp,
			row_number() OVER (PARTITION BY m.thread ORDER BY m.stamp DESC, m.id DESC) AS position,
			min(m.seen) OVER (PARTITION BY m.thread) AS seen
		FROM messages m JOIN folders f ON f.remote=m.remote
		WHERE m.thread<>(SELECT thread FROM messages WHERE id=?1)
			AND coalesce(m.local_override,f.local) NOT IN ('Черновики','Отправленные')
			AND EXISTS (SELECT 1 FROM json_each(?2) a
				WHERE substr(m.sender,-(length(a.value)+1))=' '||a.value COLLATE NOCASE)
	), batch AS MATERIALIZED (
		SELECT id, stamp, seen, count(*) OVER () AS total FROM ranked
		WHERE position=1 AND (?3 IS NULL OR (stamp,id)<(?3,?4))
		ORDER BY stamp DESC, id DESC LIMIT ?5
	)
	SELECT b.total, m.id, m.subject, b.stamp, b.seen,
		json_extract(m.content,'$.Sender'), json_extract(m.content,'$.Address'),
		substr(json_extract(m.content,'$.Body'),1,160)
	FROM batch b JOIN messages m ON m.id=b.id
	ORDER BY b.stamp DESC, b.id DESC`, r.ID, string(addresses), stamp, id, r.Size)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var m letter
		if err := rows.Scan(&page.Total, &m.ID, &m.Subject, &m.Date, &m.Seen, &m.Sender, &m.Address, &m.Body); err != nil {
			return page, err
		}
		page.Items = append(page.Items, m)
	}
	return page, rows.Err()
}

func (s *store) editLabels(r request) error {
	return transaction(s.DB, func(tx *sql.Tx) error {
		switch r.Action {
		case "deleteTag":
			_, e := tx.Exec("DELETE FROM tags WHERE name=?", r.Name)
			return e
		case "renameTag":
			name := strings.TrimSpace(r.Target)
			if name == "" {
				return notice("Введите название метки.")
			}
			if name == r.Name {
				return nil
			}
			if _, e := tx.Exec("UPDATE OR IGNORE label_palette SET name=? WHERE name=?", name, r.Name); e != nil {
				return e
			}
			if _, e := tx.Exec("INSERT OR IGNORE INTO tags SELECT message,? FROM tags WHERE name=?", name, r.Name); e != nil {
				return e
			}
			_, e := tx.Exec("DELETE FROM tags WHERE name=?", r.Name)
			return e
		default:
			if _, e := tx.Exec("DELETE FROM tags WHERE message=?", r.ID); e != nil {
				return e
			}
			for _, tag := range r.Labels {
				tag = strings.TrimSpace(tag)
				if tag != "" {
					if _, e := tx.Exec("INSERT OR IGNORE INTO tags VALUES(?,?)", r.ID, tag); e != nil {
						return e
					}
				}
			}
			return nil
		}
	})
}

type labelInfo struct{ Count, Color int }

func (s *store) labelCounts() (map[string]labelInfo, error) {
	var missing bool
	if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM tags t WHERE NOT EXISTS(SELECT 1 FROM label_palette p WHERE p.name=t.name))").Scan(&missing); err != nil {
		return nil, err
	}
	if missing {
		if _, e := s.Exec("INSERT OR IGNORE INTO label_palette(name) SELECT name FROM tags GROUP BY name ORDER BY min(rowid)"); e != nil {
			return nil, e
		}
	}
	rows, e := s.Query("SELECT t.name,count(*),p.rowid-1 FROM tags t JOIN label_palette p USING(name) GROUP BY t.name")
	if e != nil {
		return nil, e
	}
	defer rows.Close()

	labels := map[string]labelInfo{}
	for rows.Next() {
		var name string
		var info labelInfo
		if e = rows.Scan(&name, &info.Count, &info.Color); e != nil {
			return nil, e
		}
		labels[name] = info
	}
	return labels, rows.Err()
}
