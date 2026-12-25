package bridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
)

type inboxSummary struct {
	Loaded        int64           `json:"loaded"`
	Server        int64           `json:"server"`
	Skipped       int64           `json:"skipped"`
	HeadersOnly   int64           `json:"headersOnly"`
	PendingFlags  int64           `json:"pendingFlags"`
	PendingMoves  int64           `json:"pendingMoves"`
	Validity      int64           `json:"validity"`
	IDDigest      string          `json:"idDigest"`
	FlagDigest    string          `json:"flagDigest"`
	ContentDigest string          `json:"contentDigest"`
	Folders       []folderSummary `json:"folders"`
	importing     bool
	localOnly     []folderSummary
	retiring      []folderSummary
}

type folderSummary struct {
	Hidden        bool   `json:"hidden,omitempty"`
	Remote        string `json:"remote"`
	Local         string `json:"local"`
	LocalLoaded   int64  `json:"localLoaded"`
	LocalUnread   int64  `json:"localUnread"`
	Unread        int64  `json:"unread"`
	Loaded        int64  `json:"loaded"`
	Server        int64  `json:"server"`
	Skipped       int64  `json:"skipped"`
	HeadersOnly   int64  `json:"headersOnly"`
	Validity      int64  `json:"validity"`
	IDDigest      string `json:"idDigest"`
	FlagDigest    string `json:"flagDigest"`
	ContentDigest string `json:"contentDigest"`
}

// Counters avoids reading MIME JSON and computing digests on every resume.
// Unknown headersOnly is -1. Use Summary for an explicit full comparison.
func (m *Mailbox) Counters() ([]byte, error) {
	return m.summaryJSON(false)
}

// Summary compares each remote mailbox independently of local folder overrides,
// grouping, filters and pagination. No sender, subject or body crosses JNI.
func (m *Mailbox) Summary() ([]byte, error) {
	return m.summaryJSON(true)
}

func (m *Mailbox) summaryJSON(details bool) ([]byte, error) {
	summary, err := m.readSummary(details)
	if err != nil {
		return nil, err
	}
	if !details {
		// Virtual folders belong only in the on-device navigation list. Keep
		// remote digests and Gmail revision checks tied to real IMAP sources.
		summary.Folders = append(summary.Folders, summary.localOnly...)
		summary.Folders = append(summary.Folders, summary.retiring...)
	}
	return json.Marshal(summary)
}

func (m *Mailbox) readSummary(details bool) (inboxSummary, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return inboxSummary{}, err
	}
	defer db.Close()
	summary, err := readSummary(db, details)
	if err != nil {
		return inboxSummary{}, errors.New("storage")
	}
	return summary, nil
}

func (m *Mailbox) readOnlyDB() (*sql.DB, error) {
	id := filepath.Base(m.root)
	if !filepath.IsAbs(m.root) || !accountID.MatchString(id) {
		return nil, errors.New("invalid")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(m.root, "mail", id+".sqlite")}
	db, err := sql.Open("kotletter-sqlite3", u.String()+"?mode=ro&_query_only=1&_busy_timeout=1000")
	if err != nil {
		return nil, errors.New("storage")
	}
	return db, nil
}

