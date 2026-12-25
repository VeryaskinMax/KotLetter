package mailcore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

const draftUser = "me@example.test"

var draftBox = folder{"Drafts", "Черновики", "/", true, true}

type draftServer struct {
	*fixture
	writes, removes           int
	lost, reject, blockRemove bool
}

func (c *draftServer) draftInventory(box string) (uint32, map[uint32]bool, error) {
	ids := map[uint32]bool{}
	for uid := range c.boxes[box].data {
		ids[uid] = true
	}
	return c.boxes[box].valid, ids, nil
}
func (c *draftServer) appendDraft(box string, valid uint32, wire []byte) (uint32, error) {
	c.writes++
	if c.reject {
		return 0, appendRefused
	}
	uid := uint32(100 + c.writes)
	c.boxes[box].data[uid] = string(wire)
	if c.lost {
		return 0, io.ErrUnexpectedEOF
	}
	return uid, nil
}
func (c *draftServer) recoverDraft(_ *store, box string, valid uint32, mid string) (uint32, error) {
	for uid, wire := range c.boxes[box].data {
		if strings.Contains(wire, mid) {
			return uid, nil
		}
	}
	return 0, nil
}
func (c *draftServer) removeDraft(box string, valid, uid uint32) error {
	if c.blockRemove {
		return io.ErrUnexpectedEOF
	}
	if c.boxes[box].valid != valid || c.boxes[box].data[uid] == "" {
		return errors.New("wrong draft UID")
	}
	delete(c.boxes[box].data, uid)
	c.removes++
	return nil
}
func draftSetup(t *testing.T) (request, *store, *draftServer) {
	r, s, f := setup(t)
	f.boxes["Drafts"] = &sampleBox{777, map[uint32]string{}}
	list, _ := f.folders()
	if e := s.updateCatalog(list, true, true); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(s.draftDir, 0700); e != nil {
		t.Fatal(e)
	}
	r.Folder = "Черновики"
	return r, s, &draftServer{fixture: f}
}
func saveFixtureDraft(t *testing.T, s *store, key string, d draft) {
	t.Helper()
	b, e := json.Marshal(d)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(s.draftFile(key), b, 0600); e != nil {
		t.Fatal(e)
	}
}
func (c *draftServer) run(s *store) error { return s.syncDrafts(draftUser, []folder{draftBox}, c) }
func TestDraftInterruptedRevisions(t *testing.T) {
	r, s, c := draftSetup(t)
	d := draft{From: draftUser, Body: "incomplete"}
	saveFixtureDraft(t, s, "local", d)
	if _, _, e := outgoing(d); e == nil {
		t.Fatal("incomplete SMTP accepted")
	}
	c.lost = true
	if e := c.run(s); !errors.Is(e, io.ErrUnexpectedEOF) {
		t.Fatal(e)
	}
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	c.lost = false
	for i := 0; i < 3; i++ {
		if e = c.run(s); e != nil {
			t.Fatal(e)
		}
	}
	if c.writes != 1 || count(t, s, "SELECT count(*) FROM draft_links WHERE uid=101 AND pending_mid=''") != 1 {
		t.Fatal("replayed APPEND after restart")
	}
	d.Body = "changed"
	saveFixtureDraft(t, s, "local", d)
	c.blockRemove = true
	if e = c.run(s); e == nil || len(c.boxes["Drafts"].data) != 2 {
		t.Fatal("old version not protected")
	}
	c.boxes["Drafts"].data[102] = raw(102) // provider rewrote Message-ID after APPENDUID
	c.blockRemove = false
	if e = c.run(s); e != nil {
		t.Fatal(e)
	}
	if c.writes != 2 || c.removes != 1 || c.boxes["Drafts"].data[102] == "" {
		t.Fatal("replacement repeated")
	}
	c.boxes["Drafts"].valid++
	d.Body = "changed again"
	saveFixtureDraft(t, s, "local", d)
	if e = c.run(s); e != draftChanged || c.writes != 2 || c.removes != 1 {
		t.Fatal("mailbox identity ignored", e)
	}
}
func TestDraftNoBlindRetryOrCrossProfile(t *testing.T) {
	_, s, c := draftSetup(t)
	saveFixtureDraft(t, s, "campaign", draft{From: draftUser, Mailing: &mailingOptions{Title: "local"}})
	saveFixtureDraft(t, s, "foreign", draft{From: "other@example.test"})
	if e := c.run(s); e != nil || c.writes != 0 {
		t.Fatal("wrong owner or mailing uploaded", e)
	}
	saveFixtureDraft(t, s, "test", draft{From: draftUser, Subject: "draft"})
	c.reject = true
	if e := c.run(s); e != appendRefused {
		t.Fatal(e)
	}
	c.lost = true
	c.reject = false
	if e := c.run(s); e == nil {
		t.Fatal("no interruption")
	}
	delete(c.boxes["Drafts"].data, 102)
	if e := c.run(s); e != draftUncertain || c.writes != 2 {
		t.Fatal("uncertain APPEND repeated", e)
	}
}
func TestDraftRoundTripAndMergedPages(t *testing.T) {
	r, s, c := draftSetup(t)
	p := filepath.Join(t.TempDir(), "file.txt")
	if e := os.WriteFile(p, []byte("checked"), 0600); e != nil {
		t.Fatal(e)
	}
	d := draft{From: draftUser, To: "to@example.test", CC: "copy@example.test", Paths: []string{p}, Subject: "same", Body: "editable", HTML: "<b>editable</b><img src=\"data:image/png;base64,cGl4ZWw=\">"}
	saveFixtureDraft(t, s, "one", d)
	if e := c.run(s); e != nil {
		t.Fatal(e)
	}
	// An independent draft with identical content must stay visible.
	wire, _, e := buildMessage(d, func(p string) (io.ReadCloser, error) { return os.Open(p) }, "<independent@example.test>")
	if e != nil {
		t.Fatal(e)
	}
	c.boxes["Drafts"].data[35] = string(wire)
	syncOK(t, r, s, c.fixture)
	counts, e := s.folderCounts()
	if e != nil || counts["drafts"] != 1 {
		t.Fatal(counts, e)
	}
	r.DraftTimes = []int64{9999999999, 1}
	r.Size = 1
	r.Group = true
	for _, page := range []int{1, 3, 2} {
		r.Page = page
		v, e := s.page(r)
		if e != nil {
			t.Fatal(e)
		}
		result := v.(map[string]any)
		rows := result["items"].([]letter)
		if result["total"] != 1 || result["localCount"].(int)+len(rows) != 1 || (len(rows) > 0) != (page == 2) {
			t.Fatal(page, result)
		}
		if page != 2 {
			continue
		}
		m, e := s.editDraft(rows[0].ID)
		if e != nil || len(m.Files) != 1 || m.Files[0].Name != "file.txt" || !strings.Contains(m.HTML, "data:image/png;base64,cGl4ZWw=") || !strings.Contains(m.CC, d.CC) || !strings.Contains(m.To, d.To) {
			t.Fatalf("recipient or attachment not restored, error %v", e)
		}
		key := fmt.Sprintf("server-%d", rows[0].ID)
		saveFixtureDraft(t, s, key, d)
		if e = c.run(s); e != nil {
			t.Fatal(e)
		}
		if c.writes != 2 || c.removes != 1 || c.boxes["Drafts"].data[35] != "" || len(c.boxes["Drafts"].data) != 2 {
			t.Fatal("server edit duplicated draft")
		}
		if e = s.retireDrafts([]string{key}); e != nil {
			t.Fatal(e)
		}
		if e = os.Remove(s.draftFile(key)); e != nil {
			t.Fatal(e)
		}
		if e = c.run(s); e != nil || c.removes != 2 || c.boxes["Drafts"].data[101] == "" {
			t.Fatal("wrong draft retired", e)
		}
		break
	}
}
func TestDraftSendRetiresOnlyOnSuccess(t *testing.T) {
	r, s, c := draftSetup(t)
	c.boxes["Drafts"].data[18] = raw(18)
	syncOK(t, r, s, c.fixture)
	var id int64
	if e := s.QueryRow("SELECT id FROM messages WHERE remote='Drafts'").Scan(&id); e != nil {
		t.Fatal(e)
	}
	r.DraftKey = fmt.Sprintf("server-%d", id)
	if _, e := s.Exec("CREATE TABLE IF NOT EXISTS sent_queue(seq INTEGER PRIMARY KEY AUTOINCREMENT,mid TEXT UNIQUE NOT NULL,wire BLOB NOT NULL,stage INTEGER NOT NULL DEFAULT 0)"); e != nil {
		t.Fatal(e)
	}
	for _, ok := range []bool{false, true} {
		mid := "<smtp@test>"
		seq, e := s.reserveSubmission(r, mid, []byte(raw(19)))
		if e != nil {
			t.Fatal(e)
		}
		if e = c.run(s); e != nil || c.removes != 0 {
			t.Fatal("uncertain submission cleared draft", e)
		}
		if ok {
			e = s.recordSent(seq, letter{MessageID: mid, Subject: "sent", Seen: true})
		} else {
			e = s.rejectSubmission(seq, mid, "refused")
		}
		if e != nil {
			t.Fatal(e)
		}
		if e = c.run(s); e != nil || (c.removes == 1) != ok {
			t.Fatal("wrong SMTP transition", e)
		}
	}
}
func TestDraftAppendUIDWire(t *testing.T) {
	local, server := net.Pipe()
	defer local.Close()
	defer server.Close()
	local.SetDeadline(time.Now().Add(4 * time.Second))
	const wire = "body"
	done := make(chan error, 1)
	go func() {
		fmt.Fprint(server, "* PREAUTH [CAPABILITY IMAP4rev1 UIDPLUS] fixture\r\n")
		input := bufio.NewReader(server)
		line, e := input.ReadString('\n')
		if e != nil || !strings.Contains(line, " APPEND ") || !strings.Contains(line, "\\Draft") || !strings.Contains(line, "\\Seen") {
			done <- fmt.Errorf("APPEND: %q, %v", line, e)
			return
		}
		fmt.Fprint(server, "+ continue\r\n")
		payload, e := input.ReadString('\n')
		if payload != wire+"\r\n" || e != nil {
			done <- fmt.Errorf("literal %q: %v", payload, e)
			return
		}
		_, e = fmt.Fprintf(server, "%s OK [APPENDUID 777 5] saved\r\n", strings.Fields(line)[0])
		done <- e
	}()
	cl, e := client.New(local)
	if e != nil {
		t.Fatal(e)
	}
	uid, e := (&mailbox{Client: cl}).appendDraft("Drafts", 777, []byte(wire))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if uid != 5 || e != nil {
		t.Fatal(uid, e)
	}
}

