package mailcore

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

func TestBodyFetchResponse(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	remote.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		defer remote.Close()
		fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1] test\r\n")
		scan := bufio.NewScanner(remote)
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			tag := fields[0]
			switch {
			case fields[1] == "EXAMINE":
				fmt.Fprintf(remote, "* 2 EXISTS\r\n* OK [UIDVALIDITY 1] valid\r\n%s OK [READ-ONLY] selected\r\n", tag)
			case !strings.Contains(scan.Text(), "BODY.PEEK[]"):
				return
			case fields[3] == "5":
				fmt.Fprintf(remote, "%s NO [UNAVAILABLE] internal error secret@example.test\r\n", tag)
			case fields[3] == "4":
				fmt.Fprintf(remote, "* 1 FETCH (UID 4 BODY[] {2}\r\nok)\r\n%s OK done\r\n", tag)
			default:
				fmt.Fprintf(remote, "%s NO [LIMIT] secret@example.test\r\n", tag)
			}
		}
	}()
	cl, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cl.Select("INBOX", true); err != nil {
		t.Fatal(err)
	}
	c := &mailbox{Client: cl}
	_, _, err = c.fetch(5)
	d := detailFor(err)
	if d.State != "selected" || d.Status != "NO" || d.Command != "UID_FETCH" || d.Reason != "unavailable" || d.Code != "UNAVAILABLE" || !(&deferredFetches{}).reject(plan{}, 5, err) || safe(stepError("IMAP FETCH", 5, err)) != "IMAP FETCH · UID 5 · NO [UNAVAILABLE] · внутренняя ошибка сервера" {
		t.Fatal(d, err)
	}
	body, _, err := c.fetch(4)
	if err != nil || body == nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	if err != nil || string(data) != "ok" {
		t.Fatal(err)
	}
	_, _, err = c.fetch(3)
	if detailFor(err).Code != "LIMIT" || (&deferredFetches{}).reject(plan{}, 3, err) {
		t.Fatal(err)
	}
}

type refusingBox struct {
	*fixture
	uid      uint32
	attempts int
}

func (c *refusingBox) fetch(id uint32) (io.Reader, int64, error) {
	if c.selected == "INBOX" && id == c.uid {
		c.attempts++
		return nil, 0, diagnosticError{errors.New("private"), syncDiagnostic{Command: "UID_FETCH", Status: "NO", Reason: "unavailable", Code: "UNAVAILABLE", State: "selected"}}
	}
	return c.fixture.fetch(id)
}

func checkDownload(t *testing.T, r request, s *store, c server, loaded, skipped int) {
	t.Helper()
	var last progress
	if err := s.synchronize(r, c, func(p progress) { last = p }); err != nil {
		t.Fatal(err)
	}
	if !last.Counted || last.Loaded != loaded || last.Total != loaded || last.Skipped != skipped || last.Inbox == nil {
		t.Fatalf("progress %+v", last)
	}
	if count(t, s, "SELECT count(*) FROM initial_import") != 0 || count(t, s, "SELECT count(*) FROM skipped_fetch") != skipped {
		t.Fatal("incorrect checkpoint")
	}
	page, err := s.page(r)
	if err != nil || page.(map[string]any)["remaining"] != 0 {
		t.Fatal("phantom missing messages", err, page)
	}
}

func TestRejectedUIDDoesNotBlockImport(t *testing.T) {
	for _, uid := range []uint32{5, 4, 3, 1} {
		t.Run(fmt.Sprint(uid), func(t *testing.T) {
			r, s, f := setup(t)
			c := &refusingBox{fixture: f, uid: uid}
			checkDownload(t, r, s, c, 5, 1)
			if c.attempts != 1 || count(t, s, "SELECT count(*) FROM messages WHERE remote='Filed'") != 1 || count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND uid=?", uid) != 0 {
				t.Fatal("incorrect UID scope")
			}
			snap, _ := f.snapshot("INBOX")
			if !slices.Equal(s.cachedIDs("INBOX", snap.checkpoint()), []uint32{1, 2, 3, 4, 5}) {
				t.Fatal("missing server UID in verified checkpoint")
			}
			s.Close()
			reopened, err := openStore(r)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			f.fetches = nil
			checkDownload(t, r, reopened, f, 5, 1)
			r.InboxOnly = true
			checkDownload(t, r, reopened, f, 5, 1)
			if len(f.fetches) != 0 {
				t.Fatal("automatic retry", f.fetches)
			}
			r.InboxOnly = false
			r.RetrySkipped = true
			checkDownload(t, r, reopened, c, 5, 1)
			if c.attempts != 2 {
				t.Fatal("manual retry missed", c.attempts)
			}
			checkDownload(t, r, reopened, f, 6, 0)
			if !slices.Equal(f.fetches, []string{fmt.Sprintf("INBOX:%d", uid)}) {
				t.Fatal(f.fetches)
			}
		})
	}
}

