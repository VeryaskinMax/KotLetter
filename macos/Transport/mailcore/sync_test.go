package mailcore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type sampleBox struct {
	valid uint32
	data  map[uint32]string
}
type fixture struct {
	boxes         map[string]*sampleBox
	selected      string
	fetches       []string
	fail          uint32
	moveReplyLost bool
	flagged       map[string]map[uint32]bool
}

func raw(id int) string {
	return fmt.Sprintf("From: Sender <sender@example.test>\r\nTo: me@example.test\r\nSubject: Same subject\r\nMessage-ID: <%d@test>\r\n\r\nBody %d", id, id)
}
func newFixture() *fixture {
	return &fixture{boxes: map[string]*sampleBox{"INBOX": {1, map[uint32]string{1: raw(1), 2: raw(2), 3: raw(3), 4: raw(4), 5: raw(5)}}, "Filed": {2, map[uint32]string{1: raw(7)}}, "Junk": {3, map[uint32]string{}}}}
}
func (f *fixture) folders() ([]folder, error) {
	var list []folder
	for k := range f.boxes {
		list = append(list, folder{k, suggest(k, "/", nil), "/", true, true})
	}
	return list, nil
}
func (f *fixture) messageCount(name string) (int, error) { return len(f.boxes[name].data), nil }
func (f *fixture) snapshot(k string) (snapshot, error) {
	b := f.boxes[k]
	f.selected = k
	s := snapshot{flagged: f.flagged[k], valid: b.valid, next: 1, unread: map[uint32]bool{}}
	for id := range b.data {
		s.ids = append(s.ids, id)
		s.next = max(s.next, id+1)
		s.unread[id] = true
	}
	return s, nil
}
func (f *fixture) dates(ids []uint32) (map[uint32]int64, error) {
	dates := map[uint32]int64{}
	for _, id := range ids {
		dates[id] = int64(id)
	}
	return dates, nil
}

func (f *fixture) fetch(id uint32) (io.Reader, int64, error) {
	if f.fail == id {
		return nil, 0, errors.New("offline")
	}
	f.fetches = append(f.fetches, fmt.Sprintf("%s:%d", f.selected, id))
	v, ok := f.boxes[f.selected].data[id]
	if !ok {
		return nil, 0, nil
	}
	return strings.NewReader(v), int64(id), nil
}
func (f *fixture) markImportant(name string, valid uint32, ids []uint32, marked bool) error {
	if f.boxes[name].valid != valid {
		return errors.New("stale mailbox")
	}
	if f.flagged == nil {
		f.flagged = map[string]map[uint32]bool{}
	}
	if f.flagged[name] == nil {
		f.flagged[name] = map[uint32]bool{}
	}
	for _, uid := range ids {
		f.flagged[name][uid] = marked
	}
	return nil
}
func (f *fixture) markSeen(_ string, _ uint32, _ []uint32, _ bool) error { return nil }
func (f *fixture) move(src string, v, id uint32, dest string) error {
	b := f.boxes[src]
	if b.valid != v {
		return errors.New("stale uid")
	}
	if text, ok := b.data[id]; ok {
		var last uint32
		for n := range f.boxes[dest].data {
			last = max(n, last)
		}
		f.boxes[dest].data[last+1] = text
		delete(b.data, id)
	}
	if f.moveReplyLost {
		f.moveReplyLost = false
		return errors.New("connection lost after move")
	}
	return nil
}
func setup(t *testing.T) (request, *store, *fixture) {
	t.Helper()
	r := request{Root: t.TempDir(), Attachments: t.TempDir(), Profile: "account", Size: 2, Folder: "Входящие", Page: 1}
	r.AttachmentRoot = testIdentity(t, r.Attachments)
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	c := newFixture()
	list, _ := c.folders()
	if e = s.updateCatalog(list, true, true); e != nil {
		t.Fatal(e)
	}
	return r, s, c
}
func syncOK(t *testing.T, r request, s *store, c *fixture) {
	t.Helper()
	if err := s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
}
func count(t *testing.T, s *store, query string, args ...any) int {
	t.Helper()
	var n int
	if e := s.QueryRow(query, args...).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}
