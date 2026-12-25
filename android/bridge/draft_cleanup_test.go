package bridge

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDraftCleanup(t *testing.T) {
	for _, scenario := range []string{"remove_part", "delete_draft", "shared"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			m := account(t, root)
			data := bytes.Repeat([]byte("abc!"), 1024)
			p := uploadPart(t, m, "local.txt", data)
			save := func() mobileDraft {
				return saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Body: "local", Files: []draftPart{p}})
			}
			remove := func(d mobileDraft) {
				if err := m.DeleteDraft(d.Key, d.Revision); err != nil {
					t.Fatal(err)
				}
			}
			a := save()
			switch scenario {
			case "remove_part":
				a.Files = nil
				a = saveOutgoing(t, m, a)
				if len(openDraftForTest(t, m, a.Key).Files) != 0 {
					t.Fatal("still referenced")
				}
				listDrafts(t, m, "", 1)
			case "delete_draft":
				remove(a)
				listDrafts(t, m, "", 0)
			case "shared":
				b := save()
				remove(a)
				listDrafts(t, m, "", 1)
				if err := m.verifyDraftParts(openDraftForTest(t, m, b.Key).Files); err != nil {
					t.Fatal(err)
				}

				remove(b)
				listDrafts(t, m, "", 0)
			}
			m = account(t, root)
			dir, err := m.partDirectory()
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			got, err := dir.ReadFile(p.Token)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if !os.IsNotExist(err) {
				t.Fatalf("orphan after reopening: %d bytes", len(got))
			}
		})
	}
}

func TestPartProtection(t *testing.T) {
	for _, tc := range []string{"received", "backup", "editor", "imap", "smtp", "corrupt", "queue", "link", "interrupted"} {
		t.Run(tc, func(t *testing.T) {
			m, db := draftFixture(t)
			data := []byte("keep me")
			file := uploadPart(t, m, "sample", data)
			path := filepath.Join(m.root, testProfile, file.Token)
			save := func() mobileDraft {
				return saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Files: []draftPart{file}})
			}
			d := save()
			check := func() {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(b, data) {
					t.Fatalf("part lost %v", err)
				}
			}
			del := func() {
				t.Helper()
				if err := m.DeleteDraft(d.Key, d.Revision); err != nil {
					t.Fatal(err)
				}
			}
			switch tc {
			case "received":
				draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES(-1,'INBOX',1,1,'t',1,'a','s',1,?)`, `{"Files":[{"Key":"`+file.Token+`"}]}`)
				del()
				check()
				return
			case "backup":
				if err := m.archiveDraft(save().Key); err != nil {
					t.Fatal(err)
				}
				del()
				check()
				return
			case "editor":
				second := &Mailbox{root: m.root}
				lease := second.BeginDraftEdit()
				del()
				check()
				lease.Close()
				lease.Close()
			case "imap":
				m.startParts(false)
				del()
				check()
				m.endParts(false)
			case "smtp":
				m.draftLocks().operation.RLock()
				d.Files = nil
				saveOutgoing(t, m, d)
				check()
				m.draftLocks().operation.RUnlock()
				m.cleanParts()
			case "queue":
				draftSQL(t, db, `CREATE TABLE sent_queue(seq INTEGER PRIMARY KEY,stage INTEGER);INSERT INTO sent_queue VALUES(1,0)`)
				d.Files = nil
				saveOutgoing(t, m, d)
				check()
				draftSQL(t, db, "DELETE FROM sent_queue")
				m.cleanParts()
			case "corrupt":
				bad, _ := m.draftPathForKey(newDraftKey())
				if err := os.WriteFile(bad, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
				d.Files = nil
				saveOutgoing(t, m, d)
				check()
				if err := os.Remove(bad); err != nil {
					t.Fatal(err)
				}
				m.cleanParts()
			case "link":
				if err := os.Link(path, path+".other"); err != nil {
					t.Fatal(err)
				}
				del()
				check()
				if err := os.Remove(path + ".other"); err != nil {
					t.Fatal(err)
				}
				m.cleanParts()
			case "interrupted":
				l := m.draftLocks()
				l.parts.collecting.Lock()
				del()
				check()
				l.parts.collecting.Unlock()
				draftsByRoot.Delete(m.root)
				account(t, filepath.Dir(filepath.Dir(m.root)))
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("did not reclaim after %s: %v", tc, err)
			}
		})
	}
}

func TestDraftAbandonedImport(t *testing.T) {
	m, _ := draftFixture(t)
	lease := m.BeginDraftEdit()
	file := uploadPart(t, m, "new", []byte("unfinished"))
	path := filepath.Join(m.root, testProfile, file.Token)
	m.cleanParts()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unsaved import retained %v", err)
	}
}

func TestCleanupAfterServerRetirement(t *testing.T) {
	m, db := draftFixture(t)
	file := uploadPart(t, m, "example", []byte("same bytes on server"))
	d := saveOutgoing(t, m, mobileDraft{Key: newDraftKey(), From: composeFrom, Files: []draftPart{file}})
	draftSQL(t, db, `INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content) VALUES
 (10,'INBOX',1,7,'t',1,'a','s',1,'{"Files":null,"NeedsDownload":true}'),
 (11,'Drafts',71,7,'t',1,'a','s',1,?)`, `{"Files":[{"Key":"`+file.Token+`"}]}`)
	draftSQL(t, db, `INSERT INTO draft_links(key,remote,valid,uid,digest) VALUES(?,'Drafts',71,7,?)`, d.Key, d.Revision)
	d.Files = nil
	saveOutgoing(t, m, d)
	if err := m.verifyDraftParts([]draftPart{file}); err != nil {
		t.Fatal("removed before retirement")
	}
	if err := m.queueLinkedParts(); err != nil {
		t.Fatal(err)
	}
	draftSQL(t, db, "DELETE FROM messages WHERE id=11")
	m.cleanParts()
	if _, err := os.Stat(filepath.Join(m.root, testProfile, file.Token)); !os.IsNotExist(err) {
		t.Fatal("copy left after retirement")
	}
}
