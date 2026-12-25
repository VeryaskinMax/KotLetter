package bridge

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// Private to the Android profile. This is a hint, never a source of UIDs,
// flags or credentials. Only a live, authenticated LIST-STATUS can validate it.
const gmailCheckpointName = ".gmail-check-v1"

type gmailCheckpoint struct {
	Started                  int64 // Unix milliseconds when the pre-sync probe started
	Server, Revisions, Local [sha256.Size]byte
}

// Separate modification sequences from the other counters to explain
// a full pass even when no new mail was received. Bind the timestamp, UUID
// and login identity to the server digest so a copied marker cannot match.
func (m *Mailbox) gmailFingerprint(g *gmailCheck, started int64) gmailCheckpoint {
	out := gmailCheckpoint{Started: started}
	server, revisions := sha256.New(), sha256.New()
	fmt.Fprintf(server, "%s %d %x\n", filepath.Base(m.root), started, g.account)
	for _, name := range slices.Sorted(maps.Keys(g.folders)) {
		f := g.folders[name]
		fmt.Fprintf(server, "%q %q %t %d %d %d %d\n", name, f.Delimiter, f.Selectable, f.Valid, f.Next, f.Count, f.Unseen)
		fmt.Fprintf(revisions, "%q %d\n", name, f.ModSeq)
	}
	server.Sum(out.Server[:0])
	revisions.Sum(out.Revisions[:0])
	return out
}

func (m *Mailbox) readGmailCheckpoint() (gmailCheckpoint, string) {
	var saved gmailCheckpoint
	path := filepath.Join(m.root, gmailCheckpointName)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return saved, "missing"
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(binary.Size(saved)) ||
		info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return saved, "invalid"
	}
	f, err := os.Open(path)
	if err != nil {
		return saved, "invalid"
	}
	defer f.Close()
	if binary.Read(f, binary.BigEndian, &saved) != nil {
		return saved, "invalid"
	}
	// Age alone says nothing about changes. Every reuse still requires a
	// fresh authenticated catalog, matching revisions and a local snapshot.
	if saved.Started <= 0 || saved.Started > time.Now().UnixMilli() {
		return saved, "invalid"
	}
	return saved, ""
}

// A cache failure must not turn a successful mail sync into an error.
// Never advance Started when a fast check hits.
func (m *Mailbox) saveGmailCheckpoint(g *gmailCheck, s inboxSummary) bool {
	if !g.matches(s) || g.at.UnixMilli() <= 0 || g.at.UnixMilli() > time.Now().UnixMilli() {
		return false
	}
	local, ok := m.gmailLocal(s, g)
	if !ok {
		return false
	}
	saved := m.gmailFingerprint(g, g.at.UnixMilli())
	saved.Local = local
	f, err := os.CreateTemp(m.root, ".gmail-check-tmp-")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	if binary.Write(f, binary.BigEndian, saved) != nil || f.Sync() != nil {
		f.Close()
		return false
	}
	return f.Close() == nil && os.Rename(f.Name(), filepath.Join(m.root, gmailCheckpointName)) == nil
}

func (m *Mailbox) discardGmailCheckpoint() {
	_ = os.Remove(filepath.Join(m.root, gmailCheckpointName))
}
