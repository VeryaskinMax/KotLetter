package bridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

type arrivalItem struct {
	Valid       int64  `json:"valid,omitempty"`
	Folder      string `json:"folder,omitempty"`
	UID         int64  `json:"uid"`
	ID          int64  `json:"id"`
	Sender      string `json:"sender"`
	Subject     string `json:"subject"`
	Fingerprint string `json:"fingerprint"`
}

type arrivalSnapshot struct {
	Valid   int64         `json:"valid"`
	Last    int64         `json:"last"`
	Items   []arrivalItem `json:"items"`
	Pending []string      `json:"pending"`
}

const activeFolder = `f.selected AND f.present AND f.selectable AND f.valid BETWEEN 1 AND 4294967295`

// Revalidate the same conditions when opening an old notification. The
// server may have retired an entire UID generation since we posted it.
const eligibleArrival = activeFolder + ` AND m.id<>0 AND m.uid BETWEEN 1 AND 4294967295
	AND m.pending='' AND (m.local_override IS NULL OR m.local_override=f.local)
	AND NOT EXISTS (SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
		AND (d.uid=m.uid OR d.pending_uid=m.uid OR
			(d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID'))))`

const unreadArrival = eligibleArrival + ` AND m.seen=0`

// MOVE assigns a fresh UID. Match a queued return to INBOX with the new
// destination copy without retaining cleartext headers in Android preferences.
// Fingerprints suppress alerts only. They never authorize a message action.
const arrivalIdentity = `json_array(m.sender,m.subject,
	coalesce(nullif(json_extract(m.content,'$.MessageID'),''),m.stamp))`

func arrivalFingerprint(identity string) string {
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:])
}

type arrivalCursor struct {
	Valid  int64 `json:"valid"`
	Last   int64 `json:"last"`
	Silent bool  `json:"silent,omitempty"`
}

type arrivalRequest struct {
	Cursors map[string]arrivalCursor `json:"cursors"`
	Valid   int64                    `json:"valid"`
	After   int64                    `json:"after"`
	Pending []string                 `json:"pending"`
}

type folderSnapshot struct {
	Start   map[string]arrivalCursor `json:"start"`
	Cursors map[string]arrivalCursor `json:"cursors"`
	Items   []arrivalItem            `json:"items"`
	Pending []string                 `json:"pending"`
}

func arrivalKey(remote string) string { return arrivalFingerprint("folder\x00" + remote) }

func moveFingerprint(remote, identity string) string {
	// Preserve the old INBOX move journal across the first application update.
	if remote == "INBOX" {
		return arrivalFingerprint(identity)
	}
	return arrivalFingerprint(remote + "\x00" + identity)
}

// LIST SPECIAL-USE attributes become canonical local names in mailcore.
// Also recognize standard server names after a user has changed the mapping.
// A nested personal folder such as Проект/Спам is not a system mailbox.
func notifyFolder(remote, delimiter, local string) bool {
	switch strings.ToLower(strings.TrimSpace(local)) {
	case "", "отправленные", "спам", "корзина", "черновики":
		return false
	}
	name := strings.ToLower(strings.TrimSpace(remote))
	if delimiter != "" {
		if namespace, rest, ok := strings.Cut(name, delimiter); ok {
			switch namespace {
			case "inbox", "[gmail]", "[google mail]":
				name = rest
			}
		}
	}
	switch name {
	case "sent", "sent items", "sent mail", "drafts", "spam", "junk", "junk email", "trash", "deleted items",
		"отправленные", "спам", "корзина", "черновики":
		return false
	}
	return true
}

