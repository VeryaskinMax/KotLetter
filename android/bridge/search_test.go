package bridge

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func makeSearch(t *testing.T, m *Mailbox) *MailSearch {
	t.Helper()
	s, err := NewMailSearch(filepath.Dir(filepath.Dir(m.root)), filepath.Base(m.root))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runSearch(t *testing.T, m *Mailbox, raw string, total, items int) []searchHit {
	t.Helper()
	data, err := makeSearch(t, m).Run([]byte(raw))
	var page searchPage
	if err != nil || json.Unmarshal(data, &page) != nil || page.Items == nil || page.Total != total || len(page.Items) != items {
		t.Fatalf("%s: got %s (%v), want %d total and %d on page", raw, data, err, total, items)
	}
	for _, h := range page.Items {
		if (h.Letter == nil) == (h.Draft == nil) || h.Folder == "" {
			t.Fatalf("invalid hit %+v", h)
		}
	}
	return page.Items
}

func TestMailSearchFieldsAndFilters(t *testing.T) {
	m, db := draftFixture(t)
	body := strings.Repeat("Б", 240) + " Фраза для проверки"
	draftSQL(t, db, `UPDATE folders SET valid=10 WHERE remote='INBOX';
		INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES ('archive','Архив','/',1,1,11);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
		(-100,'INBOX',10,1,'t',100,'Пётр petr@example.org','Счёт 50%_скидка',0,
			json_object('Sender','Пётр','Address','petr@example.org','To','Ирина','CC','Копия@example.org','Body',?,
			'Files',json_array(json_object('Key','f1','Name','Отчёт.pdf')))),
		(101,'archive',11,1,'t',101,'Анна a@example.org','Счёт',1,'{"Files":[{"CID":"image@1","Name":"signature.png"}]}'),
		(102,'archive',11,2,'t',-1,'Иван','100',0,'{"HTML":"kotletter-image://local/image","Files":[{"Key":"image","Location":"photo"}]}');
		INSERT INTO importance VALUES(-100,1,1)`, body)
	for _, q := range []string{"пЁтР", "PETR@", "сЧЁТ 50", "  ФрАзА ДЛЯ  ", "ИРИНА", "копия@", "%_"} {
		raw, _ := json.Marshal(map[string]any{"query": q, "limit": 10})
		h := runSearch(t, m, string(raw), 1, 1)[0]
		if h.Letter == nil || h.Letter.ID != -100 || h.Letter.Sender != "Пётр" || h.Letter.Address != "petr@example.org" ||
			h.Letter.Seen || !h.Letter.Flagged || !h.Attachment || h.Folder != "Входящие" || h.Letter.Body != strings.Repeat("Б", 200) {
			t.Fatal(h)
		}
	}
	runSearch(t, m, `{"limit":10,"query":"ПРОВЕРКИ","from":"Пётр","to":"Копия","subject":"счёт","attachments":true,"unread":true,"important":true,"since":100,"until":101}`, 1, 1)
	runSearch(t, m, `{"limit":10,"from":"petr@","to":"Ирина"}`, 1, 1)
	runSearch(t, m, `{"limit":10,"from":"Ирина"}`, 0, 0)
	runSearch(t, m, `{"limit":10,"to":"petr@"}`, 0, 0)
	runSearch(t, m, `{"limit":10,"subject":"Копия"}`, 0, 0)
	runSearch(t, m, `{"limit":10,"query":"Отчёт.pdf"}`, 0, 0)
	runSearch(t, m, `{"limit":10,"query":"' OR 1=1 --"}`, 0, 0)
	runSearch(t, m, `{"limit":10,"query":"счёт","folder":"Архив"}`, 1, 1)
	runSearch(t, m, `{"limit":10,"query":"счёт","unread":true}`, 1, 1)
	runSearch(t, m, `{"limit":10,"important":true}`, 1, 1)
	runSearch(t, m, `{"limit":10,"attachments":true}`, 1, 1)
	runSearch(t, m, `{"limit":10,"since":-1,"until":0}`, 1, 1)
	runSearch(t, m, `{"limit":10,"since":0}`, 2, 2)
	if _, err := os.Stat(filepath.Join(m.root, "settings")); !os.IsNotExist(err) {
		t.Fatal("search created a settings directory", err)
	}
}

func TestMailSearchCurrentFoldersOnly(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=42;
		INSERT INTO folders(remote,local,delimiter,selectable,selected,present,valid) VALUES
			('hidden','Входящие','/',1,0,1,42),('gone','Пропала','/',1,1,0,42),
			('parent','Родитель','/',0,1,1,42),('bad','','/',1,1,1,42);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
			SELECT rowid,remote,valid,1,'t',100,'sender','match',0,'{}' FROM folders;
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
			(11,'INBOX',41,1,'t',101,'sender','match',0,'{}'),
			(12,'INBOX',42,0,'t',102,'sender','match',0,'{}'),
			(13,'missing',42,1,'t',103,'sender','match',0,'{}')`)
	h := runSearch(t, m, `{"query":"match","limit":1}`, 1, 1)[0]
	if _, err := m.MessageFlags(h.Letter.ID); err != nil {
		t.Fatal(err)
	}
	draftSQL(t, db, "UPDATE folders SET valid=43 WHERE remote='INBOX'")
	runSearch(t, m, `{"folder":"Входящие","query":"match","limit":1}`, 0, 0)
	_, err := m.MessageFlags(h.Letter.ID)
	checkError(t, err, "stale")
}

func TestMailSearchDraftsMergedAndPaginated(t *testing.T) {
	m, db := draftFixture(t)
	d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, CC: "Скрытая копия", Subject: "Новый текст", Body: strings.Repeat("Я", 300) + " локальная версия"})
	path, err := m.draftPathForKey(d.Key)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Unix(100, 0)
	if err = os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	draftSQL(t, db, `UPDATE folders SET valid=9 WHERE remote='INBOX';
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
			(1,'INBOX',9,1,'t',100,'a','one',0,'{}'),
			(2,'INBOX',9,2,'t',100,'a','two',0,'{}'),
			(3,'INBOX',9,3,'t',110,'a','three',0,'{}'),
			(4,'Drafts',71,4,'t',120,'b','Старый текст',0,'{}'),
			(5,'Drafts',71,5,'t',100,'b','Серверный текст',0,'{"CC":"копия","Files":[{"Name":"a.pdf"}]}');
		INSERT INTO draft_links(key,remote,valid,uid,digest) VALUES(?,'Drafts',71,4,'old')`, d.Key)
	first := runSearch(t, m, `{"limit":2}`, 5, 2)
	second := runSearch(t, m, `{"limit":2,"offset":2}`, 5, 2)
	last := runSearch(t, m, `{"limit":2,"offset":4}`, 5, 1)
	runSearch(t, m, `{"limit":2,"offset":5}`, 5, 0)
	if first[0].Letter.ID != 3 || first[1].Draft.Key != d.Key || first[1].Draft.Revision != d.Revision ||
		!first[1].Draft.Local || second[0].Draft.Key != "server-5" || second[0].Draft.AttachmentCount != 1 || !second[0].Attachment ||
		second[1].Letter.ID != 2 || last[0].Letter.ID != 1 {
		t.Fatal("unstable tie order or duplicate server draft")
	}
	raw, _ := json.Marshal(map[string]any{"query": "ЛОКАЛЬНАЯ версия", "from": composeFrom, "to": "скрытая", "folder": "Черновики", "limit": 10})
	if p := runSearch(t, m, string(raw), 1, 1)[0].Draft; p.Body != strings.Repeat("Я", 200) {
		t.Fatal(p)
	}
	runSearch(t, m, `{"query":"старый","limit":10}`, 0, 0)
	runSearch(t, m, `{"folder":"Черновики","limit":10,"to":"КОПИЯ"}`, 2, 2)
	runSearch(t, m, `{"folder":"Черновики","limit":10,"unread":true}`, 0, 0)
	runSearch(t, m, `{"folder":"Черновики","limit":10,"attachments":true}`, 1, 1)
	runSearch(t, m, `{"folder":"Черновики","limit":10,"until":100}`, 0, 0)
	draftSQL(t, db, `UPDATE folders SET selected=0 WHERE remote='Drafts'`)
	if runSearch(t, m, `{"folder":"Черновики","limit":1}`, 1, 1)[0].Draft.Key != d.Key {
		t.Fatal("missing local draft")
	}
}

func TestMailSearchGmailPrefersMatchingInbox(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=10;
		INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES ('label','Входящие','/',1,1,11);
		CREATE INDEX gmail_identity ON messages(thread,stamp,json_extract(content,'$.MessageID'),remote,local_override,sender,subject,seen);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
			(1,'INBOX',10,1,'t',123,'a','one',1,'{"MessageID":"<id>"}'),
			(2,'label',11,2,'t',123,'a','one',0,'{"MessageID":"<id>","Body":"match"}'),
			(3,'label',11,3,'t',124,'a','one',0,'{"MessageID":"<id>"}')`)
	h := runSearch(t, m, `{"limit":10,"query":"one"}`, 2, 2)
	if h[0].Letter.ID != 3 || h[1].Letter.ID != 1 {
		t.Fatal("missing distinct row or wrong Gmail representative")
	}
	if runSearch(t, m, `{"limit":10,"query":"match"}`, 1, 1)[0].Letter.ID != 2 {
		t.Fatal("filtered out matching copy")
	}
}

