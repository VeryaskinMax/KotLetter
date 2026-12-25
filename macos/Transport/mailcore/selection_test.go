package mailcore

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestPageSelectionAndCrossFolderThread(t *testing.T) {
	r, s, c := setup(t)
	sent := folder{"Sent", "Отправленные", "/", true, true}
	boxes, _ := c.folders()
	if err := s.catalog(append(boxes, sent), true); err != nil {
		t.Fatal(err)
	}
	inbox := folder{Remote: "INBOX"}
	for i, m := range []letter{
		{Sender: "А", Address: "a@example.test", Subject: "Тема", Body: "Открытие", Date: 1, MessageID: "<a>"},
		{Sender: "Б", Address: "b@example.test", Subject: "Тема", Date: 2, MessageID: "<b>", Seen: true},
	} {
		if err := s.insert(inbox, 1, uint32(i+1), m, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.insert(sent, 1, 1, letter{Sender: "Я", Subject: "Ответ", Body: "Новый текст", MessageID: "<c>", Refs: []string{"<a>"}, Date: 3, Seen: true}, "", ""); err != nil {
		t.Fatal(err)
	}
	r.Group = true
	v, err := s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	page := v.(map[string]any)
	rows := page["items"].([]letter)
	if page["total"] != 2 || len(rows) != 2 || rows[0].Subject != "Ответ" || rows[0].Count != 2 || rows[0].Seen || len(rows[0].Members) != 1 || rows[0].Members[0] == rows[0].ID {
		t.Fatal("incorrect grouped selection, preview or read status")
	}
	r.IDs = rows[0].Members
	r.Action = "batchSeen"
	r.Seen = true
	if err = s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	counts, err := s.unreadCounts()
	if err != nil || counts["Входящие"] != 0 {
		t.Fatal(counts, err)
	}
	r.Seen = false
	if err = s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM seen_queue") != 1 {
		t.Fatal("duplicate flag intent")
	}
	counts, err = s.unreadCounts()
	if err != nil || counts["Входящие"] != 1 {
		t.Fatal(counts, err)
	}
	r.Group = false
	v, err = s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	page = v.(map[string]any)
	rows = page["items"].([]letter)
	if page["total"] != 2 || page["mailCount"] != 2 || len(rows) != 2 || rows[0].FromSent || rows[1].FromSent {
		t.Fatal("sent reply leaked into the inbox list or counts")
	}
	cards, err := s.read(rows[1].ID)
	if err != nil || len(cards) != 2 || !cards[1].FromSent {
		t.Fatal("sent reply missing from conversation", err)
	}
	r.Query = "НОВЫЙ ТЕКСТ"
	v, err = s.page(r)
	if err != nil || v.(map[string]any)["total"] != 0 {
		t.Fatal("sent reply leaked into inbox search", err)
	}
	r.Folder = sent.Local
	v, err = s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	rows = v.(map[string]any)["items"].([]letter)
	if len(rows) != 1 || rows[0].ID != cards[1].ID || !rows[0].FromSent {
		t.Fatal("reply missing from sent search")
	}
}

func TestWholeFolderSelectionScope(t *testing.T) {
	r, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	r.Action, r.Size, r.Page = "folderIDs", 1, 2
	var original int64
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=1").Scan(&original); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("INSERT INTO tags VALUES(?, 'Отбор')", original); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("INSERT INTO importance VALUES(?,1,1) ON CONFLICT(message) DO UPDATE SET marked=1", original); err != nil {
		t.Fatal(err)
	}
	for _, group := range []bool{false, true} {
		r.Group = group
		v, err := run(r, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		ids := v.([]int64)
		if len(ids) != 3 {
			t.Fatalf("expected 3 inbox messages across pages, got %v", ids)
		}
		for _, id := range ids {
			var remote string
			if err := s.QueryRow("SELECT remote FROM messages WHERE id=?", id).Scan(&remote); err != nil || remote != "INBOX" {
				t.Fatal(remote, err)
			}
		}
	}
	for _, mode := range []string{"query", "tag", "flag", "combined", "other profile"} {
		req := r
		switch mode {
		case "query":
			req.Query = "версии логотипа"
		case "tag":
			req.Tag = "Отбор"
		case "flag":
			req.ImportantOnly = true
		case "combined":
			req.Tag = "Отбор"
			req.ImportantOnly = true
			req.Query = "версии логотипа"
		case "other profile":
			req.Profile = "independent"
		}
		v, err := run(req, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		want := []int64{original}
		if mode == "other profile" {
			want = nil
		}
		if !slices.Equal(v.([]int64), want) {
			t.Fatalf("%s: %v", mode, v)
		}
	}
}

func TestSpamTrashRuleCandidates(t *testing.T) {
	r, s, _ := setup(t)
	boxes := []folder{{"INBOX", "Входящие", "/", true, true}, {"Junk", "Спам", "/", true, true}}
	if err := s.catalog(boxes, true); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, address := range []string{"junk@example.test", "was-inbox@example.test", "normal@example.test", "normal@example.test", ""} {
		box := boxes[0]
		if i == 0 {
			box = boxes[1]
		}
		uid := uint32(i + 1)
		if err := s.insert(box, 1, uid, letter{Address: address}, "", ""); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := s.QueryRow("SELECT id FROM messages WHERE remote=? AND uid=?", box.Remote, uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := s.Exec("UPDATE messages SET local_override='Спам' WHERE id=?", ids[1]); err != nil {
		t.Fatal(err)
	}
	r.Action = "addresses"
	for _, tc := range []struct {
		target   string
		selected []int64
		want     []string
	}{
		{"Корзина", ids[:2], nil},
		{"Корзина", ids, []string{"normal@example.test"}},
		{"Входящие", ids[:2], []string{"junk@example.test", "was-inbox@example.test"}},
	} {
		r.IDs, r.Target = tc.selected, tc.target
		v, err := run(r, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(v.([]string), tc.want) {
			t.Fatalf("%s: %v", tc.target, v)
		}
	}
}

func TestSelectionMoveRetryAndTargetValidation(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.Action = "batchMove"
	r.Target = "unknown"
	for _, uid := range []int{1, 2} {
		var id int64
		if err := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=?", uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.IDs = append(r.IDs, id)
	}
	if s.mutateSelection(r) == nil || count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal("unmapped move accepted")
	}
	r.Target = "Filed"
	if err := s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	if err := s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	c.moveReplyLost = true
	if err := s.synchronize(r, c, func(progress) {}); err == nil {
		t.Fatal("expected interruption")
	}
	c.moveReplyLost = false
	syncOK(t, r, s, c)
	if count(t, s, "SELECT count(*) FROM messages") != 6 || count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal("retry duplicated or lost mail")
	}
}

func TestExpiredRowSelectionCannotMoveReplacement(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	var id int64
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='INBOX' AND uid=1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	c.boxes["INBOX"].valid++
	syncOK(t, r, s, c)
	r.Action = "batchMove"
	r.Target = "Filed"
	r.IDs = []int64{id}
	if err := s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal("stale selection moved replacement")
	}
}

func TestRefreshRetainsLegacyPositiveID(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	if _, err := s.Exec("UPDATE messages SET id=51 WHERE remote='INBOX' AND uid=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("INSERT INTO tags VALUES(51,'legacy')"); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(folder{Remote: "INBOX"}, 1, 1, letter{Body: "refreshed", MessageID: "<1@test>"}, "", ""); err != nil {
		t.Fatal(err)
	}
	messages, err := s.read(51)
	if err != nil || len(messages) != 1 || messages[0].Body != "refreshed" || len(messages[0].Tags) != 1 || messages[0].Tags[0] != "legacy" {
		t.Fatal("legacy selection or label changed", err)
	}
}

func TestThreadCopiesAndDirectReply(t *testing.T) {
	r, s, _ := setup(t)
	r.Size = 100
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	for _, box := range []string{"Входящие", "Отправленные"} {
		for _, group := range []bool{false, true} {
			r.Folder, r.Group = box, group
			v, err := s.page(r)
			if err != nil {
				t.Fatal(err)
			}
			rows := v.(map[string]any)["items"].([]letter)
			want := 2
			if box == "Входящие" && !group {
				want = 3
			}
			if len(rows) != want {
				t.Fatalf("%s grouped=%t: got %d", box, group, len(rows))
			}
			self := rows[0]
			if self.Count != 1 || self.ParentID != "" || self.FromSent != (box == "Отправленные") {
				t.Fatal("wrong self copy or false reply")
			}
			cards, err := s.read(self.ID)
			if err != nil || len(cards) != 1 || cards[0].ID != self.ID {
				t.Fatal("self delivery duplicated in reader", err)
			}
			cards, err = s.read(rows[1].ID)
			if err != nil || len(cards) != 3 || cards[2].ParentID != cards[1].MessageID || cards[1].ParentID != cards[0].MessageID || !cards[1].FromSent {
				t.Fatal("incorrect reply chain", err)
			}
			if group && rows[1].Count != 3 {
				t.Fatal("wrong grouped count")
			}
		}
	}
}

func TestThreadOutlineMatchesReaderWithoutOpeningMessages(t *testing.T) {
	r, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	r.Folder, r.Group = "Входящие", true
	page, err := s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	items := page.(map[string]any)["items"].([]letter)
	for _, group := range items {
		r.ID = group.ID
		children, err := s.threadOutline(r)
		if err != nil {
			t.Fatal(err)
		}
		cards, err := s.read(r.ID)
		if err != nil || len(children) != group.Count || len(children) != len(cards) {
			t.Fatalf("group %d: %v", r.ID, err)
		}
		for i, child := range children {
			if child.ID != cards[i].ID || child.Seen != cards[i].Seen || child.FromSent != cards[i].FromSent ||
				child.Date != cards[i].Date || child.Address != cards[i].Address || child.Body != cards[i].Body {
				t.Fatalf("outline and reader differ for member %d", child.ID)
			}
		}
		if group.Count > 1 {
			if children[len(children)-1].Seen {
				t.Fatal("expanding the thread marked the unread reply as read")
			}
			filtered := r
			filtered.ImportantOnly, filtered.IDs = true, []int64{children[0].ID, children[2].ID}
			matches, err := s.threadOutline(filtered)
			if err != nil || len(matches) != 2 || matches[0].ID != children[0].ID || matches[1].ID != children[2].ID {
				t.Fatal("important-only thread does not match the filtered count", err)
			}
		}
	}
}

func TestWholeThreadMoveIncludesOutgoingAndDuplicateCopies(t *testing.T) {
	r, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	var reply letter
	reply.MessageID = "<reply@example.test>"
	reply.Refs = []string{"<original@example.test>"}
	reply.Subject = "Re: Айдентика «Севера» — финальный пакет"
	if err := s.insert(folder{Remote: "INBOX"}, 1, 10, reply, "", ""); err != nil {
		t.Fatal(err)
	}
	r.Group, r.Folder = true, systemFolders[0]
	page, err := s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	var thread letter
	for _, m := range page.(map[string]any)["items"].([]letter) {
		if m.Count == 3 {
			thread = m
		}
	}
	if len(thread.ThreadMembers) != 4 || len(thread.Members) != 3 {
		t.Fatalf("folder IDs %v, whole thread IDs %v", thread.Members, thread.ThreadMembers)
	}
	r.ID = thread.ID
	outline, err := s.threadOutline(r)
	if err != nil || len(outline) != 3 {
		t.Fatal("outline", err)
	}
	var ids []int64
	for _, item := range outline {
		ids = append(ids, item.Members...)
	}
	slices.Sort(ids)
	slices.Sort(thread.ThreadMembers)
	if !slices.Equal(ids, thread.ThreadMembers) {
		t.Fatalf("checkboxes %v, group %v", ids, thread.ThreadMembers)
	}
	r.Action, r.Target, r.IDs = "batchMove", systemFolders[4], ids
	r.LocalOnly = []string{r.Target}
	if err := s.mutateSelection(r); err != nil {
		t.Fatal(err)
	}
	var moved, sent int
	if err := s.QueryRow("SELECT count(*),sum(remote='Sent') FROM messages WHERE local_override=?", r.Target).Scan(&moved, &sent); err != nil || moved != 4 || sent != 1 {
		t.Fatalf("moved=%d sent=%d error=%v", moved, sent, err)
	}
}

func TestLabelCountsAndColorsSurviveRename(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	if _, err := s.Exec("INSERT INTO tags SELECT id,'Работа' FROM messages WHERE remote='INBOX' AND uid<=2 UNION ALL SELECT id,'Тест' FROM messages WHERE remote='INBOX' AND uid=1"); err != nil {
		t.Fatal(err)
	}
	type info struct{ Count, Color int }
	labels := func() map[string]info {
		t.Helper()
		r.Action = "labelCounts"
		v, err := run(r, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]info
		if err = json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := labels()
	if before["Работа"].Count != 2 || before["Тест"].Count != 1 || before["Работа"].Color == before["Тест"].Color {
		t.Fatal(before)
	}
	r.Action = "renameTag"
	r.Name = "Работа"
	r.Target = "Архив"
	if err := s.editLabels(r); err != nil {
		t.Fatal(err)
	}
	after := labels()
	if after["Архив"] != before["Работа"] || after["Тест"] != before["Тест"] {
		t.Fatal(after)
	}
}
func TestLocalDraftsSharePageWithServerDrafts(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["Drafts"] = &sampleBox{4, map[uint32]string{1: raw(8), 2: raw(9)}}
	list, _ := c.folders()
	if err := s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, c)
	r.LocalDraftCount = 3
	r.Folder = systemFolders[2]
	for index, want := range []int{0, 1, 1} {
		r.Page = index + 1
		value, err := s.page(r)
		if err != nil {
			t.Fatal(err)
		}
		result := value.(map[string]any)
		if result["total"] != 2 || len(result["items"].([]letter)) != want {
			t.Fatal(r.Page, result)
		}
	}
}

func TestImportantOfflineAndGrouped(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["INBOX"].data[5] = "References: <4@test>\r\n" + raw(5)
	syncOK(t, r, s, c)
	id := int64(count(t, s, "SELECT id FROM messages WHERE remote='INBOX' AND uid=4"))
	r.Action = "setImportant"
	r.Flagged = true
	r.IDs = []int64{id}
	if _, err := run(r, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	r.Group = true
	data, err := reopened.page(r)
	if err != nil {
		t.Fatal(err)
	}
	items := data.(map[string]any)["items"].([]letter)
	if len(items) != 2 || !items[0].Flagged || items[0].Count != 2 || items[1].Flagged {
		t.Fatal("wrong grouped flag")
	}
	msgs, err := reopened.read(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		if msg.Flagged != (msg.ID == id) {
			t.Fatal("flag spread to another card")
		}
	}
	r.ImportantOnly = true
	r.Size = 1
	for _, grouped := range []bool{false, true} {
		r.Group = grouped
		data, err := reopened.page(r)
		if err != nil {
			t.Fatal(err)
		}
		page := data.(map[string]any)
		matches := page["items"].([]letter)
		if len(matches) != 1 || matches[0].ID != id || len(matches[0].Members) != 1 ||
			!matches[0].Flagged || page["total"] != 1 || page["remaining"] != 0 {
			t.Fatal("important filter must use the marked member before ordering and pagination")
		}
	}
	r.Query = "no such subject"
	data, err = reopened.page(r)
	if err != nil || data.(map[string]any)["total"] != 0 {
		t.Fatal("important filter with search", err)
	}
	r.Query = ""
	r.Flagged = false
	r.IDs = items[0].Members
	if _, err = run(r, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, reopened, c)
	if count(t, reopened, "SELECT count(*) FROM importance") != 0 {
		t.Fatal("offline toggle not reconciled")
	}
}

func TestSidebarCountsUseEffectiveFolders(t *testing.T) {
	_, s, _ := setup(t)
	boxes := []folder{{"INBOX", systemFolders[0], "/", true, true}, {"D", systemFolders[2], "/", true, true}, {"S", systemFolders[3], "/", true, true}, {"T", systemFolders[4], "/", true, true}}
	if err := s.catalog(boxes, true); err != nil {
		t.Fatal(err)
	}
	for i, box := range boxes {
		if err := s.insert(box, 1, 1, letter{}, "", ""); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := s.insert(box, 1, 2, letter{Seen: true}, "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.Exec("UPDATE messages SET local_override=? WHERE remote='S'", systemFolders[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("UPDATE messages SET local_override=? WHERE remote='T'", systemFolders[0]); err != nil {
		t.Fatal(err)
	}
	counts, err := s.folderCounts()
	if err != nil {
		t.Fatal(err)
	}
	unread := counts["unread"].(map[string]int)
	if len(unread) != 1 || unread[systemFolders[0]] != 2 || counts["drafts"] != 3 {
		t.Fatal(counts)
	}
}

func TestUnreadProfileMatchesDockAndSelection(t *testing.T) {
	r, s, _ := setup(t)
	boxes := []folder{
		{"INBOX", "Входящие", "/", true, true}, {"Work", "Работа/Заказы", "/", true, true},
		{"Drafts", "Черновики", "/", true, true}, {"Junk", "Спам", "/", true, true},
		{"Trash", "Корзина", "/", true, true}, {"Sent", "Отправленные", "/", true, true},
	}
	if err := s.catalog(boxes, true); err != nil {
		t.Fatal(err)
	}
	add := func(box int, uid uint32, msg letter, local string) {
		t.Helper()
		if err := s.insert(boxes[box], 1, uid, msg, "", local); err != nil {
			t.Fatal(err)
		}
	}
	add(0, 1, letter{Date: 1, MessageID: "<one>", Subject: "Заказ"}, "")
	add(1, 1, letter{Date: 2, MessageID: "<two>", Refs: []string{"<one>"}, Subject: "Заказ", Flagged: true}, "")
	add(5, 1, letter{Date: 3, Subject: "Sent"}, "")
	add(4, 1, letter{Date: 4, Subject: "Offline"}, "Архив")
	add(0, 2, letter{Date: 5, Subject: "Заказ"}, "Корзина")
	add(0, 3, letter{Date: 6, Subject: "Заказ", Seen: true, Refs: []string{"<one>"}}, "")
	for _, i := range []int{2, 3, 4} {
		add(i, 2, letter{Date: 7, Subject: "Заказ", Refs: []string{"<one>"}}, "")
	}
	unread, err := s.unreadCounts()
	if err != nil || len(unread) != 4 {
		t.Fatal(unread, err)
	}
	r.UnreadOnly, r.Group, r.Folder = true, true, ""
	page := func(req request, total int) []letter {
		t.Helper()
		v, err := s.page(req)
		if err != nil {
			t.Fatal(err)
		}
		got := v.(map[string]any)
		if got["total"] != total || got["mailCount"] != total || got["remaining"] != 0 {
			t.Fatal(got)
		}
		return got["items"].([]letter)
	}
	all := page(r, 4)
	r.Page = 2
	all = append(all, page(r, 4)...)
	if len(all) != 4 {
		t.Fatal(all)
	}
	for i, path := range []string{"Архив", "Отправленные", "Работа/Заказы", "Входящие"} {
		row := all[i]
		if unread[path] != 1 || row.LocalFolder != path || row.Seen || row.Count != 1 ||
			!slices.Equal(row.Members, []int64{row.ID}) || len(row.ThreadMembers) != 0 {
			t.Fatalf("unexpected unread row for %s: %+v", path, row)
		}
	}
	r.Page, r.Query = 1, "заказ"
	if got := page(r, 2); len(got) != 2 {
		t.Fatal(got)
	}
	r.Action, r.ImportantOnly = "folderIDs", true
	if got := page(r, 1); len(got) != 1 || got[0].ID != all[2].ID {
		t.Fatal(got)
	}
	ids, err := run(r, func(progress) {})
	if err != nil || !slices.Equal(ids.([]int64), []int64{all[2].ID}) {
		t.Fatal(ids, err)
	}
	r.ImportantOnly, r.Query = false, ""
	ids, err = run(r, func(progress) {})
	if err != nil || len(ids.([]int64)) != 4 {
		t.Fatal(ids, err)
	}
	for _, row := range all {
		if !slices.Contains(ids.([]int64), row.ID) {
			t.Fatal("selection differs from paginated rows")
		}
	}
	if err := s.markOpened(all[2].ID); err != nil {
		t.Fatal(err)
	}
	r.IDs = ids.([]int64)
	refresh, err := s.page(r)
	if err != nil {
		t.Fatal(err)
	}
	updated := refresh.(map[string]any)
	var removed []int64
	if err := json.Unmarshal(updated["removedSelection"].(json.RawMessage), &removed); err != nil ||
		updated["total"] != 3 || !slices.Equal(removed, []int64{all[2].ID}) {
		t.Fatal("only the now-read message should leave the cross-page selection", updated, err)
	}
	r.Profile = "other"
	ids, err = run(r, func(progress) {})
	if err != nil || len(ids.([]int64)) != 0 {
		t.Fatal(ids, err)
	}
}

func TestGmailUnreadCopies(t *testing.T) {
	r, s, _ := setup(t)
	r.Endpoint.Host = "imap.gmail.com"
	inbox := folder{"INBOX", "Входящие", "/", true, true}
	all := folder{"[Gmail]/Вся почта", "Входящие", "/", true, true}
	if err := s.catalog([]folder{inbox, all}, true); err != nil {
		t.Fatal(err)
	}
	first := letter{MessageID: "<one@test>", Subject: "Новости", Date: 1}
	reply := letter{MessageID: "<two@test>", Subject: "Новости", Date: 2, Refs: []string{first.MessageID}}
	add := func(f folder, uid uint32, l letter, local string) {
		t.Helper()
		if err := s.insert(f, 1, uid, l, "", local); err != nil {
			t.Fatal(err)
		}
	}
	add(inbox, 1, first, inbox.Local)
	starred := first
	starred.Flagged = true
	add(all, 7, starred, "")
	view := func(want int) []letter {
		t.Helper()
		req := r
		req.Action, req.UnreadOnly, req.Group = "mailView", true, true
		v, err := run(req, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		result := v.(map[string]any)
		counts := result["counts"].(map[string]any)["unread"].(map[string]int)
		page := result["page"].(map[string]any)
		if counts[inbox.Local] != want || page["total"] != want || page["mailCount"] != want {
			t.Fatalf("want %d unread, counts=%v total=%v mailCount=%v", want, counts, page["total"], page["mailCount"])
		}
		return page["items"].([]letter)
	}
	rows := view(1)
	if len(rows) != 1 || rows[0].LocalFolder != inbox.Local ||
		count(t, s, "SELECT count(*) FROM messages WHERE id=? AND remote='INBOX'", rows[0].ID) != 1 {
		t.Fatal("expected a single inbox representative")
	}
	id := rows[0].ID
	filtered := r
	filtered.Action, filtered.UnreadOnly, filtered.ImportantOnly, filtered.Query = "folderIDs", true, true, "новости"
	ids, err := run(filtered, func(progress) {})
	if err != nil || len(ids.([]int64)) != 1 || ids.([]int64)[0] == id {
		t.Fatal("a filtered-out inbox copy hid the important label", ids, err)
	}
	add(inbox, 2, reply, "")
	add(all, 8, reply, "")
	r.Size = 1
	if rows := view(2); len(rows) != 1 || rows[0].Date != reply.Date {
		t.Fatal("separate unread reply missing")
	}
	r.Page = 2
	if rows := view(2); len(rows) != 1 || rows[0].ID != id {
		t.Fatal("deduplication must precede pagination")
	}
	r.Page, r.UnreadOnly, r.Action = 1, true, "folderIDs"
	selected, err := run(r, func(progress) {})
	if err != nil || len(selected.([]int64)) != 2 || !slices.Contains(selected.([]int64), id) {
		t.Fatal("select all differs from badge", selected, err)
	}
	r.Action, r.ID = "open", id
	if _, err := run(r, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	view(1)
	if count(t, s, "SELECT count(*) FROM seen_queue") != 2 ||
		count(t, s, "SELECT count(*) FROM messages WHERE stamp=1 AND seen=1") != 2 {
		t.Fatal("opening must mark both copies and only those copies")
	}
	r.Action, r.IDs = "batchSeen", []int64{id}
	for _, seen := range []bool{false, true} {
		r.Seen = seen
		if _, err := run(r, func(progress) {}); err != nil {
			t.Fatal(err)
		}
		if count(t, s, "SELECT count(*) FROM messages WHERE stamp=1 AND seen=?", seen) != 2 {
			t.Fatal("flag did not propagate to both copies")
		}
	}
	view(1)
}

func TestGmailCopyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*request, *folder, *letter, *letter)
	}{
		{"non-Gmail", func(r *request, _ *folder, _, _ *letter) { r.Endpoint.Host = "imap.gmail.com.example" }},
		{"other local folder", func(_ *request, f *folder, _, _ *letter) { f.Local = "Архив" }},
		{"same mailbox", func(_ *request, f *folder, _, _ *letter) { f.Remote = "INBOX" }},
		{"no Message-ID", func(_ *request, _ *folder, a, b *letter) { a.MessageID, b.MessageID = "", "" }},
		{"different ID", func(_ *request, _ *folder, _, b *letter) { b.MessageID = "<different@test>" }},
		{"different date", func(_ *request, _ *folder, _, b *letter) { b.Date++ }},
		{"different sender", func(_ *request, _ *folder, _, b *letter) { b.Address = "other@example.test" }},
		{"different subject", func(_ *request, _ *folder, _, b *letter) { b.Subject = "Other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, _ := setup(t)
			r.Endpoint.Host = "IMAP.GOOGLEMAIL.COM."
			a := letter{MessageID: "<reused@test>", Refs: []string{"<parent@test>"}, Date: 1}
			b := a
			inbox := folder{"INBOX", r.Folder, "/", true, true}
			all := folder{"[Gmail]/All Mail", r.Folder, "/", true, true}
			tc.change(&r, &all, &a, &b)
			if err := s.catalog([]folder{inbox, all}, true); err != nil {
				t.Fatal(err)
			}
			if err := s.insert(inbox, 1, 1, a, "", ""); err != nil {
				t.Fatal(err)
			}
			if err := s.insert(all, 1, 2, b, "", ""); err != nil {
				t.Fatal(err)
			}
			r.Action, r.UnreadOnly = "folderIDs", true
			ids, err := run(r, func(progress) {})
			if err != nil || len(ids.([]int64)) != 2 {
				t.Fatal("unrelated items merged", ids, err)
			}
			req := r
			req.UnreadOnly, req.Action = false, "list"
			want := 2
			if all.Local != inbox.Local {
				want = 1
			}
			if v, err := run(req, func(progress) {}); err != nil || v.(map[string]any)["mailCount"] != want {
				t.Fatal("unrelated messages in ordinary folder", v, err)
			}
			r.Action, r.Seen, r.IDs = "batchSeen", true, ids.([]int64)[:1]
			if _, err := run(r, func(progress) {}); err != nil || count(t, s, "SELECT count(*) FROM messages WHERE seen=1") != 1 {
				t.Fatal("unrelated item marked read", err)
			}
		})
	}
}

func TestGmailFolderCountsAndPages(t *testing.T) {
	r, s, _ := setup(t)
	inbox := folder{"INBOX", "Входящие", "/", true, true}
	all := folder{"[Gmail]/All Mail", inbox.Local, "/", true, true}
	star := folder{"[Gmail]/Starred", inbox.Local, "/", true, true}
	if err := s.catalog([]folder{inbox, all, star}, true); err != nil {
		t.Fatal(err)
	}
	insert := func(f folder, uid uint32, l letter, local string) int64 {
		t.Helper()
		if err := s.insert(f, 1, uid, l, "", local); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := s.QueryRow("SELECT id FROM messages WHERE remote=? AND uid=?", f.Remote, uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := letter{Subject: "First", MessageID: "<first@test>", Date: 10, Seen: true}
	reply := letter{Subject: "Reply", MessageID: "<reply@test>", Refs: []string{first.MessageID}, Date: 20}
	original := insert(inbox, 1, first, inbox.Local)
	hidden := insert(all, 8, first, "")
	second := insert(inbox, 2, reply, "")
	insert(all, 9, reply, "")
	reply.Body, reply.Flagged = "unique text", true
	flagged := insert(star, 3, reply, "")
	third := insert(all, 11, letter{Subject: "Archived", MessageID: "<archive@test>", Date: 30, Seen: true}, "")
	if _, err := s.Exec("INSERT INTO tags VALUES(?, 'tag'),(?, 'tag'),(?, 'tag')", second, flagged, hidden); err != nil {
		t.Fatal(err)
	}
	r.Endpoint.Host = "imap.gmail.com"
	runLocal := func(req request, action string) any {
		t.Helper()
		req.Action = action
		v, err := run(req, func(progress) {})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	page := func(req request, total, letters int) []letter {
		t.Helper()
		p := runLocal(req, "list").(map[string]any)
		if p["total"] != total || p["mailCount"] != letters {
			t.Fatalf("got %v rows and %v letters, want %d and %d", p["total"], p["mailCount"], total, letters)
		}
		return p["items"].([]letter)
	}
	checkIDs := func(req request, want ...int64) {
		t.Helper()
		got := runLocal(req, "folderIDs").([]int64)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatal("selection", got, want)
		}
	}
	rows := page(r, 3, 3)
	if len(rows) != 2 || rows[0].ID != third || rows[1].ID != second {
		t.Fatal("expected newest letter and canonical INBOX reply")
	}
	r.Page = 2
	if rows := page(r, 3, 3); len(rows) != 1 || rows[0].ID != original {
		t.Fatal("second page did not start with original")
	}
	r.ID = hidden
	location := runLocal(r, "locate").(map[string]any)
	if location["position"] != 2 || location["id"] != original {
		t.Fatal("did not resolve hidden label", location)
	}
	r.Page, r.PageCount = 1, 2
	if len(page(r, 3, 3)) != 3 {
		t.Fatal("extended page")
	}
	checkIDs(r, original, second, third)
	r.Group = true
	grouped := page(r, 2, 3)
	if len(grouped) != 2 || grouped[1].Count != 2 || len(grouped[1].Members) != 2 || len(grouped[1].ThreadMembers) != 2 {
		t.Fatal("duplicates in conversation or selection", grouped)
	}
	r.ID = grouped[1].ID
	children := runLocal(r, "threadOutline").([]letter)
	if len(children) != 2 || !slices.Equal(children[0].Members, []int64{original}) || !slices.Equal(children[1].Members, []int64{second}) {
		t.Fatal("expanded checkboxes differ from the list")
	}
	checkIDs(r, original, second, third)
	r.Group, r.Query = false, "reply"
	page(r, 1, 1)
	checkIDs(r, second)
	r.Query = "unique text"
	checkIDs(r, flagged)
	r.UnreadOnly = true
	checkIDs(r, flagged)
	r.UnreadOnly = false
	r.Query, r.Tag = "", "tag"
	page(r, 2, 2)
	checkIDs(r, second, hidden)
	r.Tag, r.ImportantOnly = "", true
	checkIDs(r, flagged)
	if count(t, s, "SELECT count(*) FROM messages") != 6 || count(t, s, "SELECT count(*) FROM seen_queue") != 0 {
		t.Fatal("listing changed stored mail")
	}
	if _, err := s.Exec("UPDATE messages SET seen=1 WHERE id=?", second); err != nil {
		t.Fatal(err)
	}
	r.ImportantOnly = false
	if page(r, 3, 3)[1].Seen {
		t.Fatal("an unread label must remain visible until flags agree")
	}
	if _, err := s.Exec("DELETE FROM messages WHERE id=?", original); err != nil {
		t.Fatal(err)
	}
	checkIDs(r, hidden, second, third)
}

func TestLocateAndExtendFolderPage(t *testing.T) {
	r, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	r.Size = 1
	for _, group := range []bool{false, true} {
		r.Group = group
		for _, folder := range []string{"Входящие", "Отправленные"} {
			r.Folder = folder
			r.Page = 1
			r.PageCount = 20
			value, err := s.page(r)
			if err != nil {
				t.Fatal(err)
			}
			all := value.(map[string]any)["items"].([]letter)
			for i, item := range all {
				for _, id := range item.Members {
					r.ID = id
					location, err := s.locate(r)
					if err != nil {
						t.Fatal(err)
					}
					result := location.(map[string]any)
					if result["folder"] == folder && result["position"] != i {
						t.Fatalf("position %+v want %d", result, i)
					}
				}
				r.Page = i + 1
				r.PageCount = 1
				value, err = s.page(r)
				if err != nil {
					t.Fatal(err)
				}
				one := value.(map[string]any)["items"].([]letter)
				if len(one) != 1 || one[0].ID != item.ID {
					t.Fatal("range does not match individual pages")
				}
			}
		}
	}
}