func TestDraftExternalEditAndConcurrentAutosave(t *testing.T) {
	_, s, c := draftSetup(t)
	d := draft{From: draftUser, Body: "pristine"}
	saveFixtureDraft(t, s, "saved", d)
	if e := c.run(s); e != nil {
		t.Fatal(e)
	}
	delete(c.boxes["Drafts"].data, 101)
	c.boxes["Drafts"].data[102] = raw(102)
	snap := snapshot{valid: 777, next: 103, ids: []uint32{102}}
	if e := s.reconcileDraftSnapshot(draftBox, snap, "saved"); e != draftChanged {
		t.Fatal("overrode open editor", e)
	}
	saveFixtureDraft(t, s, "saved", draft{From: draftUser, Body: "newer"})
	if e := s.reconcileDraftSnapshot(draftBox, snap, ""); e != draftChanged {
		t.Fatal("discarded edits", e)
	}
	if body, _, err := s.diskDraft("saved"); err != nil || body.Body != "newer" {
		t.Fatal("lost edit", err)
	}
	saveFixtureDraft(t, s, "saved", d)
	if e := s.reconcileDraftSnapshot(draftBox, snap, ""); e != nil {
		t.Fatal(e)
	}
	files, e := filepath.Glob(filepath.Join(s.draftDir, "draft-backups", "*.json"))
	if e != nil || len(files) != 1 {
		t.Fatal("backup missing", e)
	}
	if e = c.run(s); e != nil || c.writes != 1 || c.removes != 0 {
		t.Fatal("stale draft resurrected", e)
	}
}

