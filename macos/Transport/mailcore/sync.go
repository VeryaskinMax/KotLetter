package mailcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

type server interface {
	folders() ([]folder, error)
	messageCount(string) (int, error)
	snapshot(string) (snapshot, error)
	dates([]uint32) (map[uint32]int64, error)
	fetch(uint32) (io.Reader, int64, error)
	move(string, uint32, uint32, string) error
	markSeen(string, uint32, []uint32, bool) error
	markImportant(string, uint32, []uint32, bool) error
}
type progress struct {
	VisibleFlags   bool           `json:",omitempty"`
	InboxActivity  bool           `json:",omitempty"`
	Purge          *purgeProgress `json:",omitempty"`
	Skipped        int            `json:",omitempty"`
	deferred       *deferredFetches
	Timings        []syncTiming          `json:",omitempty"`
	DraftIssue     string                `json:",omitempty"`
	Move           *moveProgress         `json:",omitempty"`
	Diagnostic     *syncDiagnostic       `json:"-"`
	Inbox          *inboxCursor          `json:",omitempty"`
	InboxReady     bool                  `json:",omitempty"`
	InboxChanged   bool                  `json:",omitempty"`
	Unchanged      bool                  `json:",omitempty"`
	Checkpoints    map[string]checkpoint `json:",omitempty"`
	Status         string                `json:",omitempty"`
	Loaded, Total  int
	Counted        bool
	Processed      int
	CheckingFolder string `json:",omitempty"`
	Folder         string
}

// One pass can visit the same UID on both the first page and the history scan.
type deferredFetches struct {
	ids         map[messageKey]bool
	first       error
	pending     []messageKey
	consecutive int
}
type messageKey struct {
	remote     string
	valid, uid uint32
}

func (d *deferredFetches) reject(p plan, id uint32, err error) bool {
	// UNAVAILABLE can refer to a single body. Probe subsequent messages,
	// but stop on the third consecutive rejection during an outage.
	if d == nil || d.consecutive >= 2 {
		return false
	}
	info := detailFor(err)
	if info.Command != "UID_FETCH" || info.Status != "NO" || info.State != "selected" ||
		(info.Reason != "imap_no" && info.Reason != "timeout" && info.Reason != "unavailable") || info.Transport != "" {
		return false
	}
	if d.ids == nil {
		d.ids = make(map[messageKey]bool)
	}
	key := messageKey{p.folder.Remote, p.snap.valid, id}
	if info.Code == "UNAVAILABLE" && info.Reason == "unavailable" && key.valid != 0 {
		d.pending = append(d.pending, key)
	} else if d.first == nil {
		d.first = stepError("IMAP FETCH", id, err)
	}
	d.ids[key] = true
	d.consecutive++
	return true
}

