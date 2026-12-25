package mailcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDisabledFolderCacheChoices(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.Action = "confirm"
	r.Folders, _ = s.folders()
	for i, f := range r.Folders {
		if f.Remote == "Filed" {
			r.Folders[i].Selected = false
			r.Folders[i].Local = "Офлайн"
		}
	}
	r.KeepFolders = []string{"Filed"}
	if _, err := run(r, nil); err != nil {
		t.Fatal(err)
	}
	paths, err := s.offlinePaths()
	if err != nil || !reflect.DeepEqual(paths, []string{"Офлайн"}) {
		t.Fatalf("offline paths %v, %v", paths, err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='Filed'") != 1 {
		t.Fatal("cached mail lost")
	}
	r.KeepFolders = nil
	r.DiscardFolders = []string{"Filed", "INBOX"}
	if _, err := run(r, nil); err == nil {
		t.Fatal("accepted purge of selected folder")
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='Filed'") != 1 {
		t.Fatal("partial deletion")
	}
	r.DiscardFolders = []string{"Filed"}
	for i := 0; i < 2; i++ {
		if _, err := run(r, nil); err != nil {
			t.Fatal(err)
		}
	}
	paths, err = s.offlinePaths()
	if err != nil || len(paths) != 0 {
		t.Fatal(paths, err)
	}
	c.fetches = nil
	syncOK(t, r, s, c)
	if len(c.fetches) != 0 || len(c.boxes["Filed"].data) != 1 || count(t, s, "SELECT count(*) FROM messages") != 5 {
		t.Fatal("disabled mailbox changed or downloaded")
	}
	for i := range r.Folders {
		if r.Folders[i].Remote == "Filed" {
			r.Folders[i].Selected = true
		}
	}
	r.DiscardFolders = nil
	r.Initial = true
	if _, err := run(r, nil); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, c)
	if !reflect.DeepEqual(c.fetches, []string{"Filed:1"}) || count(t, s, "SELECT count(*) FROM messages") != 6 {
		t.Fatal("re-enable", c.fetches)
	}
}

func TestDiscardOnlyUnreferencedMailboxAttachments(t *testing.T) {
	r, s, _ := setup(t)
	makeFile := func(contents string) file {
		f, e := saveFile(s.files, "image.png", strings.NewReader(contents))
		if e != nil {
			t.Fatal(e)
		}
		return f
	}
	shared, unique, drafted := makeFile("shared"), makeFile("unique"), makeFile("draft")
	a, b := folder{"A", "Общая", "/", true, true}, folder{"B", "Общая", "/", true, true}
	if e := s.catalog([]folder{a, b}, true); e != nil {
		t.Fatal(e)
	}
	if e := s.insert(a, 1, 1, letter{Files: []file{shared, unique, drafted}}, "", ""); e != nil {
		t.Fatal(e)
	}
	if e := s.insert(b, 1, 1, letter{Files: []file{shared}}, "", ""); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(r.Root, "settings", "another-profile")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	draftPath := filepath.Join(dir, "draft-forward.json")
	draftData, _ := json.Marshal(draft{Paths: []string{filepath.Join(s.dir, drafted.Key)}})
	if e := os.WriteFile(draftPath, draftData, 0600); e != nil {
		t.Fatal(e)
	}
	a.Selected = false
	if e := s.saveCatalog([]folder{a, b}, true, false, nil, []string{"A"}); e != nil {
		t.Fatal(e)
	}
	// A fresh worker finishes cleanup after an interruption.
	r.Action = "cleanDiscardedFiles"
	if _, e := run(r, nil); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(s.dir, unique.Key)); !os.IsNotExist(e) {
		t.Fatal("unreferenced file retained", e)
	}
	for _, f := range []file{shared, drafted} {
		if _, e := os.Stat(filepath.Join(s.dir, f.Key)); e != nil {
			t.Fatal("shared attachment lost", e)
		}
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='B'") != 1 {
		t.Fatal("sibling source lost")
	}
	if e := os.Remove(draftPath); e != nil {
		t.Fatal(e)
	}
	if _, e := run(r, nil); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(s.dir, drafted.Key)); !os.IsNotExist(e) {
		t.Fatal("retired draft file still present", e)
	}
	if count(t, s, "SELECT count(*) FROM discarded_files") != 0 {
		t.Fatal("cleanup not finished")
	}
}
