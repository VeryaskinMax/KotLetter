package mailcore

import (
	"errors"
	"strings"
	"testing"
)

type folderFixture struct {
	*fixture
	allowMove bool
	deletes   []string
}

func (c *folderFixture) Support(s string) (bool, error) { return s == "MOVE" && c.allowMove, nil }
func (c *folderFixture) Create(n string) error {
	if _, ok := c.boxes[n]; ok {
		return errors.New("exists")
	}
	c.boxes[n] = &sampleBox{100, map[uint32]string{}}
	return nil
}
func (c *folderFixture) Rename(a, b string) error {
	if c.boxes[a] == nil || c.boxes[b] != nil {
		return errors.New("rename")
	}
	renamed := map[string]*sampleBox{}
	for k, v := range c.boxes {
		if k == a || strings.HasPrefix(k, a+"/") {
			renamed[b+k[len(a):]] = v
			delete(c.boxes, k)
		}
	}
	for k, v := range renamed {
		c.boxes[k] = v
	}
	return nil
}
func (c *folderFixture) Delete(n string) error {
	if b := c.boxes[n]; b == nil || len(b.data) > 0 {
		return errors.New("refused nonempty DELETE")
	}
	delete(c.boxes, n)
	c.deletes = append(c.deletes, n)
	return nil
}
func (c *folderFixture) moveWithUID(src string, valid, id uint32, dest string) (uint32, uint32, error) {
	err := c.move(src, valid, id, dest)
	if err != nil {
		return 0, 0, err
	}
	var last uint32
	for i := range c.boxes[dest].data {
		last = max(i, last)
	}
	return c.boxes[dest].valid, last, nil
}
func deletionFixture(t *testing.T) (request, *store, *folderFixture) {
	t.Helper()
	r, s, f := setup(t)
	f.boxes["Filed/Child"] = &sampleBox{7, map[uint32]string{1: raw(8)}}
	list, _ := f.folders()
	if err := s.updateCatalog(list, true, false); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, f)
	r.Folder = "Filed"
	r.Paths = []string{"Filed", "Filed/Child"}
	r.Target = "Входящие"
	r.Name = "job-test"
	for _, box := range list {
		if contains(r.Paths, box.Local) {
			r.Folders = append(r.Folders, box)
		}
	}
	return r, s, &folderFixture{fixture: f, allowMove: true}
}
func TestLocalFolderRemovalKeepsIMAPAndRoutesLaterMail(t *testing.T) {
	r, s, c := deletionFixture(t)
	if err := s.finishFolders(r, false); err != nil {
		t.Fatal(err)
	}
	if len(c.boxes["Filed"].data) != 1 || len(c.boxes["Filed/Child"].data) != 1 {
		t.Fatal("server changed")
	}
	box := byRemote(r.Folders)["Filed"]
	if err := s.insert(box, 2, 2, letter{MessageID: "<later@example.test>", Version: 1}, "", ""); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.QueryRow("SELECT count(*) FROM messages WHERE local_override=?", r.Target).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}
func TestRemoteSubtreeRemovalResumesAfterLostMoveReply(t *testing.T) {
	r, s, c := deletionFixture(t)
	c.moveReplyLost = true
	if err := s.retireFolders(r, c); err == nil {
		t.Fatal("expected interruption")
	}
	if err := s.retireFolders(r, c); err != nil {
		t.Fatal(err)
	}
	if err := s.retireFolders(r, c); err != nil {
		t.Fatal(err)
	}
	if c.boxes["Filed"] != nil || c.boxes["Filed/Child"] != nil || len(c.boxes["INBOX"].data) != 7 || len(c.deletes) != 2 {
		t.Fatal("unexpected final server state")
	}
	var n int
	if err := s.QueryRow("SELECT count(*) FROM messages WHERE remote='INBOX'").Scan(&n); err != nil || n != 7 {
		t.Fatal(n, err)
	}
}
func TestFolderRemovalProtectsBranchesAndDestination(t *testing.T) {
	for _, kind := range []string{"destination", "system", "outside child", "no MOVE"} {
		t.Run(kind, func(t *testing.T) {
			r, s, c := deletionFixture(t)
			switch kind {
			case "destination":
				r.Target = "Filed/Child"
			case "system":
				r.Paths = append(r.Paths, "Входящие")
			case "outside child":
				r.Folders = r.Folders[:1]
				r.Folders[0] = folder{"Filed", "Filed", "/", true, true}
			case "no MOVE":
				c.allowMove = false
			}
			if err := s.retireFolders(r, c); err == nil {
				t.Fatal("unsafe operation accepted")
			}
			if len(c.boxes) != 4 || len(c.deletes) != 0 || len(c.boxes["INBOX"].data) != 5 {
				t.Fatal("server changed on validation failure")
			}
		})
	}
}
func TestRemoteFolderCreateRenameAndReparentKeepLocalIdentity(t *testing.T) {
	r, s, c := deletionFixture(t)
	r.Action = "newFolder"
	r.Folder = "Filed/New"
	r.Target = "Filed"
	r.Name = "New"
	if err := s.changeFolder(r, c); err != nil {
		t.Fatal(err)
	}
	r.Action = "renameFolder"
	r.Name = "Renamed"
	if err := s.changeFolder(r, c); err != nil {
		t.Fatal(err)
	}
	r.Action = "reparentFolder"
	r.Target = ""
	if err := s.changeFolder(r, c); err != nil {
		t.Fatal(err)
	}
	list, err := s.folders()
	if err != nil {
		t.Fatal(err)
	}
	box, err := mapped(list, "Filed/New")
	if err != nil || box.Remote != "Renamed" || c.boxes["Renamed"] == nil {
		t.Fatal(box, err)
	}
}

type lostFolderReply struct{ *folderFixture }

func (c lostFolderReply) Rename(src, dest string) error {
	if err := c.folderFixture.Rename(src, dest); err != nil {
		return err
	}
	return errors.New("connection closed after rename")
}
func TestFolderRenameRecoversAfterLostReply(t *testing.T) {
	r, s, c := deletionFixture(t)
	r.Action, r.Name = "renameFolder", "Archive"
	if s.changeFolder(r, lostFolderReply{c}) == nil {
		t.Fatal("missing disconnect")
	}
	if err := s.reconcileFolderChange(c); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileFolderChange(c); err != nil {
		t.Fatal(err)
	}
	boxes, err := s.folders()
	if err != nil {
		t.Fatal(err)
	}
	for _, local := range r.Paths {
		f, err := mapped(boxes, local)
		if err != nil || f.Remote != "Archive"+strings.TrimPrefix(local, "Filed") {
			t.Fatal(f, err)
		}
	}
}
