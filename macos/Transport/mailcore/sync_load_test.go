package mailcore

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	imapserver "github.com/emersion/go-imap/server"
)

// Count real IMAP commands, including metadata requests. Delay each FETCH
// uniformly so the workload has a reproducible round trip component.
type syncProbe struct {
	backend.Mailbox
	body, sizes, all, flags atomic.Int32
	delay                   time.Duration
}

// go-imap's in-memory backend hardcodes UNSEEN to zero even after STORE.
// Use the mailbox's actual flags when the client requests this STATUS item.
func (p *syncProbe) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	status, err := p.Mailbox.Status(items)
	if err != nil || !slices.Contains(items, imap.StatusUnseen) {
		return status, err
	}
	q := imap.NewSearchCriteria()
	q.WithoutFlags = []string{imap.SeenFlag}
	ids, err := p.Mailbox.SearchMessages(true, q)
	status.Unseen = uint32(len(ids))
	return status, err
}

type probeBackend struct {
	backend.Backend
	box *syncProbe
}
type probeUser struct {
	backend.User
	box *syncProbe
}

func (b probeBackend) Login(info *imap.ConnInfo, login, password string) (backend.User, error) {
	u, e := b.Backend.Login(info, login, password)
	if e != nil {
		return nil, e
	}
	return probeUser{u, b.box}, nil
}
func (u probeUser) GetMailbox(name string) (backend.Mailbox, error) {
	if name == "INBOX" {
		return u.box, nil
	}
	return u.User.GetMailbox(name)
}
func (p *syncProbe) ListMessages(uid bool, ids *imap.SeqSet, items []imap.FetchItem, ch chan<- *imap.Message) error {
	time.Sleep(p.delay)
	if slices.Contains(items, imap.FetchRFC822Size) {
		p.sizes.Add(1)
	} else {
		p.body.Add(1)
	}
	return p.Mailbox.ListMessages(uid, ids, items, ch)
}
func (p *syncProbe) SearchMessages(uid bool, q *imap.SearchCriteria) ([]uint32, error) {
	if len(q.WithFlags)+len(q.WithoutFlags) == 0 {
		p.all.Add(1)
	} else {
		p.flags.Add(1)
	}
	return p.Mailbox.SearchMessages(uid, q)
}

func probeMailbox(t *testing.T, n int, delay time.Duration) (*mailbox, *syncProbe) {
	t.Helper()
	mem := memory.New()
	user, err := mem.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := user.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	box := folder.(*memory.Mailbox)
	box.Messages = nil
	for i := 1; i <= n; i++ {
		data := []byte(raw(i) + strings.Repeat("x", 8192))
		box.Messages = append(box.Messages, &memory.Message{Uid: uint32(i), Size: uint32(len(data)), Date: time.Unix(int64(i), 0), Body: data})
	}
	probe := &syncProbe{Mailbox: box, delay: delay}
	sample := httptest.NewTLSServer(nil)
	pool := x509.NewCertPool()
	pool.AddCert(sample.Certificate())
	listener, err := tls.Listen("tcp", "127.0.0.1:0", sample.TLS.Clone())
	sample.Close()
	if err != nil {
		t.Fatal(err)
	}
	srv := imapserver.New(probeBackend{mem, probe})
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	login := func() (*mailbox, error) {
		return imapLoginWithRoots(request{Endpoint: endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: "TLS"}, Secret: credential{Login: "username", Password: "password"}}, pool)
	}
	c, err := login()
	if err != nil {
		t.Fatal(err)
	}
	c.reconnect = login
	t.Cleanup(func() { c.Logout() })
	return c, probe
}

func TestIMAPSyncWorkload(t *testing.T) {
	r, s, _ := setup(t)
	r.Size = 25
	c, probe := probeMailbox(t, 120, 5*time.Millisecond)
	var last progress
	sync := func() {
		t.Helper()
		if err := s.synchronize(r, c, func(p progress) { last = p }); err != nil {
			t.Fatal(err)
		}
		if last.Loaded != 120 || last.Total != 120 {
			t.Fatal(last)
		}
	}
	start := time.Now()
	sync()
	t.Logf("import 120 letters: %s, %d body FETCH, %d size FETCH", time.Since(start), probe.body.Load(), probe.sizes.Load())
	if probe.body.Load()+probe.sizes.Load() >= 20 || probe.sizes.Load() == 0 {
		t.Fatal("expected bounded batches")
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE seen=0 AND length(json_extract(content,'$.Body'))>8192") != 120 {
		t.Fatal("missing or read messages")
	}
	probe.all.Store(0)
	probe.flags.Store(0)
	r.Checkpoints = last.Checkpoints
	var err error
	c, err = c.reconnect()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	s, err = openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sync()
	t.Logf("idle check: %d UID SEARCH ALL, %d flag searches", probe.all.Load(), probe.flags.Load())
	if probe.all.Load() != 0 || probe.flags.Load() != 2 || !last.Unchanged || last.Processed != 0 {
		t.Fatal("unexpected work on unchanged mailbox", last)
	}
}

