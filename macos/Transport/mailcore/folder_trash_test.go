package mailcore

import (
	"slices"
	"testing"
)

func TestFolderTrashSyncExactFolder(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["Trash"] = &sampleBox{4, map[uint32]string{}}
	c.boxes["News"] = &sampleBox{5, map[uint32]string{1: raw(10), 2: raw(11), 3: raw(12)}}
	c.boxes["News/More"] = &sampleBox{6, map[uint32]string{1: raw(13)}}
	list, _ := c.folders()
	if err := s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, c)
	// The command operates on the folder, regardless of page and filters.
	req := r
	req.Action, req.Folder, req.Query, req.Size, req.ImportantOnly = "folderTrashIDs", "News", "no matches", 1, true
	got, err := run(req, func(progress) {})
	if err != nil {
		t.Fatal(err)
	}
	req.IDs = got.([]int64)
	if len(req.IDs) != 3 || count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal(req.IDs)
	}
	c.boxes["News"].data[4] = raw(14)
	syncOK(t, r, s, c)
	req.Action, req.Target = "folderTrash", "Корзина"
	if _, err = run(req, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if _, err = run(req, func(progress) {}); err != trashChanged {
		t.Fatal("replayed move", err)
	}
	syncOK(t, r, s, c)
	if len(c.boxes["News"].data) != 1 || c.boxes["News"].data[4] != raw(14) ||
		len(c.boxes["Trash"].data) != 3 || c.boxes["News/More"].data[1] != raw(13) ||
		len(c.boxes["INBOX"].data) != 5 || count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal("folder contents or queue after sync", c.boxes)
	}
}

func TestFolderTrashRechecksSelection(t *testing.T) {
	r, s, _ := setup(t)
	exec := func(query string) {
		t.Helper()
		if _, err := s.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE folders SET valid=1;
	INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
	('Trash','Корзина','/',1,1,1), ('Other','Корзина','/',1,0,1), ('Old','Входящие','/',1,0,1);
	INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content,local_override,pending) VALUES
	(1,'INBOX',1,1,'t',1,'a','s',0,'{}','Входящие',''),
	(2,'Filed',1,2,'t',1,'a','s',0,'{}','Входящие',''),
	(3,'INBOX',1,3,'t',1,'a','s',0,'{}',NULL,'Filed'),
	(4,'INBOX',1,4,'t',1,'a','s',0,'{}','Work',''),
	(5,'Old',1,5,'t',1,'a','s',0,'{}',NULL,''),
	(6,'INBOX',2,6,'t',1,'a','s',0,'{}',NULL,''),
	(7,'INBOX',1,7,'t',1,'a','s',0,'{}',NULL,'');
	INSERT INTO draft_links(key,remote,valid,uid) VALUES('linked','INBOX',1,7)`)
	for _, folder := range []string{"", "Корзина", "Черновики"} {
		r.Folder = folder
		if _, err := s.folderTrashIDs(r); err != trashChanged {
			t.Fatal(folder, err)
		}
	}
	r.Folder = "Work"
	if ids, err := s.folderTrashIDs(r); err != nil || !slices.Equal(ids, []int64{4}) {
		t.Fatal(ids, err)
	}
	r.Folder, r.Target = "Входящие", "Корзина"
	ids, err := s.folderTrashIDs(r)
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, []int64{1, 2}) {
		t.Fatal(ids, err)
	}
	for _, bad := range [][]int64{nil, {1, 1}, {1, 3}, {1, 4}, {1, 5}, {1, 6}, {1, 7}} {
		r.IDs = bad
		if err := s.queueFolderTrash(r); err != trashChanged {
			t.Fatal(bad, err)
		}
	}
	r.IDs = ids
	exec("UPDATE folders SET selected=1 WHERE remote='Other'")
	if err := s.queueFolderTrash(r); err != trashMapping {
		t.Fatal(err)
	}
	exec("UPDATE folders SET selected=0 WHERE local='Корзина'")
	if _, err := s.folderTrashIDs(r); err != trashMapping {
		t.Fatal(err)
	}
	exec("UPDATE folders SET selected=1 WHERE remote='Trash'; INSERT INTO seen_queue VALUES(2)")
	if err := s.queueFolderTrash(r); err != trashFlags {
		t.Fatal(err)
	}
	exec("DELETE FROM seen_queue; UPDATE messages SET local_override='Work' WHERE id=2")
	if err := s.queueFolderTrash(r); err != trashChanged {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE pending='Корзина'") != 0 {
		t.Fatal("partial move")
	}
}

func TestFolderTrashMergedGmail(t *testing.T) {
	r, s, _ := setup(t)
	r.Endpoint.Host = "imap.gmail.com"
	inbox := folder{"INBOX", r.Folder, "/", true, true}
	all := folder{"All", r.Folder, "/", true, true}
	if err := s.catalog([]folder{inbox, all, {"Trash", "Корзина", "/", true, true}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("UPDATE folders SET valid=1"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []folder{inbox, all} {
		if err := s.insert(f, 1, 1, letter{MessageID: "<same@example.test>", Subject: "Same", Date: 1}, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.insert(all, 1, 2, letter{MessageID: "<unique@example.test>", Subject: "Other", Date: 2}, "", ""); err != nil {
		t.Fatal(err)
	}
	r.Action = "folderTrashIDs"
	got, err := run(r, func(progress) {})
	if err != nil {
		t.Fatal(err)
	}
	r.IDs = got.([]int64)
	if len(r.IDs) != 2 {
		t.Fatal(r.IDs)
	}
	r.Target = "Корзина"
	if err := s.queueFolderTrash(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE pending='Корзина'") != 2 ||
		count(t, s, "SELECT count(*) FROM messages WHERE remote='All' AND uid=1 AND pending=''") != 1 {
		t.Fatal("moved a hidden label copy")
	}
}