func TestMappingAndContainers(t *testing.T) {
	for _, tc := range []struct{ name, delim, attr, want string }{{"inbox", "/", "", "Входящие"}, {"[Gmail]/Нежелательные", "/", "\\Junk", "Спам"}, {"Projects.Team", ".", "", "Projects/Team"}, {"INBOX.Work", ".", "", "Входящие/Work"}, {"Outgoing", "/", "\\Sent", "Отправленные"}} {
		if got := suggest(tc.name, tc.delim, []string{tc.attr}); got != tc.want {
			t.Fatal(tc.name, got)
		}
	}
	_, s, c := setup(t)
	list, _ := c.folders()
	list = append(list, folder{"Root", "Root", ".", false, true})
	list[0].Local = "Назначение"
	if e := s.catalog(list, true); e != nil {
		t.Fatal(e)
	}
	if count(t, s, "SELECT selected FROM folders WHERE remote='Root'") != 0 {
		t.Fatal("container selected")
	}
	if count(t, s, "SELECT count(*) FROM folders WHERE local='Назначение'") != 1 {
		t.Fatal("mapping lost")
	}
}
func TestFetchHistoryOnPageDemand(t *testing.T) {
	r, s, c := setup(t)
	if _, err := s.Exec("DELETE FROM initial_import"); err != nil {
		t.Fatal(err)
	}
	check := func(want []string) {
		t.Helper()
		c.fetches = nil
		if err := s.synchronize(r, c, func(progress) {}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(c.fetches, want) {
			t.Fatalf("FETCH %v, want %v", c.fetches, want)
		}
	}
	check([]string{"INBOX:5", "INBOX:4"})
	check(nil)
	c.boxes["INBOX"].data[6] = raw(6)
	check([]string{"INBOX:6"})
	r.Page = 2
	check([]string{"INBOX:3"})
	r.Page = 3
	check([]string{"INBOX:2", "INBOX:1"})
	r.Folder = "Filed"
	r.Page = 1
	check([]string{"Filed:1"})
}

func TestSharedLocalFolderPageBudget(t *testing.T) {
	r, s, c := setup(t)
	_, err := s.Exec("UPDATE folders SET local=? WHERE remote='Filed'", r.Folder)
	if err != nil {
		t.Fatal(err)
	}
	c.boxes["Filed"].data[8] = raw(8)
	c.boxes["Filed"].data[3] = raw(9)
	if _, err = s.Exec("DELETE FROM initial_import"); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, c)
	if !reflect.DeepEqual(c.fetches, []string{"INBOX:5", "Filed:8"}) {
		t.Fatal(c.fetches)
	}
}
func TestNewProfileImportsAllThenRefreshesByPage(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	if !reflect.DeepEqual(c.fetches, []string{"INBOX:5", "INBOX:4", "INBOX:3", "INBOX:2", "INBOX:1", "Filed:1"}) ||
		count(t, s, "SELECT count(*) FROM initial_import") != 0 {
		t.Fatalf("first import: %v", c.fetches)
	}
	s.Close()
	restarted, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	for uid := 6; uid <= 10; uid++ {
		c.boxes["INBOX"].data[uint32(uid)] = raw(uid)
	}
	c.fetches = nil
	syncOK(t, r, restarted, c)
	if !reflect.DeepEqual(c.fetches, []string{"INBOX:10", "INBOX:9"}) {
		t.Fatal("ordinary start:", c.fetches)
	}
	r.Page = 2
	c.fetches = nil
	syncOK(t, r, restarted, c)
	if !reflect.DeepEqual(c.fetches, []string{"INBOX:8", "INBOX:7"}) {
		t.Fatal("next page:", c.fetches)
	}
}