func TestDraftFullSyncAndSelection(t *testing.T) {
	r, s, c := draftSetup(t)
	r.DraftOwner = draftUser
	saveFixtureDraft(t, s, "old", draft{From: draftUser, Subject: "local"})
	saveFixtureDraft(t, s, "campaign", draft{From: draftUser, Mailing: &mailingOptions{Title: "campaign"}})
	c.boxes["Drafts"].data[5] = raw(5)
	r.InboxOnly = true
	if e := s.synchronize(r, c, func(progress) {}); e != nil || c.writes != 0 {
		t.Fatal("IDLE must not upload drafts", e)
	}
	r.InboxOnly = false
	for i := 0; i < 3; i++ {
		var last progress
		if e := s.synchronize(r, c, func(p progress) { last = p }); e != nil || last.DraftIssue != "" {
			t.Fatal(e, last.DraftIssue)
		}
		if c.writes != 1 || count(t, s, "SELECT count(*) FROM messages WHERE remote='Drafts'") != 2 {
			t.Fatal("unexpected copies", c.writes)
		}
		r.Action = "folderIDs"
		ids, e := run(r, func(progress) {})
		if e != nil || len(ids.([]int64)) != 1 {
			t.Fatal("mirrored draft available for selection twice", e, ids)
		}
	}
}
func TestDraftOnlyMappedFolder(t *testing.T) {
	_, s, c := draftSetup(t)
	saveFixtureDraft(t, s, "test", draft{From: draftUser, Subject: "ordinary"})
	for _, f := range []folder{{"INBOX", systemFolders[2], "/", true, true}, {"Drafts", systemFolders[2], "/", true, false}, {"Drafts", systemFolders[2], "/", false, true}} {
		if e := s.syncDrafts(draftUser, []folder{f}, c); e != nil || c.writes != 0 {
			t.Fatal("uploaded to invalid mapping", e)
		}
	}
	if e := s.syncDrafts(draftUser, []folder{draftBox, {"Other", systemFolders[2], "/", true, true}}, c); e != draftMapping || c.writes != 0 {
		t.Fatal("ambiguous draft mailbox", e)
	}
}
func TestDraftOnlyExpungeOriginalUID(t *testing.T) {
	local, server := net.Pipe()
	defer local.Close()
	defer server.Close()
	local.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		fmt.Fprint(server, "* PREAUTH [CAPABILITY IMAP4rev1 UIDPLUS] fixture\r\n")
		input := bufio.NewReader(server)
		for _, cmd := range []string{"SELECT", "UID STORE 47 +FLAGS.SILENT (\\Deleted)", "UID EXPUNGE 47"} {
			line, err := input.ReadString('\n')
			tag, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
			if err != nil || (cmd == "SELECT" && !strings.HasPrefix(rest, "SELECT ")) || (cmd != "SELECT" && rest != cmd) {
				done <- fmt.Errorf("expected %q got %q: %v", cmd, rest, err)
				return
			}
			if cmd == "SELECT" {
				fmt.Fprint(server, "* 2 EXISTS\r\n* OK [UIDVALIDITY 777] valid\r\n")
			}
			fmt.Fprintf(server, "%s OK done\r\n", tag)
		}
		done <- nil
	}()
	cl, e := client.New(local)
	if e != nil {
		t.Fatal(e)
	}
	e = (&mailbox{Client: cl}).removeDraft("Drafts", 777, 47)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if e != nil {
		t.Fatal(e)
	}
}