func TestRejectedUIDDuringOrdinarySync(t *testing.T) {
	r, s, f := setup(t)
	syncOK(t, r, s, f)
	f.boxes["INBOX"].data[6] = raw(6)
	f.boxes["INBOX"].data[7] = raw(7)
	c := &refusingBox{fixture: f, uid: 7}
	checkDownload(t, r, s, c, 7, 1)
	f.boxes["INBOX"].data[8] = raw(8)
	f.fetches = nil
	checkDownload(t, r, s, f, 8, 1)
	if !slices.Equal(f.fetches, []string{"INBOX:8"}) {
		t.Fatal(f.fetches)
	}
	r.RetrySkipped = true
	checkDownload(t, r, s, f, 9, 0)
}

func TestSkippedUIDLifetime(t *testing.T) {
	for _, generation := range []bool{false, true} {
		r, s, f := setup(t)
		checkDownload(t, r, s, &refusingBox{fixture: f, uid: 3}, 5, 1)
		if generation {
			f.boxes["INBOX"] = &sampleBox{9, map[uint32]string{3: raw(99)}}
			checkDownload(t, r, s, f, 2, 0)
			if count(t, s, "SELECT count(*) FROM messages WHERE uid=3 AND valid=9") != 1 {
				t.Fatal("new UID generation hidden")
			}
		} else {
			delete(f.boxes["INBOX"].data, 3)
			checkDownload(t, r, s, f, 5, 0)
		}
	}
}

type refusals struct {
	*fixture
	ids map[uint32]bool
}

func (c *refusals) fetch(id uint32) (io.Reader, int64, error) {
	if c.selected == "INBOX" && c.ids[id] {
		return (&refusingBox{fixture: c.fixture, uid: id}).fetch(id)
	}
	return c.fixture.fetch(id)
}

func TestSkippedCountAndOutage(t *testing.T) {
	r, s, f := setup(t)
	c := &refusals{f, map[uint32]bool{5: true, 4: true, 3: true}}
	if s.synchronize(r, c, func(progress) {}) == nil || count(t, s, "SELECT count(*) FROM skipped_fetch") != 0 || count(t, s, "SELECT count(*) FROM initial_import") != 1 {
		t.Fatal("outage silently skipped")
	}
	delete(c.ids, 4)
	checkDownload(t, r, s, c, 4, 2)
	checkDownload(t, r, s, f, 4, 2)
	r.RetrySkipped = true
	checkDownload(t, r, s, f, 6, 0)
}

func TestDeferralBoundaries(t *testing.T) {
	for _, d := range []syncDiagnostic{
		{State: "selected", Command: "UID_FETCH", Status: "BAD", Reason: "imap_bad"},
		{State: "selected", Command: "UID_FETCH", Status: "NO", Reason: "session"},
		{State: "selected", Command: "UID_FETCH", Status: "NO", Reason: "authentication"},
		{State: "logout", Command: "UID_FETCH", Status: "NO", Reason: "imap_no"},
		{State: "selected", Command: "EXAMINE", Status: "NO", Reason: "imap_no"},
	} {
		if (&deferredFetches{}).reject(plan{}, 1, diagnosticError{errors.New("failure"), d}) {
			t.Fatal(d)
		}
	}
	var d deferredFetches
	err := diagnosticError{errors.New("failure"), syncDiagnostic{State: "selected", Command: "UID_FETCH", Status: "NO", Reason: "imap_no"}}
	if !d.reject(plan{}, 1, err) || !d.reject(plan{}, 2, err) || d.reject(plan{}, 3, err) {
		t.Fatal("unbounded server refusals")
	}
	var strict progress
	if strict.deferred.reject(plan{}, 1, err) {
		t.Fatal("folder operation ignored failure")
	}
}

// A failed grouped request does not identify the affected message. Only
// the subsequent single-UID reply can justify deferring that specific UID.
type refusingBatch struct {
	*refusingBox
	batches int
}