func pendingArrivals(tx *sql.Tx, targets map[string]string) ([]string, error) {
	rows, err := tx.Query(`SELECT m.remote,m.pending,` + arrivalIdentity + `
  FROM messages m JOIN folders f ON m.remote=f.remote AND m.valid=f.valid
  WHERE m.seen=0 AND m.pending<>'' AND f.present AND f.selected AND f.selectable`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := []string{}
	for rows.Next() {
		var source, target, identity string
		if err := rows.Scan(&source, &target, &identity); err != nil {
			return nil, err
		}
		if remote, ok := targets[target]; ok && remote != "" && remote != source {
			pending = append(pending, moveFingerprint(remote, identity))
		}
	}
	return pending, rows.Err()
}

// Arrivals preserves the old INBOX-only, descending UID contract.
func (m *Mailbox) Arrivals(valid, after int64) ([]byte, error) {
	state, err := m.arrivalState(arrivalRequest{Valid: valid, After: after}, true)
	if err != nil {
		return nil, err
	}
	cursor := state.Cursors[arrivalKey("INBOX")]
	return json.Marshal(arrivalSnapshot{cursor.Valid, cursor.Last, state.Items, state.Pending})
}

// FolderArrivals takes a per-profile cursor object. Persist start before
// network activity and cursors after a successful sync. Neither contains
// message data, account identifiers, nor plaintext mailbox names.
func (m *Mailbox) FolderArrivals(payload []byte) ([]byte, error) {
	var req *arrivalRequest
	if json.Unmarshal(payload, &req) != nil || req == nil {
		return nil, errors.New("invalid")
	}
	state, err := m.arrivalState(*req, false)
	if err != nil {
		return nil, err
	}
	return json.Marshal(state)
}

func validArrivalUID(uid int64) bool { return uid >= 0 && uid <= math.MaxUint32 }

func (m *Mailbox) arrivalState(req arrivalRequest, inboxOnly bool) (folderSnapshot, error) {
	s := folderSnapshot{Start: map[string]arrivalCursor{}, Cursors: map[string]arrivalCursor{}, Items: []arrivalItem{}}
	if !validArrivalUID(req.Valid) || !validArrivalUID(req.After) {
		return s, errors.New("invalid")
	}
	for _, cursor := range req.Cursors {
		if !validArrivalUID(cursor.Valid) || !validArrivalUID(cursor.Last) {
			return s, errors.New("invalid")
		}
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return s, err
	}
	defer db.Close()
	storage := errors.New("storage")
	tx, err := db.Begin()
	if err != nil {
		return s, storage
	}
	defer tx.Rollback()

	// Use indexed high water marks. Only folders that actually advanced are
	// included in the subsequent query, even when thousands of messages are unread.
	rows, err := tx.Query(`SELECT f.remote,f.delimiter,f.local,f.valid,f.baseline,
   max(coalesce((SELECT max(uid) FROM messages WHERE remote=f.remote AND valid=f.valid),0),
       coalesce((SELECT max(uid) FROM skipped_fetch WHERE remote=f.remote AND valid=f.valid),0)),
   EXISTS(SELECT 1 FROM initial_import),
     EXISTS(SELECT 1 FROM move_scan WHERE remote=f.remote AND valid=f.valid)
   FROM folders f WHERE ` + activeFolder)
	if err != nil {
		return s, storage
	}
	defer rows.Close()
	changed := map[string]int64{}
	targets := map[string]string{}
	for rows.Next() {
		var remote, delimiter, local string
		var valid, baseline, last int64
		var importing, moving bool
		if rows.Scan(&remote, &delimiter, &local, &valid, &baseline, &last, &importing, &moving) != nil {
			return s, storage
		}
		if inboxOnly && (remote != "INBOX" || local != "Входящие") || !notifyFolder(remote, delimiter, local) {
			continue
		}
		// Only a unique destination can have a queued MOVE. Never let
		// iteration order guess which of several sources got a new UID.
		if _, exists := targets[local]; exists {
			targets[local] = ""
		} else {
			targets[local] = remote
		}
		key := arrivalKey(remote)
		old := req.Cursors[key]
		if remote == "INBOX" && req.Cursors == nil {
			old = arrivalCursor{Valid: req.Valid, Last: req.After}
		}
		// Each UID generation gets its own silent baseline, even when a disabled
		// folder with an old local cache is selected again. Never rewind a cursor
		// after a deletion. A partial import may finish inside this very sync.
		last = max(last, baseline)
		start := arrivalCursor{Valid: valid, Last: last, Silent: importing || moving}
		if old.Valid == valid {
			// SyncAll also sets initial_import on an ordinary multi-folder
			// refresh. A failed refresh must retain the previous committed
			// boundary so the next success can report the missed deliveries.
			last = max(last, old.Last)
			start.Last = last
			start.Silent = old.Silent || moving
			if !start.Silent {
				start.Last = max(old.Last, baseline)
				if !importing && last > start.Last {
					changed[remote] = start.Last
				}
			}
		}
		s.Start[key] = start
		s.Cursors[key] = arrivalCursor{Valid: valid, Last: last}
		if !inboxOnly && (importing || moving) {
			s.Cursors[key] = start
		}
	}
	if rows.Err() != nil {
		return s, storage
	}
	if s.Pending, err = pendingArrivals(tx, targets); err != nil {
		return s, storage
	}
	if len(changed) == 0 {
		return s, nil
	}

	skip := make(map[string]bool, len(req.Pending))
	for _, fingerprint := range req.Pending {
		skip[fingerprint] = true
	}
	// The callback sees a single newest-first list for the whole profile.
	// Exclude our own moves before counting towards the ten available slots.
	filter, err := json.Marshal(changed)
	if err != nil {
		return s, storage
	}
	order := "m.stamp DESC,m.id DESC"
	if inboxOnly {
		order = "m.uid DESC"
	}
	gmail, err := hasGmailLabels(context.Background(), tx)
	if err != nil {
		return s, storage
	}
	identityKey := "m.id"
	if gmail && !inboxOnly {
		identityKey = copyKey("m", true)
	}
	reported := make(map[string]bool)
	fresh, err := tx.Query(`SELECT m.remote,m.valid,m.uid,m.id,f.local,
    substr(coalesce(nullif(json_extract(m.content,'$.Sender'),''),json_extract(m.content,'$.Address'),''),1,128),
    substr(m.subject,1,240),`+arrivalIdentity+`,`+identityKey+`
    FROM json_each(?) c CROSS JOIN folders f ON f.remote=c.key
    CROSS JOIN messages m ON m.remote=f.remote AND m.valid=f.valid AND m.uid>c.value
    WHERE `+unreadArrival+` ORDER BY `+order, string(filter))
	if err != nil {
		return s, storage
	}
	defer fresh.Close()
	for len(s.Items) < 10 && fresh.Next() {
		var item arrivalItem
		var remote, identity, key string
		if fresh.Scan(&remote, &item.Valid, &item.UID, &item.ID, &item.Folder, &item.Sender, &item.Subject, &identity, &key) != nil {
			return s, storage
		}
		item.Fingerprint = moveFingerprint(remote, identity)
		if skip[item.Fingerprint] || reported[key] {
			continue
		}
		reported[key] = true
		if inboxOnly {
			item.Folder, item.Valid = "", 0
		}
		s.Items = append(s.Items, item)
	}
	if fresh.Err() != nil {
		return s, storage
	}
	return s, nil
}

// Arrival returns the same preview as FolderPage for one exact unread item.
// Checking a notification does not open the reader or enqueue a read flag.
func (m *Mailbox) Arrival(valid, uid, id int64) ([]byte, error) {
	return m.lookupArrival(valid, uid, id, unreadArrival)
}

// NotificationLetter allows a tap racing a read on another device. Changing
// the read flag doesn't change the exact message identity or its folder.
func (m *Mailbox) NotificationLetter(valid, uid, id int64) ([]byte, error) {
	return m.lookupArrival(valid, uid, id, eligibleArrival)
}

func (m *Mailbox) lookupArrival(valid, uid, id int64, condition string) ([]byte, error) {
	if valid <= 0 || valid > math.MaxUint32 || uid <= 0 || uid > math.MaxUint32 || id == 0 {
		return nil, errors.New("stale")
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var v searchLetter
	var remote, delimiter, local string
	err = db.QueryRow(`SELECT m.id,m.stamp,m.subject,coalesce(json_extract(m.content,'$.Sender'),''),
		coalesce(json_extract(m.content,'$.Address'),''),substr(coalesce(json_extract(m.content,'$.Body'),''),1,200),
		m.seen,EXISTS(SELECT 1 FROM importance i WHERE i.message=m.id AND i.marked=1),m.pending,
		substr(coalesce(json_extract(m.content,'$.To'),''),1,512),f.remote,f.delimiter,f.local
		FROM messages m JOIN folders f ON m.remote=f.remote AND m.valid=f.valid WHERE `+
		condition+` AND m.valid=? AND m.uid=? AND m.id=?`, valid, uid, id).
		Scan(&v.ID, &v.Date, &v.Subject, &v.Sender, &v.Address, &v.Body, &v.Seen, &v.Flagged, &v.Pending, &v.To, &remote, &delimiter, &local)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("stale")
	}
	if err != nil {
		return nil, errors.New("storage")
	}
	if !notifyFolder(remote, delimiter, local) {
		return nil, errors.New("stale")
	}
	v.single(local)
	return json.Marshal(v)
}
