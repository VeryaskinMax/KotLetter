package bridge

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestCombinedGmailFolder(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
    INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
      ('[Gmail]/Вся почта','Входящие','/',1,1,11),('[Gmail]/Помеченные','Входящие','/',1,1,12);
    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
      (1,'INBOX',10,1,'a',10,'x','First',1,'{"MessageID":"<a>"}'),
      (2,'[Gmail]/Вся почта',11,1,'a',10,'x','First',0,'{"MessageID":"<a>","Body":"needle"}'),
      (3,'[Gmail]/Помеченные',12,1,'a',10,'x','First',0,'{"MessageID":"<a>"}'),
      (4,'[Gmail]/Вся почта',11,2,'b',20,'x','Second',0,'{"MessageID":"<b>"}'),
      (5,'[Gmail]/Помеченные',12,2,'b',20,'x','Second',0,'{"MessageID":"<b>"}'),
      (6,'[Gmail]/Вся почта',11,3,'c',30,'x','Third',1,'{"MessageID":"<c>"}');
    UPDATE messages SET content=json_set(content,'$.Sender','sender','$.Address','fixture@example.test',
        '$.Body',coalesce(json_extract(content,'$.Body'),''));
    INSERT INTO importance VALUES(3,1,0)`)
	for _, c := range []struct {
		query             string
		unread, important bool
		ids               []int64
	}{
		{"", false, false, []int64{6, 5, 1}},
		{"", true, false, []int64{5, 3}},
		{"", false, true, []int64{3}},
		{"needle", false, false, []int64{2}},
	} {
		desktop, err := execute(m.root, map[string]any{"action": "mailView", "folder": sourceBox, "size": extendedSize, "page": 1, "endpoint": map[string]any{"host": "imap.gmail.com"}, "unreadOnly": c.unread, "importantOnly": c.important, "query": c.query})
		if err != nil {
			t.Fatal(err)
		}
		android, err := m.FolderPage(sourceBox, c.query, c.unread, c.important, 1)
		if err != nil {
			t.Fatal(err)
		}
		for name, raw := range map[string][]byte{"desktop": desktop, "android": android} {
			var v struct {
				Page struct {
					Total int
					Items []searchLetter
				}
				Counts struct{ Unread map[string]int }
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			var ids []int64
			for _, item := range v.Page.Items {
				ids = append(ids, item.ID)
			}
			if !slices.Equal(ids, c.ids) || v.Page.Total != len(c.ids) || v.Counts.Unread[sourceBox] != 2 {
				t.Fatalf("%s %v: got %s", name, c, raw)
			}
		}
	}
	grouped(t, m, sourceBox, false, false, 1, 3, 3, 2)
	runSearch(t, m, `{"limit":10}`, 3, 3)
	runSearch(t, m, `{"folder":"Входящие","limit":10,"unread":true}`, 2, 2)
	s, err := m.readSummary(true)
	if err != nil || s.Loaded != 6 || len(s.Folders) != 3 {
		t.Fatal(s, err)
	}
	for _, f := range s.Folders {
		if f.LocalLoaded != 3 || f.LocalUnread != 2 {
			t.Fatal(f)
		}
	}
	draftSQL(t, db, `UPDATE folders SET valid=100 WHERE remote='INBOX';
        UPDATE folders SET selected=0 WHERE remote='[Gmail]/Помеченные'`)
	grouped(t, m, sourceBox, false, false, 1, 3, 3, 2)
	hits := runSearch(t, m, `{"limit":10}`, 3, 3)
	if hits[1].Letter.ID != 4 || hits[2].Letter.ID != 2 {
		t.Fatal("stale or disabled label suppressed a current message")
	}
}

func TestCombinedSentFolder(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
        ('Sent','Отправленные','/',1,1,10),('Отправленные','Отправленные','/',1,1,11);
    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
        (1,'Sent',10,1,'a',10,'x','First',0,'{"MessageID":"<a>"}'),
        (2,'Отправленные',11,1,'a',10,'x','First',1,'{"MessageID":"<a>"}')`)
	runSearch(t, m, `{"folder":"Отправленные","limit":10}`, 2, 2)
	grouped(t, m, "Отправленные", false, false, 1, 1, 2, 1)
	s, err := m.readSummary(false)
	if err != nil || s.Loaded != 2 || len(s.Folders) != 3 {
		t.Fatal(s, err)
	}
	for _, f := range s.Folders {
		if f.Local == "Отправленные" && (f.LocalLoaded != 2 || f.LocalUnread != 1 || f.Loaded != 1) {
			t.Fatal(f)
		}
	}
}