func TestResumeAfterInterruptionAndRestart(t *testing.T) {
	r, s, c := setup(t)
	r.Page = 2
	c.fail = 3
	if s.synchronize(r, c, func(progress) {}) == nil {
		t.Fatal("missing failure")
	}
	if count(t, s, "SELECT COUNT(*) FROM messages") != 2 {
		t.Fatal("partial page lost")
	}
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r.Action = "folderState"
	checkImport := func(want bool) {
		t.Helper()
		result, err := run(r, func(progress) {})
		if err != nil || result.(map[string]any)["importing"] != want {
			t.Fatalf("expected initial import=%v after restart, got %v, %v", want, result, err)
		}
	}
	checkImport(true)
	c.fail = 0
	syncOK(t, r, s, c)
	checkImport(false)
	syncOK(t, r, s, c)
	if len(c.fetches) != 6 || count(t, s, "SELECT COUNT(*) FROM messages") != 6 {
		t.Fatal("duplicate or gap", c.fetches)
	}
}
func TestUIDValidityAndExternalMoves(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	c.boxes["INBOX"] = &sampleBox{8, map[uint32]string{1: raw(100)}}
	syncOK(t, r, s, c)
	if count(t, s, "SELECT COUNT(*) FROM messages WHERE remote='INBOX' AND valid=8 AND uid=1") != 1 || count(t, s, "SELECT COUNT(*) FROM messages WHERE valid=1") != 0 {
		t.Fatal("stale UID")
	}
	c.move("INBOX", 8, 1, "Filed")
	r.Folder = "Filed"
	syncOK(t, r, s, c)
	if count(t, s, "SELECT COUNT(*) FROM messages WHERE remote='Filed'") != 2 || count(t, s, "SELECT COUNT(*) FROM messages WHERE remote='INBOX'") != 0 {
		t.Fatal("external move")
	}
}
func TestRulesOrderSpamAndConfirmedHistory(t *testing.T) {
	r, s, c := setup(t)
	r.Rules = []rule{{"off", "subject", "contains", "same", "Other", false}, {"first", "domain", "equals", "@EXAMPLE.TEST", "Filed", true}, {"second", "subject", "contains", "same", "Other", true}}
	syncOK(t, r, s, c)
	if len(c.boxes["INBOX"].data) != 5 {
		t.Fatal("history routed before confirmation")
	}
	c.boxes["INBOX"].data[6] = raw(6)
	syncOK(t, r, s, c)
	if len(c.boxes["Filed"].data) != 2 {
		t.Fatal("wrong rule")
	}
	r.Blocked = []string{"SENDER@example.test"}
	c.boxes["INBOX"].data[7] = raw(8)
	syncOK(t, r, s, c)
	if len(c.boxes["Junk"].data) != 1 {
		t.Fatal("spam precedence")
	}
	if e := s.applyRules(r); e != nil {
		t.Fatal(e)
	}
	syncOK(t, r, s, c)
	if len(c.boxes["INBOX"].data) != 0 || len(c.boxes["Junk"].data) != 8 {
		t.Fatal("history not applied")
	}
}
func TestApplyMoveRulesOnlyConfirmedSendersAndDestination(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["INBOX"].data[2] = strings.Replace(raw(2), "sender@", "other@", 1)
	c.boxes["INBOX"].data[3] = strings.Replace(raw(3), "Same subject", "Keep here", 1)
	c.boxes["INBOX"].data[4] = strings.Replace(raw(4), "sender@", "SENDER@", 1)
	c.boxes["Archive"] = &sampleBox{4, map[uint32]string{1: raw(8)}}
	c.boxes["Sent"] = &sampleBox{5, map[uint32]string{1: raw(9)}}
	c.boxes["Drafts"] = &sampleBox{6, map[uint32]string{1: raw(10)}}
	list, _ := c.folders()
	if err := s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	syncOK(t, r, s, c)
	r.Action, r.Target = "applyMoveRules", "Filed"
	r.Rules = []rule{
		{Field: "sender", Op: "equals", Value: "other@example.test", Target: "Filed", Enabled: true},
		{Field: "subject", Op: "equals", Value: "Keep here", Target: "Спам", Enabled: true},
		{Field: "sender", Op: "equals", Value: "sender@example.test", Target: "Filed", Enabled: true},
	}
	if _, err := run(r, func(progress) {}); err == nil || count(t, s, "SELECT count(*) FROM messages WHERE pending<>''") != 0 {
		t.Fatal("empty confirmation must not apply all rules")
	}
	r.Addresses = []string{"Sender@example.test"}
	for range 2 {
		if _, err := run(r, func(progress) {}); err != nil {
			t.Fatal(err)
		}
		if count(t, s, "SELECT count(*) FROM messages WHERE pending='Filed'") != 4 ||
			count(t, s, "SELECT count(*) FROM messages WHERE pending<>'' AND remote NOT IN ('INBOX','Archive')") != 0 {
			t.Fatal("incorrect sender, destination, or folder scope")
		}
	}
	syncOK(t, r, s, c)
	syncOK(t, r, s, c)
	if len(c.boxes["Filed"].data) != 5 || len(c.boxes["Archive"].data) != 0 ||
		len(c.boxes["INBOX"].data) != 2 || c.boxes["INBOX"].data[2] == "" || c.boxes["INBOX"].data[3] == "" ||
		len(c.boxes["Junk"].data) != 0 || count(t, s, "SELECT count(*) FROM messages") != 9 {
		t.Fatal("unexpected moves or duplicates after sync")
	}
}

