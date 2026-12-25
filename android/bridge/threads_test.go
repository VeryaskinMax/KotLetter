package bridge

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func BenchmarkGroupedFolder(b *testing.B) {
	m, db := benchmarkMailCache(b)
	if _, err := db.Exec("UPDATE messages SET thread='t'||(id%12000)"); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		raw, err := m.GroupedFolderPage(sourceBox, "", false, false, 1)
		var result struct {
			Page struct {
				Total, MailCount int
				Items            []searchLetter
			}
		}
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Page.Total != 12000 || result.Page.MailCount != 17000 || len(result.Page.Items) != extendedSize {
			b.Fatal("invalid grouped page", err)
		}
	}
}

func conversationFixture(t *testing.T) (*Mailbox, *sql.DB) {
	t.Helper()
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
 INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
  ('Sent','Отправленные','/',1,1,11),('Drafts','Черновики','/',1,1,12),('Old','Отключена','/',1,0,13);
 INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
 (-9043372036854775891,'INBOX',10,1,'chain',10,'anna','Тема',0,'{"MessageID":"<a>","Sender":"Анна","Body":"Начало"}'),
 (-2,'INBOX',10,2,'chain',20,'anna','Re: Тема',1,'{"MessageID":"<b>","Refs":["<a>"],"Body":"Ответ"}'),
 (-3,'INBOX',10,3,'other',30,'anna','Тема',0,'{"MessageID":"<c>"}'),
 (-4,'Sent',11,1,'chain',40,'self','Новая тема',1,
   json_object('MessageID','<d>','ParentID','<b>','Sender','Я','To','anna@fixture.test','Body',?,'HTML','<script>private</script><p>Текст</p>')),
 (-5,'INBOX',9,4,'chain',50,'ignored','старый UIDVALIDITY',0,'{}'),
 (-6,'Old',13,3,'chain',60,'ignored','отключена',0,'{}'),
 (-7,'Drafts',12,1,'chain',70,'ignored','черновик',0,'{}');
 INSERT INTO importance VALUES(-9043372036854775891,1,0)`, strings.Repeat("Я", 300))
	return m, db
}

func grouped(t *testing.T, m *Mailbox, folder string, unread, important bool, page, total, count, badge int) []searchLetter {
	t.Helper()
	raw, err := m.GroupedFolderPage(folder, "", unread, important, page)
	var v struct {
		Page struct {
			Total, MailCount int
			Items            []searchLetter
		}
		Counts struct{ Unread map[string]int }
	}
	if err != nil || json.Unmarshal(raw, &v) != nil || v.Page.Items == nil || v.Page.Total != total || v.Page.MailCount != count || v.Counts.Unread[folder] != badge {
		t.Fatalf("wrong page %s %v", raw, err)
	}
	return v.Page.Items
}

func outline(t *testing.T, m *Mailbox, id int64, want ...int64) []outlineLetter {
	t.Helper()
	raw, err := m.ThreadOutline(id)
	var cards []outlineLetter
	if err != nil || json.Unmarshal(raw, &cards) != nil || len(cards) != len(want) || bytes.Contains(raw, []byte("private")) {
		t.Fatalf("wrong outline %s %v", raw, err)
	}
	for i, c := range cards {
		if c.ID != want[i] || c.LocalFolder == "" || !slices.Contains(c.Members, c.ID) {
			t.Fatalf("wrong outline %+v", cards)
		}
	}
	return cards
}

func TestListAttachmentCounts(t *testing.T) {
	m, db := conversationFixture(t)
	draftSQL(t, db, `UPDATE messages SET content=json_set(content,'$.Files',
	  json('[{"Name":"one.pdf","Media":"application/pdf","CID":"file@id"},{"Key":"two"},{"Name":"logo.png","CID":"logo"},{"Key":"pixel"}]'),
	  '$.HTML','kotletter-image://local/pixel') WHERE id=?;
	  UPDATE messages SET content=json_set(content,'$.Files',json('[{"Name":"three.txt"}]')) WHERE id=-2;
	  UPDATE messages SET content=json_set(content,'$.Files',json('[{"CID":"inline","Name":"photo.jpg"}]')) WHERE id=-3;
	  INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
	  SELECT -8,'Sent',11,2,thread,stamp,sender,subject,seen,content FROM messages WHERE id=-2`, largeID)

	raw, err := m.FolderPage(sourceBox, "", false, false, 1)
	var page struct{ Page senderPage }
	if err != nil || json.Unmarshal(raw, &page) != nil || len(page.Page.Items) != 3 {
		t.Fatalf("wrong page %s %v", raw, err)
	}
	for i, want := range []int{0, 1, 2} {
		if got := page.Page.Items[i].AttachmentCount; got != want {
			t.Fatalf("row %d has %d files, want %d", i, got, want)
		}
	}
	// The latest reply has no files. Count the other two cards exactly once.
	rows := grouped(t, m, sourceBox, false, false, 1, 2, 3, 2)
	if rows[0].ID != -4 || rows[0].AttachmentCount != 3 || rows[1].AttachmentCount != 0 {
		t.Fatal(rows)
	}
	cards := outline(t, m, -2, largeID, -2, -4)
	if cards[0].AttachmentCount != 2 || cards[1].AttachmentCount != 1 || cards[2].AttachmentCount != 0 {
		t.Fatal(cards)
	}
	hits := runSearch(t, m, `{"folder":"Входящие","limit":10,"attachments":true}`, 2, 2)
	if !hits[0].Attachment || hits[0].Letter.AttachmentCount != 1 || hits[1].Letter.AttachmentCount != 2 {
		t.Fatal(hits)
	}
	marked := grouped(t, m, sourceBox, false, true, 1, 1, 1, 2)
	if marked[0].AttachmentCount != 2 {
		t.Fatal(marked)
	}
}

func TestGroupedFolderPreviewAndSelection(t *testing.T) {
	m, db := conversationFixture(t)
	rows := grouped(t, m, sourceBox, false, false, 1, 2, 3, 2)
	if len(rows) != 2 || rows[1].ID != -3 || rows[1].Count != 1 {
		t.Fatal(rows)
	}
	v := rows[0]
	if v.ID != -4 || v.Count != 3 || !v.FromSent || v.LocalFolder != "Отправленные" || v.To != "anna@fixture.test" ||
		v.Seen || !v.Flagged || !slices.Equal(v.Members, []int64{-2, largeID}) {
		t.Fatal(v)
	}
	rows = grouped(t, m, "Отправленные", false, false, 1, 1, 1, 0)
	if len(rows) != 1 || rows[0].Count != 3 || !slices.Equal(rows[0].Members, []int64{-4}) || rows[0].Flagged {
		t.Fatal(rows)
	}
	// A more recent answer in INBOX changes the sent preview, not the source of a batch.
	draftSQL(t, db, "UPDATE messages SET stamp=45 WHERE id=-2")
	rows = grouped(t, m, "Отправленные", false, false, 1, 1, 1, 0)
	if rows[0].ID != -2 || rows[0].FromSent || rows[0].LocalFolder != sourceBox || !slices.Equal(rows[0].Members, []int64{-4}) {
		t.Fatal(rows)
	}
	rows = grouped(t, m, sourceBox, false, true, 1, 1, 1, 2)
	if len(rows) != 1 || rows[0].ID != largeID || rows[0].Count != 1 || !rows[0].Flagged {
		t.Fatal(rows)
	}
	rows = grouped(t, m, sourceBox, true, false, 1, 2, 2, 2)
	if len(rows) != 2 || rows[0].Count != 1 || rows[1].Count != 1 || rows[1].ID != largeID {
		t.Fatal(rows)
	}
	rows = grouped(t, m, "Черновики", false, false, 1, 1, 1, 1)
	if len(rows) != 1 || rows[0].ID != -7 || rows[0].Count != 1 {
		t.Fatal(rows)
	}
}

func TestThreadOutlineAndExactCard(t *testing.T) {
	m, db := conversationFixture(t)
	cards := outline(t, m, -2, largeID, -2, -4)
	if cards[0].Seen || !cards[0].Flagged || cards[1].Flagged || cards[1].ParentID != "<a>" ||
		cards[2].ParentID != "<b>" || !cards[2].FromSent || len([]rune(cards[2].Body)) != 200 {
		t.Fatal(cards)
	}
	raw, err := m.OpenSingle(-4)
	var card readerCard
	if err != nil || json.Unmarshal(raw, &card) != nil || card.ID != -4 || card.FromSent != true || card.LocalFolder != "Отправленные" ||
		card.Body != strings.Repeat("Я", 300) || strings.Contains(card.HTML, "private") || !card.Seen || card.Flagged {
		t.Fatalf("wrong full card %s %v", raw, err)
	}
	raw, err = m.OpenSingle(largeID)
	if err != nil || json.Unmarshal(raw, &card) != nil || card.ID != largeID || card.Seen || !card.Flagged || card.Body != "Начало" || card.FromSent {
		t.Fatal(card, err)
	}
	requireFlags(t, m, largeID, false, true, 0)
	for _, id := range []int64{-5, -6, -7, 888} {
		_, err = m.ThreadOutline(id)
		checkError(t, err, "stale")
		_, err = m.OpenSingle(id)
		checkError(t, err, "stale")
	}
	draftSQL(t, db, "UPDATE folders SET present=0 WHERE remote='Sent'")
	outline(t, m, -2, largeID, -2)
	_, err = m.OpenSingle(-4)
	checkError(t, err, "stale")
}

func TestGroupedFolderSearchAndQueue(t *testing.T) {
	m, db := conversationFixture(t)
	page := runSearch(t, m, `{"group":true,"folder":"Входящие","query":"ТЕМА","limit":10}`, 2, 2)
	if page[0].Folder != sourceBox || page[0].Letter.LocalFolder != "Отправленные" || page[0].Letter.ID != -4 || !slices.Equal(page[0].Letter.Members, []int64{-2, largeID}) {
		t.Fatal(page)
	}
	runSearch(t, m, `{"group":true,"folder":"Входящие","query":"Новая тема","limit":10}`, 0, 0)
	runSearch(t, m, `{"group":true,"query":"ТЕМА","limit":10}`, 4, 4)
	page = runSearch(t, m, `{"group":true,"folder":"Входящие","from":"anna","important":true,"limit":10}`, 1, 1)
	if page[0].Letter.ID != largeID || page[0].Letter.Count != 1 {
		t.Fatal(page)
	}
	runSearch(t, m, `{"group":true,"folder":"Входящие","unread":true,"limit":10}`, 2, 2)
	draftSQL(t, db, `UPDATE messages SET pending='Архив' WHERE id IN (-2,-4)`)
	rows := grouped(t, m, sourceBox, false, false, 1, 3, 3, 2)
	if len(rows) != 3 || rows[1].ID != -2 || rows[1].Pending != "Архив" || !slices.Equal(rows[1].Members, []int64{-2}) || rows[2].Count != 1 || rows[2].ID != largeID {
		t.Fatal(rows)
	}
	outline(t, m, -2, -2)
	outline(t, m, largeID, largeID)
	raw, err := m.OpenSingle(-2)
	var card readerCard
	if err != nil || json.Unmarshal(raw, &card) != nil || card.Pending != "Архив" {
		t.Fatal(card, err)
	}
}

func TestGroupedCopiesAndGmailIdentities(t *testing.T) {
	m, db := conversationFixture(t)
	draftSQL(t, db, `UPDATE messages SET content=json_set(content,'$.MessageID','<b>') WHERE id=-4`)
	rows := grouped(t, m, sourceBox, false, false, 1, 2, 3, 2)
	// Same Message-ID. Preserve rank by the newest stamp while preferring
	// the source copy. Expanding a specific copy must always retain its ID.
	if len(rows) != 2 || rows[0].Count != 2 || rows[0].ID != -2 || rows[0].Date != 20 {
		t.Fatal(rows)
	}
	outline(t, m, -2, largeID, -2)
	outline(t, m, -4, largeID, -4)
	// The oldest card and the preferred preview are separate IDs. A newer
	// duplicate outside the selection must not hide the matching copy.
	raw, err := m.ThreadSelection(largeID, moveIDs(largeID, -2, -3, -6))
	var chosen []outlineLetter
	if err != nil || json.Unmarshal(raw, &chosen) != nil || len(chosen) != 2 || chosen[0].ID != largeID || chosen[1].ID != -2 {
		t.Fatalf("incorrect restricted outline %s %v", raw, err)
	}
	_, err = m.ThreadSelection(largeID, moveIDs(-2))
	checkError(t, err, "stale")
	_, err = m.ThreadSelection(largeID, []byte("[]"))
	checkError(t, err, "invalid")
	draftSQL(t, db, `CREATE INDEX gmail_identity ON messages(thread,stamp,json_extract(content,'$.MessageID'),remote,local_override,sender,subject,seen)`)
	rows = grouped(t, m, sourceBox, false, false, 1, 2, 3, 2)
	// Reused Message-ID with a different timestamp, sender and subject.
	if len(rows) != 2 || rows[0].Count != 3 || rows[0].ID != -4 {
		t.Fatal(rows)
	}
	outline(t, m, -2, largeID, -2, -4)
}

func TestGroupedPageBoundaries(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
   WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<405)
   INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
   SELECT n,'INBOX',10,n,'t'||(n%202),99,'sender','Тема',0,'{}' FROM ids`)
	seen := make(map[int64]bool)
	for i, size := range []int{200, 2, 0} {
		rows := grouped(t, m, sourceBox, false, false, i+1, 202, 405, 405)
		if len(rows) != size {
			t.Fatal("wrong page size", i, len(rows))
		}
		for index, row := range rows {
			if row.ID != int64(405-i*200-index) || row.Count != len(row.Members) {
				t.Fatal(row)
			}
			for _, id := range row.Members {
				if seen[id] {
					t.Fatal("duplicate", id)
				}
				seen[id] = true
			}
		}
	}
	if len(seen) != 405 {
		t.Fatal("missing messages", len(seen))
	}
	hits := runSearch(t, m, `{"group":true,"folder":"Входящие","offset":200,"limit":10}`, 202, 2)
	if hits[0].Letter.ID != 205 || hits[1].Letter.ID != 204 {
		t.Fatal(hits)
	}
	_, err := m.GroupedFolderPage(sourceBox, "", false, false, 0)
	checkError(t, err, "invalid")
}