func (b *refusingBatch) messageSizes(ids []uint32) (map[uint32]uint32, error) {
	sizes := map[uint32]uint32{}
	for _, id := range ids {
		sizes[id] = 32
	}
	return sizes, nil
}
func (b *refusingBatch) fetchBodies(ids []uint32) (map[uint32]fetchedMessage, error) {
	b.batches++
	return nil, diagnosticError{errors.New("private"), syncDiagnostic{Command: "UID_FETCH", State: "selected", Status: "NO", Code: "UNAVAILABLE", Reason: "unavailable"}}
}

func TestUnavailableInsideBatch(t *testing.T) {
	r, s, f := setup(t)
	r.Size = 5
	c := &refusingBatch{refusingBox: &refusingBox{fixture: f, uid: 3}}
	if _, err := s.Exec("INSERT INTO move_scan VALUES ('INBOX',1,2)"); err != nil {
		t.Fatal(err)
	}
	err := s.synchronize(r, c, func(progress) {})
	if err != nil || c.batches != 1 || c.attempts != 1 || count(t, s, "SELECT count(*) FROM move_scan") != 1 || !slices.Equal(c.fetches, []string{"INBOX:5", "INBOX:4", "INBOX:2", "INBOX:1", "Filed:1"}) {
		t.Fatal(err, c.batches, c.attempts, c.fetches)
	}
	f.boxes["INBOX"].data[6] = raw(6)
	f.fetches = nil
	if s.synchronize(r, c, func(progress) {}) != nil || c.attempts != 1 || !slices.Equal(f.fetches, []string{"INBOX:6"}) {
		t.Fatal("new arrival blocked", c.attempts, f.fetches)
	}
	f.fetches = nil
	r.RetrySkipped = true
	syncOK(t, r, s, f)
	if count(t, s, "SELECT count(*) FROM move_scan") != 0 || !slices.Equal(f.fetches, []string{"INBOX:3"}) {
		t.Fatal("incomplete move recovery", f.fetches)
	}
}

// Start near the end of a large import. A previously skipped UID must not
// reappear in the denominator on restart or after a page of new arrivals.
func TestSkippedFinalCounter(t *testing.T) {
	r, s, f := setup(t)
	r.Size = 100
	const total = 30426
	f.boxes["Filed"].data = map[uint32]string{}
	for i := uint32(1); i <= total; i++ {
		f.boxes["INBOX"].data[i] = raw(int(i))
	}
	_, err := s.Exec(`UPDATE folders SET valid=1,baseline=30426 WHERE remote='INBOX';
 WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<30426)
 INSERT INTO messages(id,remote,valid,uid,thread,stamp,sender,subject,seen,content)
 SELECT n,'INBOX',1,n,n,n,'','',0,'{"Version":2,"Sender":"","Address":"","Body":""}' FROM ids WHERE n NOT IN (42,43);
 INSERT INTO inventory VALUES('INBOX',30426,0);
 INSERT INTO skipped_fetch VALUES('INBOX',1,42,1)`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.page(r)
	if err != nil || v.(map[string]any)["mailCount"] != total-2 || v.(map[string]any)["remaining"] != 1 {
		t.Fatal("precondition", err)
	}
	var final progress
	err = s.synchronize(r, f, func(p progress) {
		if p.Counted && p.Total != total-1 {
			t.Fatalf("counted %d of %d", p.Loaded, p.Total)
		}
		final = p
	})
	if err != nil || final.Loaded != total-1 || final.Total != total-1 || final.Skipped != 1 || !slices.Equal(f.fetches, []string{"INBOX:43"}) {
		t.Fatal(err, final.Loaded, final.Total, f.fetches)
	}
	t.Logf("automatic: %d/%d, skipped: %d", final.Loaded, final.Total, final.Skipped)
	r.RetrySkipped = true
	checkDownload(t, r, s, f, total, 0)
	t.Logf("manual recovery: %d/%d", total, total)
}

func TestSkippedOnlyMessage(t *testing.T) {
	r, s, f := setup(t)
	f.boxes["Filed"].data = map[uint32]string{}
	f.boxes["INBOX"].data = map[uint32]string{1: raw(1)}
	checkDownload(t, r, s, &refusingBox{fixture: f, uid: 1}, 0, 1)
	checkDownload(t, r, s, f, 0, 1)
	r.RetrySkipped = true
	checkDownload(t, r, s, f, 1, 0)
}