func readSummary(db *sql.DB, details bool) (inboxSummary, error) {
	var s inboxSummary
	// Use a single WAL snapshot even if a sync commits between queries.
	tx, err := db.Begin()
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM initial_import), count(*),
		(SELECT count(*) FROM messages WHERE pending<>'')
		FROM (`+pendingMessages+`)`).Scan(&s.importing, &s.PendingFlags, &s.PendingMoves); err != nil {
		return s, err
	}
	rows, err := tx.Query(`SELECT f.remote,f.local,f.valid,coalesce(i.history+i.incoming,-1),
        (SELECT count(*) FROM skipped_fetch k WHERE k.remote=f.remote AND k.valid=f.valid),
        (SELECT count(*) FROM messages m WHERE m.remote=f.remote AND m.valid=f.valid),
        (SELECT count(*) FROM messages m WHERE m.remote=f.remote AND m.valid=f.valid AND m.seen=0)
        FROM folders f LEFT JOIN inventory i USING(remote)
        WHERE f.selected AND f.selectable AND f.present ORDER BY f.remote!='INBOX',f.remote`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var f folderSummary
		if err = rows.Scan(&f.Remote, &f.Local, &f.Validity, &f.Server, &f.Skipped, &f.Loaded, &f.Unread); err != nil {
			return s, err
		}
		f.HeadersOnly = -1
		s.Folders = append(s.Folders, f)
		s.Loaded += f.Loaded
		s.Skipped += f.Skipped
		if f.Server < 0 {
			s.Server = -1
		} else if s.Server >= 0 {
			s.Server += f.Server
		}
	}
	if err = rows.Err(); err != nil {
		return s, err
	}
	if len(s.Folders) == 0 || s.Folders[0].Remote != "INBOX" || s.Folders[0].Local != "Входящие" {
		return s, errors.New("storage")
	}
	if err := s.loadLocalFolders(tx); err != nil {
		return s, err
	}
	all := append(s.Folders, s.localOnly...)
	if err := localFolderCounts(tx, all); err != nil {
		return s, err
	}
	copy(s.Folders, all)
	copy(s.localOnly, all[len(s.Folders):])
	if details {
		for i := range s.Folders {
			if err = digestFolder(tx, &s.Folders[i]); err != nil {
				return s, err
			}
			s.HeadersOnly += s.Folders[i].HeadersOnly
		}
	} else {
		s.HeadersOnly = -1
	}
	// Preserve the single-INBOX API for existing installations. UIDs and
	// UIDVALIDITY are not comparable between distinct IMAP mailboxes.
	if len(s.Folders) == 1 {
		f := s.Folders[0]
		s.Validity, s.IDDigest, s.FlagDigest, s.ContentDigest = f.Validity, f.IDDigest, f.FlagDigest, f.ContentDigest
	}
	return s, nil
}

// Keep the per-remote counts and digests intact for reconciliation. The menu
// uses one pair of local counts regardless of which source represents a path.
func localFolderCounts(tx *sql.Tx, folders []folderSummary) error {
	type counts struct {
		loaded, unread int64
		sources        int
	}
	byPath := make(map[string]counts, len(folders))
	for _, f := range folders {
		c := byPath[f.Local]
		c.loaded += f.Loaded
		c.unread += f.Unread
		c.sources++
		byPath[f.Local] = c
	}
	// Count the original IMAP folder for diagnostics, but the actual
	// local placement (including mail retained after local removal) in the UI.
	moved := map[string]bool{}
	rows, err := tx.Query(`SELECT f.local,m.local_override,count(*),sum(m.seen=0)
 FROM messages m INDEXED BY message_placement JOIN folders f USING(remote)
 WHERE m.local_override IS NOT NULL AND m.local_override<>f.local AND m.valid=f.valid
 AND f.selected AND f.selectable AND f.present GROUP BY f.local,m.local_override`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var src, dest string
		var loaded, unread int64
		if err := rows.Scan(&src, &dest, &loaded, &unread); err != nil {
			return err
		}
		a, b := byPath[src], byPath[dest]
		a.loaded -= loaded
		a.unread -= unread
		b.loaded += loaded
		b.unread += unread
		byPath[src], byPath[dest] = a, b
		moved[dest] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byPath) < len(folders) || len(moved) > 0 {
		gmail, err := hasGmailLabels(context.Background(), tx)
		if err != nil {
			return err
		}
		for name, c := range byPath {
			if !gmail || (c.sources == 1 && !moved[name]) || name == "Черновики" {
				continue
			}
			c.loaded, c.unread, err = gmailFolderCounts(tx, name)
			if err != nil {
				return err
			}
			byPath[name] = c
		}
	}
	for i := range folders {
		c := byPath[folders[i].Local]
		folders[i].LocalLoaded, folders[i].LocalUnread = c.loaded, c.unread
	}
	return nil
}

// Use the core's expression index rather than decoding every message body.
// Resolve unread copies independently so a read INBOX copy cannot hide
// an unread label while the IMAP flags are being reconciled.
func gmailFolderCounts(tx *sql.Tx, folder string) (loaded, unread int64, err error) {
	peer := gmailPreferred + " AND " + currentMessage("x", "xf")
	err = tx.QueryRow(`SELECT count(*) FILTER (WHERE NOT EXISTS (`+peer+`)),
		count(*) FILTER (WHERE m.seen=0 AND NOT EXISTS (`+peer+` AND x.seen=0))
		FROM messages m INDEXED BY gmail_identity JOIN folders f ON m.remote=f.remote
		WHERE coalesce(m.local_override,f.local)=? AND `+currentMessage("m", "f"), folder).Scan(&loaded, &unread)
	return
}

func digestFolder(tx *sql.Tx, s *folderSummary) error {
	// UID order matches the IMAP fetch window. Local row IDs and Date headers
	// can differ across devices. Compare fingerprints only for equal UIDVALIDITY.
	rows, err := tx.Query(`SELECT m.uid, m.seen, coalesce(i.marked,0), m.subject,
		coalesce(json_extract(m.content,'$.Body'),''), coalesce(json_extract(m.content,'$.NeedsDownload'),0)
		FROM messages m LEFT JOIN importance i ON i.message=m.id
		WHERE m.remote=? AND m.valid=? ORDER BY m.uid DESC`, s.Remote, s.Validity)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids, flags, content := sha256.New(), sha256.New(), sha256.New()
	s.HeadersOnly = 0
	for rows.Next() {
		var uid, seen, marked, partial int64
		var subject, body string
		if err := rows.Scan(&uid, &seen, &marked, &subject, &body, &partial); err != nil {
			return err
		}
		if partial == 1 {
			s.HeadersOnly++
		}
		fmt.Fprintf(ids, "%d\n", uid)
		fmt.Fprintf(flags, "%d,%d,%d\n", uid, seen, marked)
		// Byte lengths delimit UTF-8 strings even when the text contains digits or colons.
		fmt.Fprintf(content, "%d:%d:%s%d:%s", uid, len(subject), subject, len(body), body)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.IDDigest = fmt.Sprintf("%x", ids.Sum(nil)[:8])
	s.FlagDigest = fmt.Sprintf("%x", flags.Sum(nil)[:8])
	s.ContentDigest = fmt.Sprintf("%x", content.Sum(nil)[:8])
	return nil
}
