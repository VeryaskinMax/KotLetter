package bridge

import (
	"encoding/json"
	"reflect"
	"testing"
)

func checkContacts(t *testing.T, d *RecipientDirectory, query, ignore string, expected ...string) {
	t.Helper()
	raw, err := d.Matches(query, []byte(ignore))
	var entries []contact
	if err != nil || json.Unmarshal(raw, &entries) != nil || entries == nil {
		t.Fatalf("bad result: %v %s", err, raw)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Address)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("%q: got %s, wanted %v", query, raw, expected)
	}
}

func TestRecipientDirectoryScope(t *testing.T) {
	box, db := summaryFixture(t)
	draftSQL(t, db, `UPDATE folders SET valid=1;
        INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
        ('Sent','Отправленные','/',1,1,1),('Drafts','Черновики','/',1,1,1),
        ('Trash','Корзина','/',1,1,1),('Junk','Спам','/',1,1,1);
        INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
        (-1,'INBOX',1,1,'a',100,'Анна an@example.test','s',0,'{"To":"other@example.test","CC":"stranger@example.test"}'),
        (-2,'INBOX',1,2,'b',5,'Old AN@example.test','s',1,'{}'),
        (-3,'Sent',1,1,'c',7,'Myself me@example.test','s',1,'{"To":"Bob <bob@example.test>","CC":"an@example.test, alice@example.test, me@example.test"}'),
        (-4,'INBOX',1,3,'d',4,'Self ME@example.test','s',1,'{"To":"bob@example.test"}'),
        (-5,'Junk',1,1,'e',999,'Spam spam@example.test','s',0,'{}'),
        (-6,'Trash',1,1,'f',999,'Trash trash@example.test','s',0,'{}'),
        (-7,'Drafts',1,1,'g',999,'Draft draft@example.test','s',0,'{}'),
        (-8,'INBOX',1,4,'h',999,'Bogus bad@local','s',0,'{}')`)
	d, err := box.NewRecipientDirectory(composeFrom)
	if err != nil {
		t.Fatal(err)
	}
	checkContacts(t, d, "@", "[]", "bob@example.test", "an@example.test", "alice@example.test")
	checkContacts(t, d, " АННА ", "[]")
	checkContacts(t, d, "  A ", "[]", "an@example.test", "alice@example.test", "bob@example.test")
	checkContacts(t, d, "EXAMPLE.TEST", `["AN@example.test","Bob@example.test"]`, "alice@example.test")
	if raw, err := d.Matches("AN@", []byte("[]")); err != nil || string(raw) != `[{"name":"Анна","address":"an@example.test"}]` {
		t.Fatalf("name from recent mail: %s, %v", raw, err)
	}
	other, err := account(t, t.TempDir()).NewRecipientDirectory(composeFrom)
	if err != nil {
		t.Fatal(err)
	}
	checkContacts(t, other, "@", "[]")
	_, err = box.NewRecipientDirectory("bad\n@example.test")
	checkError(t, err, "invalid")
	_, err = d.Matches("@", []byte("{}"))
	checkError(t, err, "invalid")
}

func TestRecipientDirectoryLimitAndPriority(t *testing.T) {
	d := &RecipientDirectory{}
	for _, address := range []string{"x@max.test", "y@max.test", "z@max.test", "q@max.test", "r@max.test", "s@max.test", "max2@example.test", "max@example.test", "max@x.test"} {
		d.entries = append(d.entries, contact{Address: address, key: address})
	}
	checkContacts(t, d, "  ", "[]")
	checkContacts(t, d, "max", "[]", "max2@example.test", "max@example.test", "max@x.test", "x@max.test", "y@max.test")
	checkContacts(t, d, "max@example.test", "[]", "max@example.test")
	checkContacts(t, d, "@max", `["x@max.test"]`, "y@max.test", "z@max.test", "q@max.test", "r@max.test", "s@max.test")
}

func TestRecipientDirectoryExactBeforePrefix(t *testing.T) {
	d := &RecipientDirectory{}
	for _, address := range []string{"imax@example.test", "max@example.test.org", "max@example.test"} {
		d.entries = append(d.entries, contact{Address: address, key: address})
	}
	checkContacts(t, d, "MAX@EXAMPLE.TEST", "[]", "max@example.test", "max@example.test.org", "imax@example.test")
}

func TestRecipientDirectoryHeaderControls(t *testing.T) {
	box, db := summaryFixture(t)
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
		VALUES(-1,'INBOX',1,1,'t',100,?,'s',0,'{}'),(-2,'INBOX',1,2,'t',90,?,'s',0,'{}')`,
		"User\u202e\t user@example.test", "Other fake\u202e@example.test")
	d, err := box.NewRecipientDirectory(composeFrom)
	if err != nil {
		t.Fatal(err)
	}
	checkContacts(t, d, "@", "[]", "user@example.test")
	if raw, err := d.Matches("user", []byte("[]")); err != nil || string(raw) != `[{"name":"User","address":"user@example.test"}]` {
		t.Fatalf("hidden direction override in display name: %s, %v", raw, err)
	}
}