func TestGroupedMatchesDesktopMailView(t *testing.T) {
	m, db := conversationFixture(t)
	// The desktop contract receives the current catalog. Remove the deliberately
	// invalid and disabled copies used by the Android UIDVALIDITY checks above.
	draftSQL(t, db, `DELETE FROM messages WHERE id IN (-5,-6,-7);
   UPDATE messages SET content=json_set(content,'$.Sender',coalesce(json_extract(content,'$.Sender'),sender),
    '$.Address','fixture@example.test','$.Body',coalesce(json_extract(content,'$.Body'),''))`)
	for _, source := range []string{sourceBox, "Отправленные"} {
		for _, important := range []bool{false, true} {
			for _, query := range []string{"", "Тема", "Начало"} {
				desktop, err := execute(m.root, map[string]any{"action": "mailView", "folder": source, "group": true, "size": extendedSize, "page": 1, "importantOnly": important, "query": query})
				if err != nil {
					t.Fatal(err)
				}
				android, err := m.GroupedFolderPage(source, query, false, important, 1)
				if err != nil {
					t.Fatal(err)
				}
				type page struct {
					Page struct {
						Total, MailCount int
						Items            []searchLetter
					}
				}
				var want, got page
				if json.Unmarshal(desktop, &want) != nil || json.Unmarshal(android, &got) != nil || want.Page.Total != got.Page.Total ||
					want.Page.MailCount != got.Page.MailCount || len(want.Page.Items) != len(got.Page.Items) {
					t.Fatalf("wrong grouped totals %s %t %s", source, important, query)
				}
				for i, a := range got.Page.Items {
					d := want.Page.Items[i]
					slices.Sort(a.Members)
					slices.Sort(d.Members)
					if a.ID != d.ID || a.Count != d.Count || a.FromSent != d.FromSent || a.Date != d.Date || a.Flagged != d.Flagged ||
						a.Seen != d.Seen || !slices.Equal(a.Members, d.Members) {
						t.Fatalf("desktop mismatch %s %t %s, got %+v want %+v", source, important, query, a, d)
					}
				}
			}
		}
	}
}