// Wait for a successful download or the end of the pass. A run of three
// rejections stops the pass before any of those UIDs become persistent.
func (d *deferredFetches) confirm(s *store) error {
	if len(d.pending) == 0 {
		return nil
	}
	err := transaction(s.DB, func(tx *sql.Tx) error {
		for _, k := range d.pending {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO skipped_fetch
				SELECT ?1,?2,?3,unixepoch() WHERE EXISTS(SELECT 1 FROM folders WHERE remote=?1 AND valid=?2)
				AND NOT EXISTS(SELECT 1 FROM messages WHERE remote=?1 AND valid=?2 AND uid=?3)`, k.remote, k.valid, k.uid); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		d.pending = nil
	}
	return err
}

type plan struct {
	skipped  map[uint32]bool
	folder   folder
	snap     snapshot
	missing  []uint32
	baseline uint32
}

// Reconcile skips against the server snapshot, never against page membership.
// A reused checkpoint cannot be used as evidence of expunge.
func (p *plan) readSkipped(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT valid,uid FROM skipped_fetch WHERE remote=?", p.folder.Remote)
	if err != nil {
		return err
	}
	var stale []messageKey
	for rows.Next() {
		var valid, uid uint32
		if err := rows.Scan(&valid, &uid); err != nil {
			rows.Close()
			return err
		}
		_, found := slices.BinarySearch(p.snap.ids, uid)
		if valid != p.snap.valid || (!found && !p.snap.reused) {
			stale = append(stale, messageKey{p.folder.Remote, valid, uid})
			continue
		}
		if p.skipped == nil {
			p.skipped = make(map[uint32]bool)
		}
		p.skipped[uid] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, k := range stale {
		if _, err := tx.Exec("DELETE FROM skipped_fetch WHERE remote=? AND valid=? AND uid=?", k.remote, k.valid, k.uid); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) prepare(f folder, snap snapshot) (plan, error) {
	// Merge the ordered UID streams instead of allocating a lookup table
	// for every message on each poll. Some servers return unsorted SEARCH data.
	if !slices.IsSorted(snap.ids) {
		snap.ids = slices.Clone(snap.ids)
		slices.Sort(snap.ids)
	}
	p := plan{folder: f, snap: snap}
	remaining := snap.ids
	err := transaction(s.DB, func(tx *sql.Tx) error {
		var old uint32
		if e := tx.QueryRow("SELECT valid,baseline FROM folders WHERE remote=?", f.Remote).Scan(&old, &p.baseline); e != nil {
			return e
		}
		if old != snap.valid {
			p.baseline = 0
			if snap.next > 0 {
				p.baseline = snap.next - 1
			}
			for _, id := range snap.ids {
				if id > p.baseline {
					p.baseline = id
				}
			}
			if _, e := tx.Exec("DELETE FROM messages WHERE remote=? AND valid<>?", f.Remote, snap.valid); e != nil {
				return e
			}
			if _, e := tx.Exec("UPDATE folders SET valid=?,baseline=? WHERE remote=?", snap.valid, p.baseline, f.Remote); e != nil {
				return e
			}
		}
		if e := p.readSkipped(tx); e != nil {
			return e
		}
		rows, e := tx.Query(`SELECT uid,seen,coalesce(json_extract(content,'$.Version'),0),
			EXISTS(SELECT 1 FROM seen_queue WHERE message=messages.id),coalesce(i.marked,0),coalesce(i.dirty,0)
			FROM messages LEFT JOIN importance i ON i.message=messages.id
			WHERE remote=? AND valid=? ORDER BY uid`, f.Remote, snap.valid)
		if e != nil {
			return e
		}
		var removed, flags, confirmed, importantChanges []uint32
		// SQLite returns integers as int64. Scanning directly avoids converting
		// every UID to decimal text and back inside database/sql.
		var uid, version int64
		var seen, queued, marked, dirty bool
		for rows.Next() {
			if e = rows.Scan(&uid, &seen, &version, &queued, &marked, &dirty); e != nil {
				rows.Close()
				return e
			}
			id := uint32(uid)
			if int64(id) != uid {
				rows.Close()
				return errors.New("некорректный UID в локальной базе")
			}
			for len(remaining) > 0 && remaining[0] < id {
				p.missing = append(p.missing, remaining[0])
				remaining = remaining[1:]
			}
			if len(remaining) == 0 || remaining[0] != id {
				if !snap.reused {
					removed = append(removed, id)
				}
				continue
			}
			remaining = remaining[1:]
			if version < 1 {
				p.missing = append(p.missing, id)
			}
			if (!dirty && marked != snap.flagged[id]) || (dirty && marked == snap.flagged[id]) {
				importantChanges = append(importantChanges, id)
			}
			if queued {
				if seen != snap.unread[id] {
					confirmed = append(confirmed, id)
				}
			} else if seen == snap.unread[id] {
				flags = append(flags, id)
			}
		}
		if e = rows.Err(); e != nil {
			rows.Close()
			return e
		}
		rows.Close()
		// A catalog hit cannot fetch a body: EXAMINE may still point to
		// another label with the same UID. Fail closed on a concurrent change.
		if snap.fromCatalog && (len(p.missing) != 0 || len(remaining) != 0) {
			return errors.New("local mailbox changed during Gmail check")
		}
		for _, id := range importantChanges {
			if snap.flagged[id] {
				_, e = tx.Exec("INSERT OR REPLACE INTO importance SELECT id,1,0 FROM messages WHERE remote=? AND valid=? AND uid=?", f.Remote, snap.valid, id)
			} else {
				_, e = tx.Exec("DELETE FROM importance WHERE message=(SELECT id FROM messages WHERE remote=? AND valid=? AND uid=?)", f.Remote, snap.valid, id)
			}
			if e != nil {
				return e
			}
		}
		for _, id := range confirmed {
			if _, e = tx.Exec("DELETE FROM seen_queue WHERE message=(SELECT id FROM messages WHERE remote=? AND valid=? AND uid=?)", f.Remote, snap.valid, id); e != nil {
				return e
			}
		}
		for _, id := range removed {
			if _, e = tx.Exec("DELETE FROM messages WHERE remote=? AND uid=?", f.Remote, id); e != nil {
				return e
			}
		}
		for _, id := range flags {
			if _, e = tx.Exec("UPDATE messages SET seen=? WHERE remote=? AND uid=?", !snap.unread[id], f.Remote, id); e != nil {
				return e
			}
		}
		incoming := 0
		if strings.EqualFold(f.Remote, "INBOX") {
			for _, uid := range snap.ids {
				if uid > p.baseline {
					incoming++
				}
			}
		}
		_, e = tx.Exec(`INSERT INTO inventory VALUES(?,?,?) ON CONFLICT(remote) DO UPDATE
			SET history=excluded.history,incoming=excluded.incoming
			WHERE history<>excluded.history OR incoming<>excluded.incoming`, f.Remote, len(snap.ids)-incoming, incoming)
		return e
	})
	p.missing = append(p.missing, remaining...)
	slices.Reverse(p.missing)
	return p, err
}
func fetchFailure(err error, folder string) error {
	var tagged diagnosticError
	if errors.As(err, &tagged) {
		return err
	}
	return atStage(err, "fetch", "UID_FETCH", folder, nil)
}

func fetchForSync(ctx context.Context, c server, p plan, uid uint32, prior error, report func(progress)) (io.Reader, int64, error) {
	// A rejected multi-UID request can still succeed for a single message.
	// Never continue on a broken connection without re-checking UIDVALIDITY.
	var src io.Reader
	var stamp int64
	err := prior
	if err == nil || !transient(err) {
		src, stamp, err = c.fetch(uid)
	}
	if err == nil {
		return src, stamp, nil
	}
	session, ok := c.(interface{ resumeFetch(string, uint32) error })
	if !ok {
		return src, stamp, err
	}
	for attempt := 0; attempt < 2 && transient(err); attempt++ {
		d := detailFor(fetchFailure(err, p.folder.Local))
		report(progress{Diagnostic: &d})
		if stopped := waitForRetry(ctx, time.Duration(1<<attempt)*time.Second); stopped != nil {
			return nil, 0, stopped
		}
		if err = session.resumeFetch(p.folder.Remote, p.snap.valid); err == nil {
			src, stamp, err = c.fetch(uid)
		}
	}
	return src, stamp, err
}
func (s *store) download(r request, c server, p plan, ids []uint32, initial bool, state *progress, report func(progress)) error {
	var batch importFetch
	batchRetried := false
	if initial {
		batch.source, _ = c.(batchSource)
	}
	for i, id := range ids {
		if err := r.context().Err(); err != nil {
			return err
		}
		var msg fetchedMessage
		var e error
		// Deliver the first message without waiting for a size query or its neighbours.
		if state.Processed > 0 {
			msg, e = batch.next(ids, i)
		}
		src, stamp := msg.body, msg.stamp
		if src == nil {
			brokenBatch := initial && syncGmail(r) && !batchRetried && len(ids)-i-1 >= importBatchLimit && e != nil && transient(e)
			src, stamp, e = fetchForSync(r.context(), c, p, id, e, report)
			if brokenBatch && e == nil && src != nil {
				// resumeFetch verified the mailbox generation. Give a fresh
				// connection one chance to resume batches without old buffers.
				batch = importFetch{source: c.(batchSource)}
				batchRetried = true
			}
		}
		if err := r.context().Err(); err != nil {
			return err
		}
		if e != nil {
			if state.deferred.reject(p, id, e) {
				continue
			}
			return stepError("IMAP FETCH", id, fetchFailure(e, p.folder.Local))
		}
		if src == nil {
			continue
		}
		m, e := parse(src, stamp, s.files)
		if e != nil {
			return stepError("Чтение MIME", id, atStage(e, "decode", "", p.folder.Local, nil))
		}
		m.Seen = !p.snap.unread[id]
		m.Flagged = p.snap.flagged[id]
		pending, local := "", ""
		if strings.EqualFold(p.folder.Remote, "INBOX") && id > p.baseline {
			pending = route(r, m)
			if pending == "" {
				local = systemFolders[0]
			}
			if pending == p.folder.Local {
				pending = ""
			}
		}
		if contains(r.LocalOnly, pending) {
			local, pending = pending, ""
		}
		if e = s.insert(p.folder, p.snap.valid, id, m, pending, local); e != nil {
			return stepError("Запись в SQLite", id, atStage(e, "storage", "", p.folder.Local, nil))
		}
		state.Processed++
		if state.deferred != nil {
			state.deferred.consecutive = 0
			if err := state.deferred.confirm(s); err != nil {
				return err
			}
		}
		state.Folder = p.folder.Local
		if i == 0 || state.Processed%10 == 0 || i == len(ids)-1 {
			if e = s.reportSaved(state, report); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *store) reportSaved(state *progress, report func(progress)) error {
	// Count committed mailbox entries, including previous runs. Re-fetching legacy
	// content and retrying an IMAP UID must never advance the displayed numerator.
	if e := s.QueryRow("SELECT count(*) FROM messages WHERE remote IN (SELECT remote FROM folders WHERE selected=1 AND selectable=1 AND present=1)").Scan(&state.Loaded); e != nil {
		return e
	}
	return s.reportProgress(*state, report)
}

// Total in the planner is always the raw server count. Subtract only on a
// copy so successive progress reports cannot repeatedly deduct the same UID.
func (s *store) reportProgress(p progress, report func(progress)) error {
	if p.Counted {
		if err := s.QueryRow(`SELECT count(*) FROM skipped_fetch k JOIN folders f ON f.remote=k.remote AND f.valid=k.valid
			WHERE f.selected AND f.selectable AND f.present`).Scan(&p.Skipped); err != nil {
			return err
		}
		p.Total = max(0, p.Total-p.Skipped)
	}
	report(p)
	return nil
}

// IDs are ordered by arrival within an IMAP mailbox. A local folder may contain
// several mailboxes; compare their INTERNALDATE metadata before requesting bodies.
func (p plan) candidates(local string, limit int) []uint32 {
	keep := make([]uint32, 0, min(len(p.snap.ids), limit))
	for _, uid := range slices.Backward(p.snap.ids) {
		if p.skipped[uid] {
			continue
		}
		mapped := p.folder.Local
		if strings.EqualFold(p.folder.Remote, "INBOX") && uid > p.baseline {
			mapped = systemFolders[0]
		}
		if mapped == local {
			keep = append(keep, uid)
		}
		if len(keep) == limit {
			break
		}
	}
	return keep
}

type folderWindow struct {
	valid uint32
	uids  map[uint32]bool
	ready *plan
}

func (s *store) mergedWindow(c server, list []folder, r request, limit int, report func(progress)) (map[string]folderWindow, error) {
	local := r.Folder
	var sources []folder
	for _, f := range list {
		if f.Selected && f.Selectable && (f.Local == local || (strings.EqualFold(f.Remote, "INBOX") && local == systemFolders[0])) {
			sources = append(sources, f)
		}
	}
	if len(sources) < 2 {
		return nil, nil
	}
	type entry struct {
		remote string
		uid    uint32
		stamp  int64
	}
	var entries []entry
	loadDates := func(p plan, reselect bool) error {
		ids := p.candidates(local, limit)
		if len(ids) == 0 {
			return nil
		}
		name := p.folder.Remote
		if reselect {
			if m, ok := c.(*mailbox); ok {
				defer m.limitPoll()()
				started := time.Now()
				box, err := m.Select(name, true)
				r.timings.add("EXAMINE", name, started)
				if err != nil {
					return m.sessionError(atStage(err, "snapshot", "EXAMINE", name, nil), "command", started)
				}
				if box.UidValidity != p.snap.valid {
					return errors.New("UIDVALIDITY изменилась во время синхронизации")
				}
			}
		}
		started := time.Now()
		dates, err := c.dates(ids)
		r.timings.add("UID_FETCH_DATES", name, started)
		if err != nil {
			return err
		}
		for uid, stamp := range dates {
			entries = append(entries, entry{name, uid, stamp})
		}
		return nil
	}
	needsWindow := false
	windows := make(map[string]folderWindow)
	for _, f := range sources {
		folderStart := time.Now()
		snap, err := s.syncSnapshot(c, f.Remote, r.Checkpoints[f.Remote], report)
		if err != nil {
			return nil, err
		}
		started := time.Now()
		p, err := s.prepare(f, snap)
		r.timings.add("PREPARE", f.Remote, started)
		if err != nil {
			return nil, err
		}
		window := folderWindow{valid: snap.valid, uids: make(map[uint32]bool)}
		// prepare has already applied the flags. With no bodies to fetch
		// we never need to select this mailbox again in the download loop.
		if len(p.missing) == 0 || (!r.RetrySkipped && len(p.missing) == len(p.skipped)) {
			p.snap.unread, p.snap.flagged = nil, nil
			window.ready = &p
		} else {
			needsWindow = true
			if err := loadDates(p, false); err != nil {
				return nil, err
			}
		}
		r.timings.add("FOLDER", f.Remote, folderStart)
		windows[f.Remote] = window
	}
	// INTERNALDATE only decides which missing bodies belong on this page.
	// A fully cached merged folder needs no network calls for dates.
	if !needsWindow {
		return windows, nil
	}
	for _, f := range sources {
		if ready := windows[f.Remote].ready; ready != nil {
			if err := loadDates(*ready, true); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.stamp != b.stamp {
			return a.stamp > b.stamp
		}
		if a.remote != b.remote {
			return a.remote < b.remote
		}
		return a.uid > b.uid
	})
	for _, v := range entries[:min(limit, len(entries))] {
		windows[v.remote].uids[v.uid] = true
	}
	return windows, nil
}
func (s *store) synchronize(r request, c server, report func(progress)) error {
	var importing bool
	if e := s.QueryRow("SELECT EXISTS(SELECT 1 FROM initial_import)").Scan(&importing); e != nil {
		return e
	}
	inboxOnly := r.InboxOnly && !importing
	var gmail *gmailPass
	if !inboxOnly {
		var names []folder
		var e error
		if m, ok := c.(*mailbox); ok && syncGmail(r) {
			names, gmail, e = m.gmailCatalog(r)
			if importing && gmail != nil {
				// Use server totals but reconcile every initial UID set from IMAP.
				gmail.prior = nil
			}
			m.gmail = gmail
			defer func() { m.gmail = nil }()
		}
		if gmail == nil && e == nil {
			names, e = c.folders()
		}
		if e != nil {
			return stepError("Получение списка папок IMAP", 0, e)
		}
		if e = s.catalog(names, false); e != nil {
			return stepError("Обновление каталога в SQLite", 0, e)
		}
	}
	list, e := s.folders()
	if e != nil {
		return stepError("Чтение выбранных папок", 0, e)
	}
	var filingErr error
	if filer, ok := c.(sentMailbox); ok && !inboxOnly {
		started := time.Now()
		filingErr = s.fileSent(list, filer)
		r.timings.add("FILE_SENT", "", started)
	}

	// Destructive folder operations also use download and must remain
	// fail-fast. Enable deferral only for ordinary synchronization.
	state := progress{deferred: &deferredFetches{}}
	if drafts, ok := c.(draftMailbox); ok && !inboxOnly && !importing && r.DraftOwner != "" {
		started := time.Now()
		if err := s.syncDrafts(r.DraftOwner, list, drafts); err != nil {
			state.DraftIssue = safe(err)
		}
		r.timings.add("DRAFTS", "", started)
	}
	if e = s.reportSaved(&state, report); e != nil {
		return e
	}
	// A preceding sent/draft operation may have selected and modified a
	// mailbox since LIST-STATUS. Never base a later read on that catalog.
	if gmail != nil && c.(*mailbox).Mailbox() != nil {
		c.(*mailbox).gmail, gmail = nil, nil
	}
	// Only the initial download needs an up-front total for its progress
	// indicator. Regular checks already get exact totals from UID snapshots.
	totals := make(map[string]int)
	if importing {
		for _, f := range list {
			if !f.Selected || !f.Selectable {
				continue
			}
			var status GmailFolder
			if gmail != nil {
				status = gmail.status[f.Remote]
			}
			n := int(status.Count)
			if status.ModSeq == 0 {
				var err error
				n, err = c.messageCount(f.Remote)
				if err != nil {
					return stepError("Подсчёт писем на сервере", 0, err)
				}
			}
			totals[f.Remote] = n
			state.Total += n
		}
		state.Counted = true
		if err := s.reportProgress(state, report); err != nil {
			return err
		}
	}
	if r.Size <= 0 || r.Size > 200 {
		r.Size = 100
	}
	if r.Page < 1 {
		r.Page = 1
	}
	if r.Folder == "" {
		r.Folder = systemFolders[0]
	}
	window := max(r.Page*r.Size, r.Window)
	if importing {
		r.Folder = systemFolders[0]
		window = r.Size
	}
	// IDLE signals arrivals in the server INBOX, regardless of the visible folder.
	// Keep the full mapping for rules that move the new messages elsewhere.
	sources := list
	if inboxOnly {
		sources = nil
		for _, f := range list {
			if strings.EqualFold(f.Remote, "INBOX") {
				sources = append(sources, f)
				if m, ok := c.(*mailbox); ok && syncGmail(r) {
					pass, err := m.gmailInbox(r, f)
					if err == ErrGmailStatus {
						// STATUS was refused or incomplete. Go straight to EXAMINE.
						r.Checkpoints = nil
					} else if err != nil {
						return stepError("Чтение состава папки IMAP", 0, err)
					} else if pass != nil {
						m.gmail = pass
						defer func() { m.gmail = nil }()
					}
				}
			}
		}
		r.Folder = systemFolders[0]
		window = r.Size
	}
	if importing {
		r.Checkpoints = nil
	}
	checking := func(local string) {
		if importing && gmail != nil {
			step := state
			step.CheckingFolder = local
			report(step)
		}
	}
	checking(r.Folder)
	merged, e := s.mergedWindow(c, sources, r, window, report)
	if e != nil {
		return stepError("Сопоставление писем для страницы", 0, e)
	}
	var backlog []folder
	checkpoints := make(map[string]checkpoint)
	for _, f := range sources {
		if err := r.context().Err(); err != nil {
			return err
		}
		if !f.Selected || !f.Selectable {
			continue
		}
		hint := r.Checkpoints[f.Remote]
		folderStart := time.Now()
		var snap snapshot
		ready := merged[f.Remote].ready
		if ready != nil {
			snap = ready.snap
		} else {
			if _, combined := merged[f.Remote]; combined {
				hint = checkpoint{}
			}
			checking(f.Local)
			snap, e = s.syncSnapshot(c, f.Remote, hint, report)
			if e != nil {
				return stepError("Чтение состава папки IMAP", 0, e)
			}
		}
		if strings.EqualFold(f.Remote, "INBOX") {
			state.Inbox = &inboxCursor{snap.valid, snap.next, uint32(len(snap.ids))}
		}
		if !importing && r.DraftOwner != "" && f.Local == systemFolders[2] && !snap.reused {
			if err := s.reconcileDraftSnapshot(f, snap, r.DraftKey); err != nil && state.DraftIssue == "" {
				state.DraftIssue = safe(err)
			}
		}
		// Yandex can spend over a second on SEARCH ALL even for empty
		// folders. Keep draft reconciliation independent of this shortcut.
		m, imapSync := c.(*mailbox)
		cacheSmall := imapSync && m.compactFlags && (IsYandexIMAP(r.Endpoint.Host) || gmailIMAP(r.Endpoint.Host)) && f.Local != systemFolders[2]
		if snap.reused && !snap.fromCatalog {
			checkpoints[f.Remote] = hint
		} else if snap.next > 0 && (len(snap.ids) >= 100 || cacheSmall) {
			if cp := snap.checkpoint(); cp.Valid != 0 {
				checkpoints[f.Remote] = cp
			}
		}
		var p plan
		if ready != nil {
			p = *ready
		} else {
			started := time.Now()
			p, e = s.prepare(f, snap)
			r.timings.add("PREPARE", f.Remote, started)
			if e != nil {
				return stepError("Сверка локальной папки", 0, e)
			}
		}
		state.Total += len(snap.ids) - totals[f.Remote]
		// A cache hit occupies a slot in the requested window just like a fresh FETCH.
		var wanted map[uint32]bool
		if merged == nil && len(p.missing) != 0 {
			wanted = make(map[uint32]bool)
			for _, uid := range p.candidates(r.Folder, window) {
				wanted[uid] = true
			}
		} else {
			if selected, ok := merged[f.Remote]; ok && selected.valid != snap.valid {
				return errors.New("UIDVALIDITY изменилась во время синхронизации")
			}
			wanted = merged[f.Remote].uids
		}
		var moveValid, startUID uint32
		scanErr := s.QueryRow("SELECT valid,first_uid FROM move_scan WHERE remote=?", f.Remote).Scan(&moveValid, &startUID)
		if scanErr != nil && scanErr != sql.ErrNoRows {
			return scanErr
		}
		pageUIDs := make([]uint32, 0, len(wanted))
		// UIDVALIDITY's initial high-water mark separates history from later arrivals.
		// Outside the displayed folder, also fetch a batch of new mail each cycle.
		newBudget := r.Size
		for _, id := range p.missing {
			if p.skipped[id] {
				if r.RetrySkipped {
					pageUIDs = append(pageUIDs, id)
				}
				continue
			}
			local := f.Local
			if strings.EqualFold(f.Remote, "INBOX") && id > p.baseline {
				local = systemFolders[0]
			}
			newOutsidePage := !importing && local != r.Folder && id > p.baseline && newBudget > 0
			if newOutsidePage {
				newBudget--
			}
			if newOutsidePage || wanted[id] || (scanErr == nil && moveValid == snap.valid && id >= startUID) {
				pageUIDs = append(pageUIDs, id)
			}
		}
		if importing && len(pageUIDs) < len(p.missing) {
			backlog = append(backlog, f)
		}
		started := time.Now()
		before := len(state.deferred.ids)
		e = s.download(r, c, p, pageUIDs, importing, &state, report)
		r.timings.add("DOWNLOAD", f.Remote, started)
		if ready == nil {
			r.timings.add("FOLDER", f.Remote, folderStart)
		}
		if e != nil {
			return e
		}
		if scanErr == nil && len(state.deferred.ids) == before {
			if _, e = s.Exec("DELETE FROM move_scan WHERE remote=?", f.Remote); e != nil {
				return e
			}
		}

	}

	for _, f := range backlog {
		if err := r.context().Err(); err != nil {
			return err
		}
		checking(f.Local)
		snap, err := c.snapshot(f.Remote)
		if err != nil {
			return stepError("Возобновление загрузки папки IMAP", 0, err)
		}
		p, err := s.prepare(f, snap)
		if err != nil {
			return stepError("Сверка загруженных писем", 0, err)
		}
		if len(state.deferred.ids) > 0 || len(p.skipped) > 0 {
			p.missing = slices.DeleteFunc(p.missing, func(uid uint32) bool {
				return p.skipped[uid] || state.deferred.ids[messageKey{f.Remote, snap.valid, uid}]
			})
		}
		if err = s.download(r, c, p, p.missing, true, &state, report); err != nil {
			return err
		}
	}
	if err := r.context().Err(); err != nil {
		return err
	}
	defer r.timings.add("FLUSH", "", time.Now())
	if e = s.flushImportance(c); e != nil {
		return e
	}
	if e = s.flushSeen(c); e != nil {
		return e
	}
	if e = s.flush(r, c, list, report); e != nil {
		return e
	}
	if m, ok := c.(*mailbox); ok && r.Action == "sync" && !r.InboxOnly && r.Move == nil && !importing && filingErr == nil && state.deferred.first == nil && r.Cleanup != (CleanupPolicy{}) {
		if err := s.cleanup(r, m, list); err != nil {
			return cleanupError{err}
		}
	}
	// Later snapshots (backlog and moves) may supersede the early STATUS counts.
	if e = s.QueryRow("SELECT coalesce(sum(i.history+i.incoming),0) FROM inventory i JOIN folders f USING(remote) WHERE f.selected AND f.selectable AND f.present").Scan(&state.Total); e != nil {
		return e
	}
	state.Folder = ""
	state.Counted = true
	state.Checkpoints = checkpoints
	if err := state.deferred.confirm(s); err != nil {
		return err
	}
	// Each production sync has a private, single-connection worker. Include
	// any writes made by a previous interrupted attempt on the same connection.
	if !importing && state.Processed == 0 && filingErr == nil {
		var idle bool
		if err := s.QueryRow("SELECT total_changes()=0 AND NOT EXISTS(SELECT 1 FROM discarded_files)").Scan(&idle); err == nil {
			state.Unchanged = idle
		}
	}
	// A skipped UID is neither a local message nor outstanding download work.
	var complete bool
	if e = s.reportSaved(&state, func(final progress) {
		complete = final.Loaded == final.Total
		if importing && !complete {
			final.Inbox = nil
		}
		report(final)
	}); e != nil {
		return e
	}
	if state.deferred.first != nil {
		return state.deferred.first
	}
	if importing && filingErr == nil && complete {
		_, e = s.Exec("DELETE FROM initial_import")
		if e != nil {
			return e
		}
	}
	if gmail != nil && c.(*mailbox).gmail == gmail && filingErr == nil && state.DraftIssue == "" && r.context().Err() == nil {
		gmail.save()
	}
	return filingErr
}
func (s *store) flush(r request, c server, list []folder, report func(progress)) error {
	rows, e := s.Query("SELECT id,remote,valid,uid,pending FROM messages WHERE pending<>'' AND remote IN (SELECT remote FROM folders WHERE present=1 AND selected=1) ORDER BY id")
	if e != nil {
		return e
	}
	type move struct {
		rowID       int64
		src, target string
		valid, id   uint32
	}
	var moves []move
	for rows.Next() {
		var m move
		if e = rows.Scan(&m.rowID, &m.src, &m.valid, &m.id, &m.target); e != nil {
			rows.Close()
			return e
		}
		moves = append(moves, m)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	changed := map[string]bool{}
	destinationStart := map[string]uint32{}
	if r.Move != nil {
		r.Move.begin(report)
	}
	for _, m := range moves {
		dest := ""
		for _, f := range list {
			if f.Selected && f.Selectable && f.Local == m.target {
				if dest != "" {
					return notice("Для перемещения нужно однозначное соответствие папке сервера.")
				}
				dest = f.Remote
			}
		}
		if dest == "" {
			return notice("Для папки назначения выберите соответствующую серверную папку в мастере. Перемещение сохранено в очереди.")
		}
		if _, ok := destinationStart[dest]; !ok {
			before, err := c.snapshot(dest)
			if err != nil {
				return err
			}
			if _, err = s.Exec("INSERT OR REPLACE INTO move_scan VALUES(?,?,?)", dest, before.valid, before.next); err != nil {
				return err
			}
			destinationStart[dest] = before.next
		}
		if e = c.move(m.src, m.valid, m.id, dest); e != nil {
			return e
		}
		if r.Move != nil && m.target == r.Move.Target {
			r.Move.confirm(m.rowID, report)
		}
		changed[dest] = true
		changed[m.src] = true
	}
	return s.refreshMoved(r, c, list, report, changed, destinationStart)
}
func (s *store) refreshMoved(r request, c server, list []folder, report func(progress), changed map[string]bool, destinationStart map[string]uint32) error {
	// Refresh destinations first. If interrupted, the next UID comparison converges.
	for _, f := range list {
		if !changed[f.Remote] {
			continue
		}
		snap, e := c.snapshot(f.Remote)
		if e != nil {
			return e
		}
		p, e := s.prepare(f, snap)
		if e != nil {
			return e
		}
		start, ok := destinationStart[f.Remote]
		if !ok {
			continue
		}
		moved := p.missing[:0]
		for _, uid := range p.missing {
			if uid >= start {
				moved = append(moved, uid)
			}
		}
		refresh := func(progress) {}
		if r.Move != nil && f.Local == r.Move.Target && len(moved) > 0 {
			// New arrivals can also appear in this UID range. Count this as
			// a separate folder refresh, never as more MOVE confirmations.
			refresh = func(p progress) {
				if p.Diagnostic != nil {
					report(p)
					return
				}
				r.Move.update(report, p.Processed, len(moved))
			}
			refresh(progress{})
		}
		if e = s.download(r, c, p, moved, false, &progress{}, refresh); e != nil {
			return e
		}
		if _, e = s.Exec("DELETE FROM move_scan WHERE remote=?", f.Remote); e != nil {
			return e
		}

	}
	return nil
}
func (s *store) applyRules(r request) error {
	_, err := s.stageRules(r)
	return err
}

func (s *store) stageRules(r request) (ruleMoveBatch, error) {
	batch := ruleMoveBatch{Target: r.Target, Pending: []int64{}}
	// A confirmation after a manual move covers only the new senders and
	// destination. Never interpret an empty selection as "apply all rules".
	scoped := r.Action == "applyMoveRules"
	var senders map[string]bool
	if scoped {
		senders = make(map[string]bool, len(r.Addresses))
		for _, address := range r.Addresses {
			if key := strings.ToLower(strings.TrimSpace(address)); key != "" {
				senders[key] = true
			}
		}
		if len(senders) == 0 || r.Target == "" {
			return batch, notice("Проверьте отправителей и папку назначения.")
		}
	}
	err := transaction(s.DB, func(tx *sql.Tx) error {
		// route uses only these two fields. Read them from the same content
		// snapshot as before, including messages whose MIME was re-parsed.
		query := `SELECT m.id,coalesce(json_extract(m.content,'$.Address'),''),
			coalesce(json_extract(m.content,'$.Subject'),''),coalesce(m.local_override,f.local)
			FROM messages m JOIN folders f ON m.remote=f.remote
			WHERE f.selected=1 AND f.present=1 AND f.local NOT IN (?1,?2)`
		if scoped {
			query += " AND m.pending='' AND coalesce(m.local_override,f.local) NOT IN (?1,?2)"
		}
		rows, e := tx.Query(query, systemFolders[1], systemFolders[2])
		if e != nil {
			return e
		}
		changes := make(map[string][]int64)
		var m letter
		var local string
		for rows.Next() {
			if e = rows.Scan(&m.ID, &m.Address, &m.Subject, &local); e != nil {
				rows.Close()
				return e
			}
			if scoped && !senders[strings.ToLower(m.Address)] {
				continue
			}
			if target := route(r, m); target != "" && target != local && (!scoped || target == r.Target) {
				changes[target] = append(changes[target], m.ID)
			}
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
		for target, group := range changes {
			ids, err := json.Marshal(group)
			if err != nil {
				return err
			}
			if scoped {
				if err := moveSelection(tx, string(ids), target, r.LocalOnly); err != nil {
					return err
				}
				batch.Total = len(group)
				if !contains(r.LocalOnly, target) {
					return batch.capturePending(tx, string(ids))
				}
				return nil
			}
			update := "UPDATE messages SET pending=?"
			if contains(r.LocalOnly, target) {
				update = "UPDATE messages SET local_override=?,pending=''"
			}
			if _, e = tx.Exec(update+" WHERE id IN (SELECT value FROM json_each(?))", target, string(ids)); e != nil {
				return e
			}
		}
		return nil
	})
	return batch, err
}
func lock(r request) (func(), error) {
	f, e := os.OpenFile(filepath.Join(r.Root, "mail", r.Profile+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, notice("Для этого профиля уже выполняется операция.")
	}
	return func() { f.Close() }, nil
}