func TestApplyMoveRulesLocalOverridesAndPending(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	if _, err := s.Exec(`UPDATE messages SET pending='Спам' WHERE remote='INBOX' AND uid=1;
		UPDATE messages SET local_override='Черновики' WHERE remote='INBOX' AND uid=2;
		UPDATE folders SET selected=0 WHERE remote='Filed'`); err != nil {
		t.Fatal(err)
	}
	r.Action, r.Target = "applyMoveRules", "Local"
	r.Addresses = []string{"sender@example.test"}
	r.LocalOnly = []string{"Local"}
	r.Rules = []rule{{Field: "sender", Op: "equals", Value: r.Addresses[0], Target: r.Target, Enabled: true}}
	if err := s.applyRules(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE local_override='Local' AND pending=''") != 3 ||
		count(t, s, "SELECT count(*) FROM messages WHERE pending='Спам' AND local_override IS NULL") != 1 {
		t.Fatal("local filing changed another pending move, drafts or unselected mail")
	}
	r.Target = systemFolders[0]
	r.Rules[0].Target = r.Target
	if err := s.applyRules(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND local_override IS NULL AND pending=''") != 3 {
		t.Fatal("moving back to the underlying folder must not queue a self-move")
	}
	r.Blocked = r.Addresses
	r.Target = "Спам"
	if err := s.applyRules(r); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE pending='Спам'") != 4 {
		t.Fatal("new spam rule did not apply to existing mail")
	}
}

