package bridge

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestOtherMessages(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
    INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
    ('Extra','Extra','/',1,1,11),('Hidden','Hidden','/',1,0,12),
    ('Sent','Отправленные','/',1,1,13),('Drafts','Черновики','/',1,1,14);
    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
    (1,'INBOX',10,1,'current',12,'Alice alice@a.test','First',1,'{"Address":"Alice@a.test","Recipients":["me@a.test"],"Copies":["Bob@a.test"]}'),
    (2,'INBOX',10,2,'current',13,'Carol carol@a.test','Second',1,'{"Address":"carol@a.test","Recipients":["ME@a.test","alice@a.test"]}'),
    (3,'INBOX',10,3,'other',6,'Alice alice@a.test','older',0,'{}'),
    (4,'Extra',11,4,'other',10,'Alice ALICE@a.test','latest',1,'{"Body":"hello","Address":"ALICE@a.test","Files":[{"Name":"doc.pdf"}]}'),
    (-5,'Extra',11,5,'copy',10,'Bob bob@a.test','cc',0,'{}'),
    (6,'INBOX',10,6,'self',11,'Me me@a.test','self',0,'{}'),
    (7,'INBOX',10,7,'third',9,'Carol carol@a.test','third',1,'{}'),
    (8,'Hidden',12,8,'hidden',20,'Alice alice@a.test','hidden',0,'{}'),
    (9,'Sent',13,9,'sent',21,'Alice alice@a.test','sent',0,'{}'),
    (10,'Drafts',14,10,'draft',22,'Alice alice@a.test','draft',0,'{}'),
    (11,'INBOX',9,11,'old',23,'Alice alice@a.test','invalid',0,'{}'),
    (12,'INBOX',10,12,'similar',24,'Malice malice@a.test','suffix',0,'{}')`)
	read := func(cards string, size int, date, id int64, total int, ids ...int64) senderPage {
		t.Helper()
		raw, err := m.OtherMessages(1, []byte(cards), "me@a.test", size, date, id)
		var p senderPage
		if err != nil || json.Unmarshal(raw, &p) != nil || p.Total != total || len(p.Items) != len(ids) {
			t.Fatalf("got %s, %v", raw, err)
		}
		for i, v := range ids {
			if p.Items[i].ID != v {
				t.Fatalf("%s", raw)
			}
		}
		return p
	}
	first := read("[1,2]", 1, 0, 0, 3, 4)
	v := first.Items[0]
	if len(first.Peers) != 3 || v.Seen || v.LocalFolder != "Extra" || v.Body != "hello" || v.AttachmentCount != 1 {
		t.Fatal(first)
	}
	read("[1,2]", 1, v.Date, v.ID, 2, -5)
	read("[1,2]", 2, 10, -5, 1, 7)
	read("[1,2]", 2, 9, 7, 0)
	read("[1]", 20, 0, 0, 2, 4, -5)
	var seen bool
	if err := db.QueryRow("SELECT seen FROM messages WHERE id=-5").Scan(&seen); err != nil || seen {
		t.Fatal("preview modified unread state", err)
	}
	_, err := m.OtherMessages(1, []byte("[2]"), "", 20, 0, 0)
	checkError(t, err, "stale")
	_, err = m.OtherMessages(1, []byte("[1]"), "", 0, 0, 0)
	checkError(t, err, "invalid")
}

func TestSizedFolderPage(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
    WITH RECURSIVE generate(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM generate WHERE n<41)
    INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
    SELECT n,'INBOX',10,n,'t'||n,n,'s','sub',0,'{}' FROM generate`)
	for _, group := range []bool{false, true} {
		for _, size := range []int{20, 25, 50, 100, 200} {
			var got []int64
			for page := 1; (page-1)*size < 41; page++ {
				raw, err := m.SizedFolderPage(sourceBox, "", false, false, page, size, group)
				var v struct{ Page senderPage }
				if err != nil || json.Unmarshal(raw, &v) != nil || v.Page.Total != 41 || len(v.Page.Items) != min(size, 41-(page-1)*size) {
					t.Fatalf("%s %v", raw, err)
				}
				for _, item := range v.Page.Items {
					got = append(got, item.ID)
				}
			}
			var want []int64
			for i := int64(41); i > 0; i-- {
				want = append(want, i)
			}
			if !slices.Equal(got, want) {
				t.Fatal(got)
			}
		}
	}
	for _, size := range []int{-1, 0, 201} {
		_, err := m.SizedFolderPage(sourceBox, "", false, false, 1, size, false)
		checkError(t, err, "invalid")
	}
}