func TestMailSearchInvalidAndCancelled(t *testing.T) {
	files := t.TempDir()
	for _, bad := range []string{"../" + testProfile, "", testProfile + "/"} {
		_, err := NewMailSearch(files, bad)
		checkError(t, err, "invalid")
	}
	_, err := NewMailSearch(files, testProfile)
	checkError(t, err, "storage")
	if _, err := os.Stat(filepath.Join(files, "accounts")); !os.IsNotExist(err) {
		t.Fatal("created account", err)
	}
	m := account(t, files)
	for _, raw := range []string{"{", "{}", `{"limit":101}`, `{"limit":1,"offset":-1}`, `{"limit":1,"since":1,"until":1}`} {
		_, err := makeSearch(t, m).Run([]byte(raw))
		checkError(t, err, "invalid")
	}
	s := makeSearch(t, m)
	s.Cancel()
	s.Cancel()
	_, err = s.Run([]byte(`{"limit":100}`))
	checkError(t, err, "cancelled")
	_, err = s.Run([]byte(`{"limit":100}`))
	checkError(t, err, "invalid")
}

// A synthetic cache, independent of live accounts or Internet access.
func benchmarkMailCache(b *testing.B) (*Mailbox, *sql.DB) {
	b.Helper()
	files := b.TempDir()
	m, err := OpenAccount(files, testProfile)
	if err != nil {
		b.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(m.root, "mail", testProfile+".sqlite")}
	db, err := sql.Open("sqlite3", u.String()+"?mode=rw")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	_, err = db.Exec(`UPDATE folders SET valid=10;
		WITH RECURSIVE ids(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM ids WHERE n<17000)
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		SELECT n,'INBOX',10,n,'t',n,'sender','Subject '||n,n%2,json_object('Body',?||n) FROM ids`,
		strings.Repeat("Текст письма. ", 75))
	if err != nil {
		b.Fatal(err)
	}
	return m, db
}