func TestCheckpointVerifiesMembershipAndStillReadsFlags(t *testing.T) {
	r, s, _ := setup(t)
	c, probe := probeMailbox(t, 101, 0)
	var last progress
	check := func() {
		t.Helper()
		fresh, err := c.reconnect()
		if err != nil {
			t.Fatal(err)
		}
		defer fresh.Logout()
		if err = s.synchronize(r, fresh, func(v progress) { last = v }); err != nil {
			t.Fatal(err)
		}
		r.Checkpoints = last.Checkpoints
	}
	check()
	if r.Checkpoints["INBOX"].Count != 101 {
		t.Fatal("no checkpoint")
	}
	probe.all.Store(0)
	if err := c.markImportant("INBOX", 1, []uint32{7}, true); err != nil {
		t.Fatal(err)
	}
	if err := c.markSeen("INBOX", 1, []uint32{7}, true); err != nil {
		t.Fatal(err)
	}
	check()
	if probe.all.Load() != 0 || count(t, s, "SELECT count(*) FROM messages JOIN importance i ON message=id WHERE uid=7 AND seen AND marked") != 1 {
		t.Fatal("did not update external flags")
	}
	// Local damage with the same count must not hide a missing UID.
	if _, err := s.Exec("UPDATE messages SET uid=1999 WHERE uid=101"); err != nil {
		t.Fatal(err)
	}
	check()
	if probe.all.Load() != 1 || count(t, s, "SELECT count(*) FROM messages WHERE uid=101") != 1 || last.Processed != 1 {
		t.Fatal("stale local set")
	}
	// A new delivery and an expunge can cancel out in EXISTS.
	if err := c.Append("INBOX", nil, time.Now(), strings.NewReader(raw(102))); err != nil {
		t.Fatal(err)
	}
	if err := c.writeFlag("INBOX", 1, []uint32{1}, true, imap.DeletedFlag); err != nil {
		t.Fatal(err)
	}
	if err := c.Expunge(nil); err != nil {
		t.Fatal(err)
	}
	check()
	if probe.all.Load() != 2 || last.Loaded != 101 || last.Processed != 1 || count(t, s, "SELECT count(*) FROM messages WHERE uid=1") != 0 || count(t, s, "SELECT count(*) FROM messages WHERE uid=102") != 1 {
		t.Fatal("replaced message not detected", last)
	}
	if err := c.writeFlag("INBOX", 1, []uint32{2}, true, imap.DeletedFlag); err != nil {
		t.Fatal(err)
	}
	if err := c.Expunge(nil); err != nil {
		t.Fatal(err)
	}
	check()
	if probe.all.Load() != 3 || last.Loaded != 100 {
		t.Fatal("expunge not detected", last)
	}
	cp := r.Checkpoints["INBOX"]
	cp.Valid++
	r.Checkpoints["INBOX"] = cp
	check()
	if probe.all.Load() != 4 {
		t.Fatal("ignored UIDVALIDITY mismatch")
	}
	r.Checkpoints = nil
	check()
	if probe.all.Load() != 5 {
		t.Fatal("must check on cold start")
	}
}

func TestOrderedReconciliationSparseAndLegacy(t *testing.T) {
	r, s, f := setup(t)
	syncOK(t, r, s, f)
	if _, err := s.Exec(`UPDATE messages SET content=json_remove(content,'$.Version') WHERE remote='INBOX' AND uid=3`); err != nil {
		t.Fatal(err)
	}
	snap := snapshot{valid: 1, next: 15, ids: []uint32{14, 4, 8, 2, 3}, unread: map[uint32]bool{2: true}, flagged: map[uint32]bool{3: true}}
	plan, err := s.prepare(folder{Remote: "INBOX", Local: systemFolders[0]}, snap)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.missing, []uint32{14, 8, 3}) || !slices.Equal(plan.candidates(systemFolders[0], 3), []uint32{14, 8, 4}) {
		t.Fatal("wrong download order", plan.missing, plan.snap.ids)
	}
	if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND uid IN (1,5)") != 0 ||
		count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND seen") != 2 ||
		count(t, s, "SELECT count(*) FROM messages JOIN importance ON message=id WHERE remote='INBOX' AND uid=3 AND marked") != 1 {
		t.Fatal("wrong deletion or flags")
	}
}
