package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// MailSearch is a single cancellable query against one existing account.
// Opening the normal Mailbox prepares INBOX and can modify the cache.
type MailSearch struct {
	root    string
	ctx     context.Context
	cancel  context.CancelFunc
	started atomic.Bool
}

func NewMailSearch(filesDir, profileID string) (*MailSearch, error) {
	m, err := ExistingAccount(filesDir, profileID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &MailSearch{root: m.root, ctx: ctx, cancel: cancel}, nil
}

// Cancel may race with Run, including before the first SQLite statement.
func (s *MailSearch) Cancel() {
	s.cancel()
}

type searchRequest struct {
	Query, From, To, Subject, Folder      string
	Since, Until                          *int64
	Unread, Important, Attachments, Group bool
	Offset, Limit                         int
}

type searchLetter struct {
	ID, Date                       int64
	Subject, Sender, Address, Body string
	Seen, Flagged                  bool
	Pending                        string
	LocalFolder, To                string
	FromSent                       bool
	Count, AttachmentCount         int
	Members                        []int64
}

type searchHit struct {
	Folder     string        `json:"folder"`
	Attachment bool          `json:"attachment"`
	Letter     *searchLetter `json:"letter,omitempty"`
	Draft      *draftPreview `json:"draft,omitempty"`
}

type searchPage struct {
	Total     int         `json:"total"`
	MailCount int         `json:"mailCount,omitempty"`
	Items     []searchHit `json:"items"`
}

func (s *MailSearch) Run(data []byte) ([]byte, error) {
	if !s.started.CompareAndSwap(false, true) {
		return nil, errors.New("invalid")
	}
	defer s.cancel()
	var req searchRequest
	if json.Unmarshal(data, &req) != nil || req.Limit < 1 || req.Limit > 100 || req.Offset < 0 || req.Offset > math.MaxInt32 ||
		req.Since != nil && req.Until != nil && *req.Since >= *req.Until ||
		req.Folder != "" && strings.TrimSpace(req.Folder) == "" {
		return nil, errors.New("invalid")
	}
	for _, field := range []*string{&req.Query, &req.From, &req.To, &req.Subject} {
		*field = strings.ToLower(strings.TrimSpace(*field))
	}
	page, err := req.page(s.ctx, &Mailbox{root: s.root})
	if s.ctx.Err() != nil {
		return nil, errors.New("cancelled")
	}
	if err != nil {
		return nil, errors.New("storage")
	}
	return json.Marshal(page)
}

func (r searchRequest) page(ctx context.Context, m *Mailbox) (searchPage, error) {
	if err := ctx.Err(); err != nil {
		return searchPage{}, err
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return searchPage{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return searchPage{}, err
	}
	defer tx.Rollback()
	var drafts []searchHit
	if (r.Folder == "" || r.Folder == "Черновики") && !r.Unread && !r.Important {
		drafts, err = r.drafts(ctx, m, tx)
		if err != nil {
			return searchPage{}, err
		}
	}
	return r.matches(ctx, tx, drafts)
}

func (r searchRequest) drafts(ctx context.Context, m *Mailbox, tx *sql.Tx) ([]searchHit, error) {
	// A send can hold locks.files across SMTP. Superseded searches must
	// still be cancellable while waiting for a consistent draft snapshot.
	locks := m.draftLocks()
	for !locks.files.TryLock() {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	defer locks.files.Unlock()
	index, err := readDraftIndexContext(ctx, tx)
	if err != nil {
		return nil, err
	}
	var hits []searchHit
	contains := func(value, query string) bool {
		return query == "" || strings.Contains(strings.ToLower(value), query)
	}
	err = m.visitDrafts(ctx, tx, index, func(p draftPreview, cc, sender string) {
		attachment := p.AttachmentCount > 0
		if r.Attachments && !attachment || r.Since != nil && p.Date < *r.Since || r.Until != nil && p.Date >= *r.Until ||
			!contains(sender, r.From) || !contains(p.Subject, r.Subject) || !contains(p.To+" "+cc, r.To) ||
			r.Query != "" && !contains(sender+" "+p.Subject+" "+p.To+" "+cc+" "+p.Body, r.Query) {
			return
		}
		preview := shortDraft(p)
		hits = append(hits, searchHit{Folder: "Черновики", Attachment: attachment, Draft: &preview})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(hits, func(i, j int) bool { return draftBefore(*hits[i].Draft, *hits[j].Draft) })
	return hits, nil
}

// The core maps inline CID and Content-Location images to local URLs. A
// signature image alone should not satisfy the attachments filter. Some
// senders also assign Content-IDs to ordinary documents such as PDFs.
const attachmentParts = ` FROM json_each(m.content,'$.Files') part
	WHERE part.type='object' AND (coalesce(json_extract(part.value,'$.CID'),'')=''
		OR coalesce(nullif(json_extract(part.value,'$.Media'),''),'image/unknown') NOT LIKE 'image/%')
	AND coalesce(nullif(json_extract(part.value,'$.Name'),''),json_extract(part.value,'$.Key'),'')<>''
	AND coalesce(instr(json_extract(m.content,'$.HTML'),'kotletter-image://local/'||
		nullif(json_extract(part.value,'$.Key'),'')),0)=0`
const searchAttachment = "EXISTS (SELECT 1" + attachmentParts + ")"
const attachmentCount = "(SELECT count(*)" + attachmentParts + ")"
const searchFlag = `EXISTS(SELECT 1 FROM importance i WHERE i.message=m.id AND i.marked=1)`
const searchRecipients = `coalesce(json_extract(m.content,'$.To'),'')||' '||coalesce(json_extract(m.content,'$.CC'),'')`

func (r searchRequest) filter() (string, []any) {
	// Like Android FolderPage, use the current IMAP source's mapping for
	// both the selected folder and the folder offered when opening a hit.
	where := ` FROM folders f JOIN messages m ON f.remote=m.remote WHERE ` + currentMessage("m", "f")
	var args []any
	add := func(expression string, value any) {
		where += " AND " + expression
		args = append(args, value)
	}
	if r.Folder != "" {
		add("coalesce(m.local_override,f.local)=?", r.Folder)
	}
	if r.Since != nil {
		add("m.stamp>=?", *r.Since)
	}
	if r.Until != nil {
		add("m.stamp<?", *r.Until)
	}
	if r.Unread {
		where += " AND m.seen=0"
	}
	if r.Important {
		where += " AND " + searchFlag
	}
	// mailcore stores the name and address together in m.sender.
	if r.From != "" {
		add("kotletter_contains(m.sender,?)", r.From)
	}
	if r.Subject != "" {
		add("kotletter_contains(m.subject,?)", r.Subject)
	}
	if r.To != "" {
		add("kotletter_contains("+searchRecipients+",?)", r.To)
	}
	if r.Attachments {
		where += " AND " + searchAttachment
	}
	if r.Query != "" {
		add(`kotletter_contains(m.sender||' '||m.subject||' '||`+searchRecipients+`||' '||coalesce(json_extract(m.content,'$.Body'),''),?)`, r.Query)
	}
	return where, args
}

// Match mailcore's gmailPreferred within a local folder. The caller supplies
// the eligible rows: a flag or a matching body can exist on just one label.
const gmailPreferred = `SELECT 1 FROM messages x INDEXED BY gmail_identity JOIN folders xf ON xf.remote=x.remote
		WHERE x.thread=m.thread AND x.remote<>m.remote AND x.stamp=m.stamp
		AND x.sender=m.sender AND x.subject=m.subject
		AND coalesce(x.local_override,xf.local)=coalesce(m.local_override,f.local)
		AND json_extract(x.content,'$.MessageID')=nullif(json_extract(m.content,'$.MessageID'),'')
		AND (lower(x.remote)='inbox',x.id) > (lower(m.remote)='inbox',m.id)`

const searchGmail = `SELECT m.id,m.stamp FROM matches h JOIN messages m ON m.id=h.id
	JOIN folders f ON f.remote=m.remote
	WHERE NOT EXISTS (` + gmailPreferred + ` AND x.id IN (SELECT id FROM matches))`

func (r searchRequest) matches(ctx context.Context, tx *sql.Tx, drafts []searchHit) (searchPage, error) {
	gmail, err := hasGmailLabels(ctx, tx)
	if err != nil {
		return searchPage{}, err
	}
	return r.matchRows(ctx, tx, drafts, gmail)
}

func (r searchRequest) matchRows(ctx context.Context, tx *sql.Tx, drafts []searchHit, gmail bool) (searchPage, error) {
	out := searchPage{Items: []searchHit{}}
	visible := "SELECT id,stamp FROM matches"
	if gmail {
		visible = searchGmail
	}
	if r.Group && r.Folder != "" && r.Folder != "Черновики" && !r.Unread {
		return r.conversations(ctx, tx, gmail, visible)
	}
	stamps := make([]int64, len(drafts))
	for i, h := range drafts {
		stamps[i] = h.Draft.Date
	}
	raw, err := json.Marshal(stamps)
	if err != nil {
		return out, err
	}
	where, args := r.filter()
	// Materialize only IDs and dates, so counting and paging share one text
	// scan. The left join still reports total on pages beyond the last hit.
	rows, err := tx.QueryContext(ctx, `WITH matches AS MATERIALIZED (SELECT m.id,m.stamp`+where+`),
		visible AS (`+visible+`),
		hits AS MATERIALIZED (SELECT id,stamp,NULL AS draft FROM visible
			UNION ALL SELECT NULL,value,key FROM json_each(?)),
		page AS MATERIALIZED (SELECT * FROM hits ORDER BY stamp DESC,draft IS NOT NULL DESC,draft,id DESC LIMIT ? OFFSET ?)
		SELECT n.total,p.draft,m.id,coalesce(m.stamp,0),coalesce(m.subject,''),coalesce(json_extract(m.content,'$.Sender'),''),
			coalesce(json_extract(m.content,'$.Address'),''),substr(coalesce(json_extract(m.content,'$.Body'),''),1,200),
			coalesce(m.seen,0),`+searchFlag+`,coalesce(m.pending,''),coalesce(m.local_override,f.local,''),`+attachmentCount+`,
			substr(coalesce(json_extract(m.content,'$.To'),''),1,512)
		FROM (SELECT count(*) AS total FROM hits) n LEFT JOIN page p ON 1
			LEFT JOIN messages m ON m.id=p.id LEFT JOIN folders f ON f.remote=m.remote
		ORDER BY p.stamp DESC,p.draft IS NOT NULL DESC,p.draft,p.id DESC`, append(args, string(raw), r.Limit, r.Offset)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var hit searchHit
		var letter searchLetter
		var draft, id sql.NullInt64
		if err := rows.Scan(&out.Total, &draft, &id, &letter.Date, &letter.Subject, &letter.Sender, &letter.Address, &letter.Body,
			&letter.Seen, &letter.Flagged, &letter.Pending, &hit.Folder, &letter.AttachmentCount, &letter.To); err != nil {
			return out, err
		}
		if draft.Valid {
			hit = drafts[draft.Int64]
		} else if id.Valid {
			letter.ID = id.Int64
			letter.single(hit.Folder)
			hit.Letter = &letter
			hit.Attachment = letter.AttachmentCount > 0
		} else {
			continue
		}
		out.Items = append(out.Items, hit)
	}
	return out, rows.Err()
}