func BenchmarkMailSearch(b *testing.B) {
	m, _ := benchmarkMailCache(b)
	files := filepath.Dir(filepath.Dir(m.root))
	for _, tt := range []struct {
		name, query string
		total       int
	}{
		{"phrase", `{"limit":50,"query":"письма. 17000"}`, 1},
		{"unread", `{"limit":50,"unread":true}`, 8500},
	} {
		b.Run(tt.name, func(b *testing.B) {
			for b.Loop() {
				s, err := NewMailSearch(files, testProfile)
				if err != nil {
					b.Fatal(err)
				}
				raw, err := s.Run([]byte(tt.query))
				var page searchPage
				if err != nil || json.Unmarshal(raw, &page) != nil || page.Total != tt.total {
					b.Fatal("wrong page", err, page.Total)
				}
			}
		})
	}
}

func TestMailSearchUsesFolderPageMapping(t *testing.T) {
	m, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=15;
		INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES ('archive','Архив','/',1,1,16);
		INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content,local_override) VALUES
			(1,'INBOX',15,1,'t',1,'a','test',1,'{}','Архив'),
			(2,'INBOX',15,2,'t',2,'b','test',1,'{}','Входящие'),
			(3,'archive',16,3,'t',3,'c','test',1,'{}','Входящие')`)
	for _, folder := range []string{"Входящие", "Архив"} {
		raw, err := m.FolderPage(folder, "test", false, false, 1)
		var list struct {
			Page struct{ Items []searchLetter }
		}
		if err != nil || json.Unmarshal(raw, &list) != nil || len(list.Page.Items) == 0 {
			t.Fatal("folder", folder, err)
		}
		query, _ := json.Marshal(searchRequest{Query: "test", Folder: folder, Limit: 10})
		hits := runSearch(t, m, string(query), len(list.Page.Items), len(list.Page.Items))
		for i, h := range hits {
			if h.Folder != folder || !reflect.DeepEqual(*h.Letter, list.Page.Items[i]) {
				t.Fatal("search does not match FolderPage", h)
			}
		}
	}
}

func TestMailSearchCancelDuringDraftLock(t *testing.T) {
	m, _ := summaryFixture(t)
	s := makeSearch(t, m)
	locks := m.draftLocks()
	locks.files.Lock()
	defer locks.files.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := s.Run([]byte(`{"limit":10}`))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatal("read drafts without snapshot lock", err)
	case <-time.After(50 * time.Millisecond):
		s.Cancel()
	}
	select {
	case err := <-done:
		checkError(t, err, "cancelled")
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation blocked on draft lock")
	}
}
