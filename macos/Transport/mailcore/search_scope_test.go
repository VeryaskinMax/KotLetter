package mailcore

import "testing"

func TestProfileSearchScope(t *testing.T) {
	r, s, c := setup(t)
	sent := folder{"Sent", systemFolders[1], "/", true, true}
	drafts := folder{"Drafts", systemFolders[2], "/", true, true}
	folders, _ := c.folders()
	if err := s.catalog(append(folders, sent, drafts), true); err != nil {
		t.Fatal(err)
	}
	for i, box := range []folder{{Remote: "INBOX"}, sent, drafts} {
		local := ""
		if i == 1 {
			local = "Archive"
		}
		if err := s.insert(box, 1, 1, letter{Subject: "needle", Date: int64(10 + i)}, "", local); err != nil {
			t.Fatal(err)
		}
	}
	check := func(total int, names ...string) {
		t.Helper()
		v, err := s.page(r)
		if err != nil {
			t.Fatal(err)
		}
		page := v.(map[string]any)
		items := page["items"].([]letter)
		if page["total"] != total || len(items) != len(names) {
			t.Fatal(page)
		}
		for i, name := range names {
			if items[i].LocalFolder != name {
				t.Fatalf("wrong folder %q", items[i].LocalFolder)
			}
		}
	}
	r.Query = "NEEDLE"
	check(1, "")
	r.AllFolders = true
	check(3, systemFolders[2], "Archive")
	r.Page = 2
	check(3, systemFolders[0])
	r.Page = 1
	r.Action = "folderIDs"
	v, err := run(r, func(progress) {})
	if err != nil || len(v.([]int64)) != 2 {
		t.Fatal(v, err)
	}
	r.Action = "list"
	r.DraftTimes = []int64{20}
	check(3, systemFolders[2])
	r.DraftTimes = nil
	r.Query = ""
	check(1, "")
}