func TestRetryAfterLostMoveReply(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.Blocked = []string{"sender@example.test"}
	c.boxes["INBOX"].data[6] = raw(9)
	c.moveReplyLost = true
	if s.synchronize(r, c, func(progress) {}) == nil {
		t.Fatal("expected disconnect")
	}
	syncOK(t, r, s, c)
	if len(c.boxes["Junk"].data) != 1 || count(t, s, "SELECT count(*) FROM messages") != 7 {
		t.Fatal("retry not idempotent")
	}
}
func TestProfileIsolationAndThreads(t *testing.T) {
	r, s, c := setup(t)
	c.boxes["INBOX"].data[5] = strings.Replace(raw(5), "Subject:", "References: <1@test>\r\nIn-Reply-To: <2@test>\r\nSubject:", 1)
	syncOK(t, r, s, c)
	r.Group = true
	v, e := s.page(r)
	if e != nil {
		t.Fatal(e)
	}
	if v.(map[string]any)["total"] != 3 {
		t.Fatal("unrelated subjects grouped or missing link")
	}
	r.Profile = "other"
	other, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	if count(t, other, "SELECT count(*) FROM messages") != 0 {
		t.Fatal("cross-account leak")
	}
}
func TestOfflinePageReadAndAttachment(t *testing.T) {
	r, s, c := setup(t)
	m := raw(5)
	m = strings.Split(m, "\r\n\r\n")[0] + "\r\nContent-Type: multipart/mixed; boundary=X\r\n\r\n--X\r\nContent-Type: text/plain\r\n\r\nOffline body\r\n--X\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=proof.txt\r\nContent-Transfer-Encoding: base64\r\n\r\nb2s=\r\n--X--\r\n"
	c.boxes["INBOX"].data[5] = m
	syncOK(t, r, s, c)
	s.Close()
	s, e := openStore(r)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	v, e := s.page(r)
	if e != nil {
		t.Fatal(e)
	}
	items := v.(map[string]any)["items"].([]letter)
	if len(items) != 2 {
		t.Fatal(len(items))
	}
	thread, e := s.read(items[0].ID)
	if e != nil || len(thread) != 1 || thread[0].Body != "Offline body" || len(thread[0].Files) != 1 {
		t.Fatal("offline read", e)
	}
	f := thread[0].Files[0]
	b, e := os.ReadFile(filepath.Join(s.dir, f.Key))
	if e != nil || string(b) != "ok" {
		t.Fatal("attachment read failed")
	}
	r.Page = 2
	other, e := s.page(r)
	if e != nil || other.(map[string]any)["items"].([]letter)[0].ID == items[0].ID {
		t.Fatal("pagination")
	}
}
func TestSelectedFoldersAndNewDiscovery(t *testing.T) {
	r, s, c := setup(t)
	list, _ := c.folders()
	for i := range list {
		if list[i].Remote == "Filed" {
			list[i].Selected = false
		}
	}
	s.catalog(list, true)
	c.boxes["New"] = &sampleBox{1, map[uint32]string{1: raw(11)}}
	syncOK(t, r, s, c)
	if count(t, s, "SELECT count(*) FROM messages WHERE remote IN ('Filed','New')") != 0 || count(t, s, "SELECT count(*) FROM folders WHERE remote='New' AND present=1") != 1 {
		t.Fatal("selection changed")
	}
}
func TestConcurrentProfileLock(t *testing.T) {
	r, _, _ := setup(t)
	release, e := lock(r)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = lock(r); e == nil {
		t.Fatal("overlap allowed")
	}
	release()
	release, e = lock(r)
	if e != nil {
		t.Fatal(e)
	}
	release()
}
func TestCredentialRedactionAndStorage(t *testing.T) {
	r, s, c := setup(t)
	r.Secret = credential{Login: "private-auth-login", Password: "private-auth-password"}
	syncOK(t, r, s, c)
	s.Close()
	entries, _ := os.ReadDir(filepath.Join(r.Root, "mail"))
	for _, f := range entries {
		d, e := os.ReadFile(filepath.Join(r.Root, "mail", f.Name()))
		if e != nil || strings.Contains(string(d), r.Secret.Login) || strings.Contains(string(d), r.Secret.Password) {
			t.Fatal("credentials in mail storage")
		}
	}
	if strings.Contains(safe(errors.New(r.Secret.Password)), r.Secret.Password) {
		t.Fatal("raw error exposed")
	}
}
func TestOutgoingRoundTrip(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	os.WriteFile(file, []byte("file"), 0600)
	d := draft{From: "a@example.test", To: "b@example.test", Subject: "Ответ", Body: "Привет", Parent: "<parent@test>", Paths: []string{file}}
	data, to, e := outgoing(d)
	if e != nil || len(to) != 1 {
		t.Fatal(e)
	}
	m, e := parse(strings.NewReader(string(data)), 1, testRoot(t, t.TempDir()))
	if e != nil || m.Subject != d.Subject || m.Body != d.Body || len(m.Files) != 1 {
		t.Fatal("MIME round trip", e)
	}
	sort.Strings(m.Refs)
	if len(m.Refs) == 0 || m.Refs[0] != d.Parent {
		t.Fatal("reply relation")
	}
}

func TestHistoryMappingAndNewInbox(t *testing.T) {
	r, s, c := setup(t)
	folders, _ := c.folders()
	for i := range folders {
		if folders[i].Remote == "INBOX" {
			folders[i].Local = "История"
		}
	}
	s.catalog(folders, true)
	syncOK(t, r, s, c)
	c.boxes["INBOX"].data[6] = raw(6)
	syncOK(t, r, s, c)
	result, e := s.page(r)
	if e != nil || result.(map[string]any)["total"] != 1 {
		t.Fatal("new incoming message not in local inbox", e)
	}
	r.Folder = "История"
	result, e = s.page(r)
	if e != nil || result.(map[string]any)["total"] != 5 {
		t.Fatal("history mapping lost", e)
	}
}

