package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

func (v *searchLetter) single(folder string) {
	v.LocalFolder, v.FromSent = folder, folder == "Отправленные"
	v.Members = []int64{v.ID}
	v.Count = 1
}

// Only SQL aliases from this package are interpolated. Retained mail from a
// previous UIDVALIDITY, a disabled mapping or a draft must never become the
// newest card simply because it shares a thread with an eligible message.
func currentMessage(msg, box string) string {
	return box + ".valid=" + msg + ".valid AND " + box + ".selected AND " + box + ".selectable AND " + box + ".present AND " +
		msg + ".id<>0 AND " + msg + ".uid BETWEEN 1 AND 4294967295 AND " + msg + ".valid BETWEEN 1 AND 4294967295 AND " +
		box + ".local<>'Черновики' AND trim(" + box + ".local)<>''"
}

func hasGmailLabels(ctx context.Context, tx *sql.Tx) (bool, error) {
	var gmail bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='index' AND name='gmail_identity')`).Scan(&gmail)
	return gmail, err
}

// mailcore assigns messages.thread on import, including late reference merges.
// Its threadKey distinguishes copies of the same card from replies. Keep the
// same identity in both the collapsed row's Count and the expanded reader.
func copyKey(alias string, gmail bool) string {
	key := "coalesce(nullif(json_extract(" + alias + ".content,'$.MessageID'),'')," + alias + ".id)"
	if gmail {
		return "json_array(" + key + "," + alias + ".stamp," + alias + ".sender," + alias + ".subject)"
	}
	return key
}

// Only matching IDs in the source folder belong to Members. As on Mac the
// newest reply anywhere in this account determines preview and order, except
// in Important where only the marked matches participate. A queued move stays
// a separate row with exactly one ID so its cancellation cannot affect others.
func (r searchRequest) conversations(ctx context.Context, tx *sql.Tx, gmail bool, visible string) (searchPage, error) {
	out := searchPage{Items: []searchHit{}}
	where, args := r.filter()
	members := `x.thread=g.thread AND x.pending='' AND ` + currentMessage("x", "xf")
	if r.Important {
		members = `x.id IN (SELECT value FROM json_each(g.ids))`
	}
	// Count files on each distinct card, including earlier replies. Copies
	// under other IMAP labels must not inflate the badge.
	cardFiles := strings.ReplaceAll(attachmentCount, "m.content", "x.content")
	// Keep text and MIME data out of the grouping pass. Only the requested page
	// needs copy resolution and aggregate read state. Prefer an exact duplicate
	// of the newest reply in the source folder when one exists.
	rows, err := tx.QueryContext(ctx, `WITH matches AS MATERIALIZED (SELECT m.id,m.stamp`+where+`),
 visible AS MATERIALIZED (`+visible+`),
 groups AS MATERIALIZED (
    SELECT m.thread,CASE WHEN m.pending<>'' THEN m.id END AS queued,
           json_group_array(m.id ORDER BY m.stamp DESC,m.id DESC) AS ids
    FROM visible v JOIN messages m ON m.id=v.id GROUP BY m.thread,queued
 ),
 latest AS (
    SELECT g.*,coalesce(g.queued,(SELECT x.id FROM messages x JOIN folders xf ON xf.remote=x.remote
      WHERE `+members+` ORDER BY x.stamp DESC,x.id DESC LIMIT 1)) AS newest FROM groups g
 ),
 recent AS MATERIALIZED (
    SELECT g.*,m.stamp AS sortDate FROM latest g JOIN messages m ON m.id=g.newest
    ORDER BY m.stamp DESC,m.id DESC LIMIT ? OFFSET ?
 ),
 page AS (
    SELECT g.*,
      coalesce((SELECT i.id FROM json_each(g.ids) j JOIN messages i ON i.id=j.value
        WHERE i.id=m.id OR `+copyKey("i", gmail)+`=`+copyKey("m", gmail)+`
        ORDER BY i.stamp DESC,i.id DESC LIMIT 1),g.newest) AS preview,
      CASE WHEN g.queued IS NOT NULL THEN m.seen ELSE
       (SELECT min(x.seen) FROM messages x JOIN folders xf ON xf.remote=x.remote WHERE `+members+`) END AS seen,
      CASE WHEN g.queued IS NOT NULL THEN 1 ELSE
       (SELECT count(DISTINCT `+copyKey("x", gmail)+`) FROM messages x JOIN folders xf ON xf.remote=x.remote WHERE `+members+`) END AS size,
      CASE WHEN g.queued IS NOT NULL THEN `+attachmentCount+` ELSE
       (SELECT coalesce(sum(files),0) FROM (
          SELECT max(`+cardFiles+`) AS files FROM messages x JOIN folders xf ON xf.remote=x.remote
          WHERE `+members+` GROUP BY `+copyKey("x", gmail)+`
       )) END AS attachments
    FROM recent g JOIN messages m ON m.id=g.newest
 )
 SELECT n.total,n.letters,p.ids,p.size,p.seen,
      EXISTS(SELECT 1 FROM json_each(p.ids) j JOIN importance i ON i.message=j.value WHERE i.marked=1),
      m.id,m.stamp,m.subject,coalesce(json_extract(m.content,'$.Sender'),''),
      coalesce(json_extract(m.content,'$.Address'),''),substr(coalesce(json_extract(m.content,'$.Body'),''),1,200),
      m.pending,coalesce(m.local_override,f.local),substr(coalesce(json_extract(m.content,'$.To'),''),1,512),coalesce(p.attachments,0)
 FROM (SELECT count(*) AS total,(SELECT count(*) FROM visible) AS letters FROM groups) n
 LEFT JOIN page p ON 1 LEFT JOIN messages m ON m.id=p.preview LEFT JOIN folders f ON f.remote=m.remote
 ORDER BY p.sortDate DESC,p.newest DESC`, append(args, r.Limit, r.Offset)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var hit searchHit
		var v searchLetter
		var ids, subject, folder, pending sql.NullString
		var count, id, stamp sql.NullInt64
		var seen sql.NullBool
		if err := rows.Scan(&out.Total, &out.MailCount, &ids, &count, &seen, &v.Flagged, &id, &stamp, &subject, &v.Sender,
			&v.Address, &v.Body, &pending, &folder, &v.To, &v.AttachmentCount); err != nil {
			return out, err
		}
		if !id.Valid {
			continue
		}
		if err := json.Unmarshal([]byte(ids.String), &v.Members); err != nil {
			return out, err
		}
		v.ID, v.Date, v.Subject, v.Seen, v.Pending = id.Int64, stamp.Int64, subject.String, seen.Bool, pending.String
		v.Count, v.LocalFolder, v.FromSent = int(count.Int64), folder.String, folder.String == "Отправленные"
		hit.Folder, hit.Letter = r.Folder, &v
		hit.Attachment = v.AttachmentCount > 0
		out.Items = append(out.Items, hit)
	}
	return out, rows.Err()
}

type outlineLetter struct {
	searchLetter
	MessageID, ParentID string
}

// ThreadOutline reads compact, chronological previews without marking any
// card seen. Prefer the requested IMAP copy, including when an older copy was
// opened from search. Loading a full card is always a separate operation.
func (m *Mailbox) ThreadOutline(id int64) ([]byte, error) {
	return m.threadOutline(id, "")
}

// ThreadSelection restricts the outline to the exact matches of an Important
// row. Filter before choosing a copy, since a newer duplicate in Sent might
// be unmarked. The SQL thread and visibility checks still apply to every ID.
func (m *Mailbox) ThreadSelection(id int64, data []byte) ([]byte, error) {
	var ids []int64
	if json.Unmarshal(data, &ids) != nil || len(ids) == 0 {
		return nil, errors.New("invalid")
	}
	return m.threadOutline(id, string(data))
}

func (m *Mailbox) threadOutline(id int64, selection string) ([]byte, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, errors.New("storage")
	}
	defer tx.Rollback()
	gmail, err := hasGmailLabels(context.Background(), tx)
	if err != nil {
		return nil, errors.New("storage")
	}
	key := copyKey("m", gmail)
	scope, args := "", []any{id}
	if selection != "" {
		scope = " AND m.id IN (SELECT value FROM json_each(?2))"
		args = append(args, selection)
	}
	rows, err := tx.Query(`WITH copies AS (
   SELECT m.id,row_number() OVER (PARTITION BY `+key+`
       ORDER BY (m.id=?1) DESC,m.stamp DESC,m.id DESC) AS pos,
       json_group_array(m.id) OVER (PARTITION BY `+key+`,coalesce(m.local_override,f.local)) AS ids
   FROM messages a JOIN messages m ON m.thread=a.thread JOIN folders f ON f.remote=m.remote
   WHERE a.id=?1 AND (m.id=a.id OR (a.pending='' AND m.pending='')) AND `+currentMessage("m", "f")+scope+`
 )
 SELECT m.id,m.stamp,m.subject,coalesce(json_extract(m.content,'$.Sender'),''),
    coalesce(json_extract(m.content,'$.Address'),''),substr(coalesce(json_extract(m.content,'$.Body'),''),1,200),
    m.seen,`+searchFlag+`,m.pending,coalesce(m.local_override,f.local),substr(coalesce(json_extract(m.content,'$.To'),''),1,512),
    coalesce(json_extract(m.content,'$.MessageID'),''),coalesce(nullif(json_extract(m.content,'$.ParentID'),''),json_extract(m.content,'$.Refs[#-1]'),''),c.ids,`+attachmentCount+`
 FROM copies c JOIN messages m ON m.id=c.id JOIN folders f ON f.remote=m.remote
 WHERE c.pos=1 ORDER BY m.stamp,m.id`, args...)
	if err != nil {
		return nil, errors.New("storage")
	}
	defer rows.Close()
	var cards []outlineLetter
	found := false
	for rows.Next() {
		var v outlineLetter
		var ids string
		if rows.Scan(&v.ID, &v.Date, &v.Subject, &v.Sender, &v.Address, &v.Body, &v.Seen, &v.Flagged, &v.Pending, &v.LocalFolder, &v.To, &v.MessageID, &v.ParentID, &ids, &v.AttachmentCount) != nil || json.Unmarshal([]byte(ids), &v.Members) != nil {
			return nil, errors.New("storage")
		}
		v.FromSent, v.Count = v.LocalFolder == "Отправленные", 1
		found = found || v.ID == id
		cards = append(cards, v)
	}
	if rows.Err() != nil {
		return nil, errors.New("storage")
	}
	if !found {
		return nil, errors.New("stale")
	}
	return json.Marshal(cards)
}
