package mailcore

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/emersion/go-imap"
)

// Each record is a digest of the authenticated account, the label's server
// generation and revision, and its exact ordered UID / Seen / Flagged set.
// There are no addresses, label names, credentials or message data on disk.
type gmailPass struct {
	path    string
	account [32]byte
	status  map[string]GmailFolder
	prior   []byte
	next    map[string][32]byte
}

func (m *mailbox) gmailCatalog(r request) ([]folder, *gmailPass, error) {
	// This one command replaces up to dozens of reads. Allow the normal
	// connection timeout even on a scheduled check of a slow Gmail account.
	defer m.timings.add("LIST_STATUS", "", time.Now())
	var list []folder
	status, err := readGmailStatus(m.Client, func(f folder) { list = append(list, f) })
	if err == ErrGmailStatus {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, atStage(err, "folders", "LIST_STATUS", "", nil)
	}
	return list, loadGmailPass(r, status), nil
}

func loadGmailPass(r request, status map[string]GmailFolder) *gmailPass {
	g := &gmailPass{
		path:    filepath.Join(r.Root, "mail", r.Profile+".gmail-check"),
		account: sha256.Sum256([]byte(fmt.Sprintf("v1 %q %q %d %q", r.Profile, r.Endpoint.Host, r.Endpoint.Port, r.Secret.Login))),
		status:  status, next: make(map[string][32]byte),
	}
	if info, err := os.Lstat(g.path); err == nil && info.Mode().IsRegular() && info.Size() <= 1<<20 && info.Size()%sha256.Size == 0 {
		if data, err := os.ReadFile(g.path); err == nil {
			g.prior = data
		}
	}
	return g
}

// A read-only probe can use the proof from the last full check. Never
// replace the other labels' proofs with an INBOX-only result.
func (m *mailbox) gmailInbox(r request, f folder) (*gmailPass, error) {
	if m.Mailbox() != nil || !f.Selected || !f.Selectable || f.Remote != "INBOX" {
		return nil, nil
	}
	g := loadGmailPass(r, nil)
	if len(g.prior) == 0 {
		return nil, nil
	}
	if ok, err := m.Support("CONDSTORE"); err != nil {
		return nil, atStage(err, "snapshot", "CAPABILITY", f.Remote, nil)
	} else if !ok {
		return nil, nil
	}
	started := time.Now()
	cmd := &imap.Command{Name: "STATUS", Arguments: []any{"INBOX", imap.RawString(gmailStatusItems)}}
	status, err := executeGmailStatus(m.Client, cmd, map[string]GmailFolder{
		f.Remote: {Delimiter: f.Delimiter, Selectable: true},
	}, nil)
	m.timings.add("STATUS", f.Remote, started)
	if err == ErrGmailStatus || err == nil && status[f.Remote].ModSeq == 0 {
		return nil, ErrGmailStatus
	}
	if err != nil {
		return nil, m.sessionError(atStage(err, "snapshot", "STATUS", f.Remote, nil), "command", started)
	}
	g.status = status
	return g, nil
}

// Always use the revision from BEFORE the snapshot. An edit made during
// synchronization must invalidate this evidence on the next poll.
func (g *gmailPass) digest(name string, snap snapshot) ([32]byte, bool) {
	f := g.status[name]
	if !f.Selectable || f.ModSeq == 0 || f.Valid != snap.valid || f.Next != snap.next || int(f.Count) != len(snap.ids) || int(f.Unseen) != len(snap.unread) {
		return [32]byte{}, false
	}
	ids := snap.ids
	if !slices.IsSorted(ids) {
		ids = slices.Clone(ids)
		slices.Sort(ids)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%x %q %q %d %d %d %d %d\n", g.account, name, f.Delimiter, f.Valid, f.Next, f.Count, f.Unseen, f.ModSeq)
	var item [5]byte
	for i, id := range ids {
		if id == 0 || id >= f.Next || i > 0 && ids[i-1] == id {
			return [32]byte{}, false
		}
		binary.BigEndian.PutUint32(item[:], id)
		item[4] = 0
		if snap.unread[id] {
			item[4] |= 1
		}
		if snap.flagged[id] {
			item[4] |= 2
		}
		h.Write(item[:])
	}
	return [32]byte(h.Sum(nil)), true
}

func (g *gmailPass) record(name string, snap snapshot) {
	if key, ok := g.digest(name, snap); ok {
		g.next[name] = key
	}
}

func (g *gmailPass) reuse(s *store, name string) (snapshot, bool) {
	f := g.status[name]
	if len(g.prior) == 0 || f.ModSeq == 0 || !f.Selectable {
		return snapshot{}, false
	}
	var clean bool
	if err := s.QueryRow(`SELECT EXISTS (SELECT 1 FROM folders WHERE remote=?1 AND valid=?2 AND selected AND present AND selectable)
 AND NOT EXISTS (SELECT 1 FROM skipped_fetch WHERE remote=?1)
 AND NOT EXISTS (SELECT 1 FROM move_scan WHERE remote=?1)
 AND NOT EXISTS (SELECT 1 FROM draft_links WHERE remote=?1)`, name, f.Valid).Scan(&clean); err != nil || !clean {
		return snapshot{}, false
	}
	rows, err := s.Query(`SELECT m.uid,m.seen,coalesce(i.marked,0),
        coalesce(json_extract(m.content,'$.Version'),0)<1 OR coalesce(i.dirty,0)<>0
        OR EXISTS(SELECT 1 FROM seen_queue WHERE message=m.id)
        FROM messages m INDEXED BY message_sync_state LEFT JOIN importance i ON i.message=m.id
        WHERE m.remote=? AND m.valid=? ORDER BY m.uid`, name, f.Valid)
	if err != nil {
		return snapshot{}, false
	}
	defer rows.Close()
	snap := snapshot{valid: f.Valid, next: f.Next, reused: true, fromCatalog: true, unread: map[uint32]bool{}, flagged: map[uint32]bool{}}
	for rows.Next() {
		var uid uint32
		var seen, marked, pending bool
		if rows.Scan(&uid, &seen, &marked, &pending) != nil || pending {
			return snapshot{}, false
		}
		snap.ids = append(snap.ids, uid)
		if !seen {
			snap.unread[uid] = true
		}
		if marked {
			snap.flagged[uid] = true
		}
	}
	if rows.Err() != nil {
		return snapshot{}, false
	}
	key, ok := g.digest(name, snap)
	if !ok {
		return snapshot{}, false
	}
	for i := 0; i+sha256.Size <= len(g.prior); i += sha256.Size {
		if bytes.Equal(g.prior[i:i+sha256.Size], key[:]) {
			g.next[name] = key
			return snap, true
		}
	}
	return snapshot{}, false
}

// A failed cache write must never fail a sync. Keep the previous file intact
// until a complete replacement is ready, and avoid writing on a cache hit.
func (g *gmailPass) save() {
	var data []byte
	names := make([]string, 0, len(g.next))
	for name := range g.next {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		key := g.next[name]
		data = append(data, key[:]...)
	}
	if bytes.Equal(data, g.prior) {
		return
	}
	out, err := os.CreateTemp(filepath.Dir(g.path), ".gmail-check-*")
	if err != nil {
		return
	}
	defer os.Remove(out.Name())
	_, err = out.Write(data)
	if out.Close() == nil && err == nil {
		_ = os.Rename(out.Name(), g.path)
	}
}
