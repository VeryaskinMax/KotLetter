package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

// FolderPage uses the same local previews, search function and ordering as
// mailcore. Its desktop unread view intentionally spans folders and omits
// Spam, Trash and Drafts. Here all filters stay inside the active mailbox,
// including when cached disabled sources use the same local name.
func (m *Mailbox) FolderPage(folder, query string, unreadOnly, importantOnly bool, page int) ([]byte, error) {
	return m.SizedFolderPage(folder, query, unreadOnly, importantOnly, page, extendedSize, false)
}

// GroupedFolderPage returns one preview per conversation before pagination.
// The counter is still the number of unread messages in the source folder.
func (m *Mailbox) GroupedFolderPage(folder, query string, unreadOnly, importantOnly bool, page int) ([]byte, error) {
	return m.SizedFolderPage(folder, query, unreadOnly, importantOnly, page, extendedSize, true)
}

// SizedFolderPage controls local pagination independently of the IMAP fetch window.
func (m *Mailbox) SizedFolderPage(folder, query string, unreadOnly, importantOnly bool, page, size int, group bool) ([]byte, error) {
	if strings.TrimSpace(folder) == "" || size < 1 || size > 200 || page < 1 || page > math.MaxInt/size {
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
	// One local folder can contain several selected IMAP mailboxes. Check
	// validity for each source in the same snapshot as the unread badge.
	const source = ` FROM folders f JOIN messages m ON f.remote=m.remote AND m.valid=f.valid
        WHERE f.selected AND f.selectable AND f.present AND coalesce(m.local_override,f.local)=?`
	ctx := context.Background()
	gmail, err := hasGmailLabels(ctx, tx)
	if err != nil {
		return nil, storage
	}
	var unread int64
	var total int
	merge := gmail && folder != "Черновики"
	if merge {
		_, unread, err = gmailFolderCounts(tx, folder)
	} else {
		err = tx.QueryRow("SELECT count(*)"+source+" AND m.seen=0", folder).Scan(&unread)
	}
	if err != nil {
		return nil, storage
	}
	marshal := func(total, mailCount int, items []searchLetter) ([]byte, error) {
		return json.Marshal(map[string]any{
			"page":   map[string]any{"total": total, "mailCount": mailCount, "items": items},
			"counts": map[string]any{"unread": map[string]int64{folder: unread}},
		})
	}
	group = group && !unreadOnly && folder != "Черновики"
	if group || merge {
		r := searchRequest{Folder: folder, Query: strings.ToLower(strings.TrimSpace(query)), Important: importantOnly,
			Unread: unreadOnly, Group: group, Offset: (page - 1) * size, Limit: size}
		result, err := r.matchRows(ctx, tx, nil, gmail)
		if err != nil {
			return nil, storage
		}
		items := make([]searchLetter, len(result.Items))
		for i, item := range result.Items {
			items[i] = *item.Letter
		}
		if !group {
			result.MailCount = result.Total
		}
		return marshal(result.Total, result.MailCount, items)
	}
	where, args := source, []any{folder}
	if unreadOnly {
		where += " AND m.seen=0"
	}
	const flagged = `EXISTS (SELECT 1 FROM importance i WHERE i.message=m.id AND i.marked=1)`
	if importantOnly {
		where += " AND " + flagged
	}
	if q := strings.TrimSpace(query); q != "" {
		where += ` AND kotletter_contains(m.sender||' '||m.subject||' '||coalesce(json_extract(m.content,'$.To'),'')||' '||coalesce(json_extract(m.content,'$.CC'),'')||' '||coalesce(json_extract(m.content,'$.Body'),''),?)`
		args = append(args, strings.ToLower(q))
	}
	if err = tx.QueryRow("SELECT count(*)"+where, args...).Scan(&total); err != nil {
		return nil, storage
	}
	rows, err := tx.Query(`WITH page AS MATERIALIZED (SELECT m.id AS id`+where+`
        ORDER BY m.stamp DESC,m.id DESC LIMIT ? OFFSET ?)
        SELECT m.id,m.stamp,m.subject,coalesce(json_extract(m.content,'$.Sender'),''),
        coalesce(json_extract(m.content,'$.Address'),''),substr(coalesce(json_extract(m.content,'$.Body'),''),1,200),
        m.seen,`+flagged+`,m.pending,substr(coalesce(json_extract(m.content,'$.To'),''),1,512),`+attachmentCount+`
        FROM page p JOIN messages m ON p.id=m.id ORDER BY m.stamp DESC,m.id DESC`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, storage
	}
	defer rows.Close()
	items := []searchLetter{}
	for rows.Next() {
		var v searchLetter
		if err = rows.Scan(&v.ID, &v.Date, &v.Subject, &v.Sender, &v.Address, &v.Body, &v.Seen, &v.Flagged, &v.Pending, &v.To, &v.AttachmentCount); err != nil {
			return nil, storage
		}
		v.single(folder)
		items = append(items, v)
	}
	if rows.Err() != nil {
		return nil, storage
	}
	return marshal(total, total, items)
}
