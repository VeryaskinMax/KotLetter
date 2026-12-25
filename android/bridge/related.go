package bridge

import (
	"encoding/json"
	"errors"
	"strings"
)

type senderPage struct {
	Items []searchLetter `json:"items"`
	Total int            `json:"total"`
	Peers []string       `json:"peers"`
}

// OtherMessages mirrors the desktop related view, scoped to the exact cards
// open in this reader (Important may show only part of a conversation).
// A cursor is a timestamp and signed message ID, never an offset into a
// changing folder. Reading previews must not mark anything seen.
func (m *Mailbox) OtherMessages(id int64, cards []byte, own string, size int, beforeDate, beforeID int64) ([]byte, error) {
	var ids []int64
	if size < 1 || size > 200 || json.Unmarshal(cards, &ids) != nil || len(ids) == 0 {
		return nil, errors.New("invalid")
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	storage := errors.New("storage")
	tx, err := db.Begin()
	if err != nil {
		return nil, storage
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT m.id, json_object('Address',json_extract(m.content,'$.Address'),
        'Recipients',json_extract(m.content,'$.Recipients'),'Copies',json_extract(m.content,'$.Copies'))
        FROM messages m JOIN folders f ON f.remote=m.remote
        WHERE m.id IN (SELECT value FROM json_each(?)) AND m.thread=(SELECT thread FROM messages WHERE id=?)
        AND `+currentMessage("m", "f")+` ORDER BY m.stamp DESC, m.id DESC`, string(cards), id)
	if err != nil {
		return nil, storage
	}
	defer rows.Close()
	page := senderPage{Items: []searchLetter{}, Peers: []string{}}
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(own)): true, "": true}
	found := false
	for rows.Next() {
		var msg sourceLetter
		var raw string
		var mid int64
		if rows.Scan(&mid, &raw) != nil || json.Unmarshal([]byte(raw), &msg) != nil {
			return nil, storage
		}
		found = found || mid == id
		for _, address := range append(append(msg.Recipients, msg.Copies...), msg.Address) {
			address = strings.TrimSpace(address)
			key := strings.ToLower(address)
			if !seen[key] {
				seen[key] = true
				page.Peers = append(page.Peers, address)
			}
		}
	}
	if rows.Err() != nil {
		return nil, storage
	}
	if !found {
		return nil, errors.New("stale")
	}
	if len(page.Peers) == 0 {
		return json.Marshal(page)
	}
	peers, err := json.Marshal(page.Peers)
	if err != nil {
		return nil, storage
	}
	var stamp, cursor any
	if beforeID != 0 {
		stamp, cursor = beforeDate, beforeID
	}
	// As on the Mac, rank before applying the cursor so older replies
	// never resurface. Keep stale IMAP copies and pending moves out.
	results, err := tx.Query(`WITH ranked AS (
        SELECT m.id,m.stamp,
            row_number() OVER (PARTITION BY m.thread ORDER BY m.stamp DESC,m.id DESC) AS position,
            min(m.seen) OVER (PARTITION BY m.thread) AS seen
        FROM messages m JOIN folders f ON f.remote=m.remote
        WHERE m.thread<>(SELECT thread FROM messages WHERE id=?1)
            AND `+currentMessage("m", "f")+` AND m.pending=''
            AND coalesce(m.local_override,f.local) NOT IN ('Черновики','Отправленные')
            AND EXISTS (SELECT 1 FROM json_each(?2) a
                WHERE substr(m.sender,-(length(a.value)+1))=' '||a.value COLLATE NOCASE)
    ), batch AS MATERIALIZED (
        SELECT id, stamp, seen, count(*) OVER () AS total FROM ranked
        WHERE position=1 AND (?3 IS NULL OR (stamp,id)<(?3,?4))
        ORDER BY stamp DESC,id DESC LIMIT ?5
    )
    SELECT b.total,m.id,m.subject,b.stamp,b.seen,
        coalesce(json_extract(m.content,'$.Sender'),''),coalesce(json_extract(m.content,'$.Address'),''),
        substr(coalesce(json_extract(m.content,'$.Body'),''),1,160),coalesce(m.local_override,f.local),`+searchFlag+`,`+attachmentCount+`
    FROM batch b JOIN messages m ON m.id=b.id JOIN folders f ON f.remote=m.remote
    ORDER BY b.stamp DESC,b.id DESC`, id, string(peers), stamp, cursor, size)
	if err != nil {
		return nil, storage
	}
	defer results.Close()
	for results.Next() {
		var v searchLetter
		if results.Scan(&page.Total, &v.ID, &v.Subject, &v.Date, &v.Seen, &v.Sender, &v.Address, &v.Body, &v.LocalFolder, &v.Flagged, &v.AttachmentCount) != nil {
			return nil, storage
		}
		v.single(v.LocalFolder)
		page.Items = append(page.Items, v)
	}
	if results.Err() != nil {
		return nil, storage
	}
	return json.Marshal(page)
}