// IMAP may have scanned the directory before the composer submitted this
// message. The first APPEND has no draft_links row for recordSent to retire.
func TestDraftUploadOvertakenBySend(t *testing.T) {
	for _, state := range []string{"in flight", "accepted", "refused"} {
		t.Run(state, func(t *testing.T) {
			r, worker, server := draftSetup(t)
			unlock, err := lock(r)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			editor, err := openStore(r)
			if err != nil {
				t.Fatal(err)
			}
			defer editor.Close()
			r.DraftKey = "parallel"
			r.Draft = draft{From: draftUser, To: "reader@example.test", Subject: "Parallel", Body: "test"}
			saveFixtureDraft(t, worker, r.DraftKey, r.Draft)
			body, hash, err := worker.diskDraft(r.DraftKey)
			if err != nil {
				t.Fatal(err)
			}
			valid, ids, err := server.draftInventory(draftBox.Remote)
			if err != nil {
				t.Fatal(err)
			}
			stale := draftLink{key: r.DraftKey, box: draftBox.Remote, valid: valid}
			upload := func() {
				if err := worker.syncOneDraft(server, stale, body, hash, ids); err != nil {
					t.Fatal(err)
				}
			}
			refused := errors.New("refused by test SMTP")
			calls := 0
			err = editor.send(r, func(request, []byte, []string) error {
				calls++
				if state == "in flight" {
					upload()
				}
				if state == "refused" {
					return refused
				}
				return nil
			})
			if calls != 1 || (state == "refused" && err != refused) || (state != "refused" && err != nil) {
				t.Fatal("SMTP result", calls, err)
			}
			if state != "in flight" {
				upload()
			}
			want := 0
			if state == "refused" {
				want = 1
			}
			if server.writes != want {
				t.Fatalf("got %d draft APPENDs, expected %d", server.writes, want)
			}
		})
	}
}

