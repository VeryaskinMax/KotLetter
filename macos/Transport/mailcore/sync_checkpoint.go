package mailcore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// This is a hint from a successful sync, held in memory by the app. It is
// never used to delete rows. Require an exact local UID match as well as an
// unchanged server generation, high-water mark and message count (RFC 3501 §2.3.1.1).
type checkpoint struct {
	Valid, Next, Count uint32
	Digest             string
}

func uidDigest(ids []byte) string {
	sum := sha256.Sum256(ids)
	return hex.EncodeToString(sum[:])
}

func (snap snapshot) checkpoint() checkpoint {
	ids := snap.ids
	if !slices.IsSorted(ids) {
		ids = slices.Clone(ids)
		slices.Sort(ids)
	}
	data := make([]byte, 0, len(ids)*6)
	for i, id := range ids {
		if id == 0 || id >= snap.next || (i > 0 && id == ids[i-1]) {
			return checkpoint{}
		}
		if i > 0 {
			data = append(data, ',')
		}
		data = strconv.AppendUint(data, uint64(id), 10)
	}
	return checkpoint{snap.valid, snap.next, uint32(len(ids)), uidDigest(data)}
}

func (s *store) cachedIDs(name string, hint checkpoint) []uint32 {
	if hint.Count == 0 {
		var empty bool
		if hint.Digest == uidDigest(nil) && s.QueryRow(
			`SELECT NOT EXISTS(SELECT 1 FROM messages WHERE remote=?1 AND valid=?2)
            AND NOT EXISTS(SELECT 1 FROM skipped_fetch WHERE remote=?1 AND valid=?2)`, name, hint.Valid).Scan(&empty) == nil && empty {
			return []uint32{}
		}
		return nil
	}
	var data []byte
	err := s.QueryRow(`SELECT group_concat(uid) FROM
 (SELECT uid FROM messages WHERE remote=?1 AND valid=?2
  UNION ALL SELECT uid FROM skipped_fetch WHERE remote=?1 AND valid=?2 ORDER BY uid)`, name, hint.Valid).Scan(&data)
	if err != nil || uidDigest(data) != hint.Digest {
		return nil
	}
	ids := make([]uint32, 0, min(int(hint.Count), len(data)))
	for item := range bytes.SplitSeq(data, []byte(",")) {
		n, err := strconv.ParseUint(string(item), 10, 32)
		if err != nil || n == 0 || n >= uint64(hint.Next) {
			return nil
		}
		ids = append(ids, uint32(n))
	}
	if len(ids) != int(hint.Count) {
		return nil
	}
	return ids
}

func lostSnapshotSession(err error, d syncDiagnostic) bool {
	// A BYE between EXAMINE and SEARCH can reset the selected state before
	// LoggedOut closes. Never infer retryability from arbitrary server prose.
	return errors.Is(err, client.ErrNoMailboxSelected) || d.Code == "EXPIRED" ||
		(d.Status == "" && (transient(err) || d.State == "logout"))
}

func (s *store) syncSnapshot(c server, name string, hint checkpoint, report func(progress)) (snapshot, error) {
	m, ok := c.(*mailbox)
	if ok && m.gmail != nil {
		if snap, hit := m.gmail.reuse(s, name); hit {
			return snap, nil
		}
	}
	snap, err := s.readSnapshot(c, name, hint)
	if err == nil && ok && m.gmail != nil {
		m.gmail.record(name, snap)
	}
	if err == nil || !ok || m.reconnect == nil || m.retriedSnapshot {
		return snap, err
	}
	d := detailFor(err)
	if !lostSnapshotSession(err, d) {
		return snap, err
	}
	// Spend the existing single reconnect on this read-only folder, without
	// replaying earlier folders, moves or sent-folder uploads.
	m.retriedSnapshot = true
	m.gmail = nil
	report(progress{Diagnostic: &d})
	m.Terminate()
	fresh, err := m.reconnect()
	if err != nil {
		return snapshot{}, err
	}
	m.Client, m.wire = fresh.Client, fresh.wire
	// Discard partial flag sets and any cached UIDs from the old session.
	reloaded, err := s.readSnapshot(m, name, checkpoint{})
	if err == nil && snap.valid != 0 && snap.valid != reloaded.valid {
		return snapshot{}, diagnosticError{notice("Сервер обновил папку. Повторите синхронизацию."),
			syncDiagnostic{Stage: "snapshot", Command: "EXAMINE", Folder: folderCategory(name), Reason: "invalid_response", Attempt: 1}}
	}
	return reloaded, err
}

func (s *store) readSnapshot(c server, name string, hint checkpoint) (snapshot, error) {
	m, ok := c.(*mailbox)
	if !ok {
		return c.snapshot(name)
	}
	defer m.limitPoll()()
	if hint.Next == 0 {
		return c.snapshot(name)
	}
	// STATUS supplies a fixed count independent of subsequent unsolicited EXISTS
	// updates. Do not query STATUS for the currently selected mailbox.
	if current := m.Mailbox(); current != nil && current.Name == name {
		return c.snapshot(name)
	}
	// LIST-STATUS already returned these fields. This also avoids a
	// second STATUS for changed labels and the first run after an upgrade.
	if m.gmail != nil {
		if f := m.gmail.status[name]; f.ModSeq != 0 && f.Selectable {
			if f.Valid != hint.Valid || f.Next != hint.Next || f.Count != hint.Count {
				return c.snapshot(name)
			}
			ids := s.cachedIDs(name, hint)
			if ids != nil && hint.Count == 0 {
				return snapshot{valid: hint.Valid, next: hint.Next, ids: ids, reused: true}, nil
			}
			return m.snapshotUsing(name, hint, ids, f.Unseen == 0)
		}
	}
	items := []imap.StatusItem{imap.StatusMessages, imap.StatusUidValidity, imap.StatusUidNext}
	if m.compactFlags {
		items = append(items, imap.StatusUnseen)
	}
	started := time.Now()
	status, err := m.Status(name, items)
	m.timings.add("STATUS", name, started)
	if err != nil || status == nil || status.UidValidity != hint.Valid || status.UidNext != hint.Next || status.Messages != hint.Count {
		return c.snapshot(name)
	}
	if _, reported := status.Items[imap.StatusMessages]; !reported {
		return c.snapshot(name)
	}
	// A missing UNSEEN field is not evidence that all messages are read.
	_, reported := status.Items[imap.StatusUnseen]
	ids := s.cachedIDs(name, hint)
	if m.compactFlags && ids != nil && hint.Count == 0 && hint.Valid != 0 {
		// STATUS and the local digest agree. There are no flags or bodies
		// to read, and no row may be removed on the basis of this hint.
		return snapshot{valid: hint.Valid, next: hint.Next, ids: ids, reused: true}, nil
	}
	return m.snapshotUsing(name, hint, ids, m.compactFlags && reported && status.Unseen == 0)
}