func TestConfirmedFolderSelectionAndRemappingSurviveReconnect(t *testing.T) {
	r, s, c := setup(t)
	list, _ := c.folders()
	for i, f := range list {
		list[i].Selected = f.Remote == "Filed"
		if list[i].Selected {
			list[i].Local = "Работа/Клиенты"
		}
	}
	if err := s.updateCatalog(list, true, true); err != nil {
		t.Fatal(err)
	}
	c.boxes["New"] = &sampleBox{4, map[uint32]string{1: raw(9)}}
	syncOK(t, r, s, c)
	syncOK(t, r, s, c)
	if !reflect.DeepEqual(c.fetches, []string{"Filed:1"}) {
		t.Fatal("unexpected downloads", c.fetches)
	}
	if count(t, s, "SELECT count(*) FROM folders WHERE remote='Filed' AND selected=1 AND local='Работа/Клиенты'") != 1 || count(t, s, "SELECT count(*) FROM folders WHERE selected=1") != 1 {
		t.Fatal("lost selection or mapping")
	}
}

type interruptedFetch struct {
	*fixture
	failures map[uint32]int
	resumes  int
}

func (f *interruptedFetch) fetch(uid uint32) (io.Reader, int64, error) {
	if f.selected == "INBOX" && f.failures[uid] > 0 {
		f.failures[uid]--
		f.selected = ""
		return nil, 0, io.ErrUnexpectedEOF
	}
	return f.fixture.fetch(uid)
}
func (f *interruptedFetch) resumeFetch(name string, valid uint32) error {
	if f.boxes[name].valid != valid {
		return errors.New("generation changed")
	}
	f.resumes++
	f.selected = name
	return nil
}
func TestResumeFetchInPlace(t *testing.T) {
	r, s, base := setup(t)
	c := &interruptedFetch{fixture: base, failures: map[uint32]int{5: 2, 2: 1}}
	retries := 0
	if err := s.synchronize(r, c, func(p progress) {
		if d := p.Diagnostic; d != nil {
			retries++
			if d.Reason != "disconnected" || d.Command != "UID_FETCH" || d.Folder != "inbox" {
				t.Fatal("wrong fetch diagnostic", d)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	if retries != c.resumes {
		t.Fatal("missing fetch retry", retries, c.resumes)
	}
	if c.resumes != 3 || len(c.fetches) != 6 || count(t, s, "SELECT count(*) FROM messages") != 6 {
		t.Fatal("wrong number of retries or duplicate download", c.resumes, c.fetches)
	}
}
func TestRepeatFetchBounded(t *testing.T) {
	r, s, base := setup(t)
	c := &interruptedFetch{fixture: base, failures: map[uint32]int{4: 5}}
	err := s.synchronize(r, c, func(progress) {})
	var step operationError
	if !errors.As(err, &step) || step.uid != 4 || c.resumes != 2 || count(t, s, "SELECT count(*) FROM messages") != 1 {
		t.Fatal("wrong checkpoint after repeated failure", err, c.resumes)
	}
}

func TestNewMailInUnopenedFolderSurvivesRestart(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.Size = 1
	c.boxes["Junk"].data[2] = raw(202)
	c.boxes["Junk"].data[3] = raw(203)
	c.fetches = nil
	syncOK(t, r, s, c)
	if !reflect.DeepEqual(c.fetches, []string{"Junk:3"}) {
		t.Fatal(c.fetches)
	}
	s.Close()
	db, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c.fetches = nil
	var last progress
	if err = db.synchronize(r, c, func(p progress) { last = p }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.fetches, []string{"Junk:2"}) || !last.Counted || last.Loaded != last.Total {
		t.Fatal(c.fetches, last)
	}
	c.fetches = nil
	syncOK(t, r, db, c)
	if len(c.fetches) != 0 {
		t.Fatal(c.fetches)
	}
}

func TestDraftOriginalReadsExactMessageWithoutChangingFlags(t *testing.T) {
	_, s, _ := setup(t)
	if err := comparisonThread(s); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := s.QueryRow("SELECT id FROM messages WHERE json_extract(content,'$.MessageID')='<last@example.test>'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		id     int64
		parent string
		found  bool
	}{{id, "", true}, {0, "<last@example.test>", true}, {id, "<missing>", false}, {0, "", false}} {
		items, err := s.draftOriginal(test.id, test.parent)
		if err != nil || (len(items) == 1) != test.found || (test.found && (items[0].ID != id || items[0].Body == "")) {
			t.Fatal(err, items)
		}
	}
	if count(t, s, "SELECT seen FROM messages WHERE id=?", id) != 0 || count(t, s, "SELECT count(*) FROM seen_queue") != 0 {
		t.Fatal("preview changed read flags")
	}
}