// The opposite interleaving: APPEND has already reserved the link, but SMTP
// completes before IMAP returns APPENDUID. Confirmation must preserve retire.
func TestDraftAcceptedDuringAppend(t *testing.T) {
	r, worker, server := draftSetup(t)
	unlock, err := lock(r)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	editor, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer editor.Close()
	r.DraftKey = "parallel"
	r.Draft = draft{From: draftUser, To: "reader@example.test", Subject: "Parallel", Body: "test"}
	saveFixtureDraft(t, worker, r.DraftKey, r.Draft)
	server.boxes[draftBox.Remote].data[17] = raw(17)
	_, hash, err := worker.diskDraft(r.DraftKey)
	if err != nil {
		t.Fatal(err)
	}
	valid, ids, err := server.draftInventory(draftBox.Remote)
	if err != nil {
		t.Fatal(err)
	}
	d := draftLink{key: r.DraftKey, box: draftBox.Remote, valid: valid, mid: "<draft@example.test>", next: hash}
	if ok, err := worker.reserveDraftUpload(d, d.mid, hash); err != nil || !ok {
		t.Fatal("APPEND not reserved", err)
	}
	uid, err := server.appendDraft(d.box, valid, []byte(raw(18)))
	if err != nil {
		t.Fatal(err)
	}
	if err := editor.send(r, func(request, []byte, []string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(worker.draftFile(d.key)); err != nil {
		t.Fatal(err)
	}
	if err := worker.confirmDraft(server, &d, uid, ids); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := server.run(worker); err != nil {
			t.Fatal(err)
		}
	}
	if server.writes != 1 || server.removes != 1 || len(server.boxes[d.box].data) != 1 || server.boxes[d.box].data[17] == "" {
		t.Fatal("wrong draft retired or duplicate APPEND")
	}
}
