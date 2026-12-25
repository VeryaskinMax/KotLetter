package mailcore

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

// A new connection for every run, just like the Mac worker. Count commands
// after authentication, independent of TLS, server latency and UI rendering.
type gmailPeer struct {
	names       []string
	counts      map[string]int
	rev         map[string]uint64
	starred     map[string]int
	delay       time.Duration
	reject      bool
	noCondstore bool
	inboxReply  string
}

func gmailFixture(t *testing.T) (request, *store, *gmailPeer) {
	t.Helper()
	r, s, _ := setup(t)
	r.Action = "sync"
	r.Endpoint = endpoint{"imap.gmail.com", "TLS", 993}
	r.Secret.Login = "user@example.test"
	g := &gmailPeer{counts: map[string]int{}, rev: map[string]uint64{}, starred: map[string]int{}}
	var folders []folder
	for i, n := range []int{2643, 23, 2652, 0, 9, 0, 3, 0} {
		name := fmt.Sprintf("box%d", i)
		if i == 0 {
			name = "INBOX"
		}
		g.names = append(g.names, name)
		g.counts[name] = n
		g.rev[name] = 1 << 42
		folders = append(folders, folder{name, name, "/", true, true})
	}
	if err := s.updateCatalog(folders, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("DELETE FROM initial_import; UPDATE folders SET valid=1"); err != nil {
		t.Fatal(err)
	}
	for name, n := range g.counts {
		if n == 0 {
			continue
		}
		_, err := s.Exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
 INSERT INTO messages(remote,valid,uid,thread,stamp,sender,subject,seen,content)
 SELECT ?,1,i,'thread',i,'test','test',?, '{"Version":1}' FROM ids`, n, name, name != "box6")
		if err != nil {
			t.Fatal(err)
		}
	}
	return r, s, g
}

func (g *gmailPeer) status(name string) string {
	n := g.counts[name]
	unread := 0
	if name == "box6" {
		unread = n
	}
	return fmt.Sprintf("* STATUS %s (MESSAGES %d UIDVALIDITY 1 UIDNEXT %d UNSEEN %d HIGHESTMODSEQ %d)\r\n", name, n, n+1, unread, g.rev[name])
}
func (g *gmailPeer) serve(peer net.Conn, done chan []string) {
	defer peer.Close()
	var calls []string
	defer func() { done <- calls }()
	caps := "IMAP4rev1 LIST-STATUS"
	if !g.noCondstore {
		caps += " CONDSTORE"
	}
	fmt.Fprintf(peer, "* PREAUTH [CAPABILITY %s] ready\r\n", caps)
	scanner := bufio.NewScanner(peer)
	name := ""
	for scanner.Scan() {
		tag, cmd, _ := strings.Cut(scanner.Text(), " ")
		calls = append(calls, cmd)
		parts := strings.Fields(cmd)
		var b strings.Builder
		time.Sleep(g.delay)
		switch parts[0] {
		case "LIST":
			extended := strings.Contains(cmd, "RETURN")
			if extended && g.reject {
				fmt.Fprintf(peer, "%s BAD unsupported\r\n", tag)
				continue
			}
			for _, box := range g.names {
				fmt.Fprintf(&b, "* LIST () \"/\" %s\r\n", box)
				if extended {
					b.WriteString(g.status(box))
				}
			}
		case "STATUS":
			if g.inboxReply != "" && strings.Contains(cmd, "HIGHESTMODSEQ") {
				fmt.Fprint(peer, strings.ReplaceAll(g.inboxReply, "$tag", tag))
				continue
			}
			b.WriteString(g.status(strings.Trim(parts[1], "\"")))
		case "EXAMINE":
			name = strings.Trim(parts[1], "\"")
			n := g.counts[name]
			fmt.Fprintf(&b, "* %d EXISTS\r\n* OK [UIDVALIDITY 1] v\r\n* OK [UIDNEXT %d] n\r\n", n, n+1)
		case "UID":
			if parts[1] == "SEARCH" {
				b.WriteString("* SEARCH")
				if strings.Contains(cmd, "FLAGGED") {
					if id := g.starred[name]; id != 0 {
						fmt.Fprintf(&b, " %d", id)
					}
				} else if !strings.Contains(cmd, "UNSEEN") || name == "box6" {
					for i := 1; i <= g.counts[name]; i++ {
						fmt.Fprintf(&b, " %d", i)
					}
				}
				b.WriteString("\r\n")
			} else if parts[1] == "FETCH" && strings.Contains(cmd, "BODY.PEEK") {
				body := raw(2644)
				fmt.Fprintf(&b, "* 2644 FETCH (UID 2644 BODY[] {%d}\r\n%s)\r\n", len(body), body)
			} else if parts[1] == "FETCH" && strings.Contains(cmd, "FLAGS") {
				for i := 1; i <= g.counts[name]; i++ {
					flags := "\\Seen"
					if name == "box6" {
						flags = ""
					}
					if i == g.starred[name] {
						flags += " \\Flagged"
					}
					fmt.Fprintf(&b, "* %d FETCH (UID %d FLAGS (%s))\r\n", i, i, flags)
				}
			} else {
				return
			}
		default:
			return
		}
		fmt.Fprintf(peer, "%s%s OK done\r\n", b.String(), tag)
	}
}
func (g *gmailPeer) check(t *testing.T, r request, s *store) (progress, []string) {
	t.Helper()
	return g.checkReceived(t, r, s, 0)
}

func (g *gmailPeer) checkReceived(t *testing.T, r request, s *store, received int) (progress, []string) {
	t.Helper()
	local, peer := net.Pipe()
	peer.SetDeadline(time.Now().Add(time.Second * 15))
	done := make(chan []string, 1)
	go g.serve(peer, done)
	c, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	m := &mailbox{Client: c, compactFlags: syncGmail(r) || IsYandexIMAP(r.Endpoint.Host), preferFetch: IsYandexIMAP(r.Endpoint.Host)}
	var last progress
	started := time.Now()
	err = s.synchronize(r, m, func(p progress) { last = p })
	m.Terminate()
	calls := <-done
	t.Logf("commands=%d elapsed=%v", len(calls), time.Since(started))
	if err != nil || !last.Counted || last.Loaded != 5330+received || last.Total != 5330+received || last.Processed != received || last.Inbox == nil || int(last.Inbox.Count) != 2643+received {
		t.Fatalf("err=%v last=%+v calls=%v", err, last, calls)
	}
	return last, calls
}

// Compare the same mailbox and link under each provider's command policy.
// No DNS, TLS, user credentials or live mail. Time starts after authentication.
func TestRepeatedInboxOnly(t *testing.T) {
	for _, host := range []string{"imap.gmail.com", "imap.yandex.ru", "imap.beget.com"} {
		t.Run(host, func(t *testing.T) {
			r, s, g := gmailFixture(t)
			r.Endpoint.Host = host
			p, _ := g.check(t, r, s)
			r.Checkpoints = p.Checkpoints
			r.InboxOnly = true
			if !testing.Short() {
				g.delay = 20 * time.Millisecond
			}
			for i := 0; i < 3; i++ {
				p, calls := g.check(t, r, s)
				t.Logf("request sequence: %v", calls)
				if len(calls) == 0 || !strings.HasPrefix(calls[0], "STATUS ") || strings.Contains(calls[0], "HIGHESTMODSEQ") != syncGmail(r) {
					t.Fatal("unexpected provider probe", calls)
				}
				if syncGmail(r) && len(calls) != 1 {
					t.Fatal("rechecked unchanged inbox", calls)
				}
				if len(p.Checkpoints) != 1 || p.Checkpoints["INBOX"].Count != 2643 {
					t.Fatal("unexpected INBOX checkpoint")
				}
				r.Checkpoints = p.Checkpoints
			}
		})
	}
}

func TestGmailInboxThenFullSync(t *testing.T) {
	r, s, g := gmailFixture(t)
	p, _ := g.check(t, r, s)
	r.InboxOnly = true
	// Missing in-memory hints must not prevent lookup of the disk proof.
	if _, calls := g.check(t, r, s); len(calls) != 1 {
		t.Fatal(calls)
	}
	r.Checkpoints = p.Checkpoints
	g.starred["INBOX"] = 123
	g.rev["INBOX"]++
	_, calls := g.check(t, r, s)
	if len(calls) != 3 || !strings.Contains(calls[2], "FLAGGED") ||
		count(t, s, "SELECT count(*) FROM importance JOIN messages ON id=message WHERE remote='INBOX' AND uid=123 AND marked=1") != 1 {
		t.Fatal("missed changed flag with unchanged totals", calls)
	}
	r.InboxOnly = false
	if _, calls = g.check(t, r, s); len(calls) != 3 {
		t.Fatal("lost other labels' proofs", calls)
	}
	r.InboxOnly = true
	if _, calls = g.check(t, r, s); len(calls) != 1 {
		t.Fatal(calls)
	}
	g.counts["INBOX"]++
	g.rev["INBOX"]++
	_, calls = g.checkReceived(t, r, s, 1)
	if !strings.Contains(strings.Join(calls, " "), "FETCH 2644") ||
		count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND uid=2644") != 1 {
		t.Fatal("missed arrival", calls)
	}
}

func TestGmailInboxRequiresPriorSyncAndCondstore(t *testing.T) {
	r, s, g := gmailFixture(t)
	// Populate inventory via a server without extended LIST support. This
	// models an existing profile without a saved Gmail revision.
	g.reject = true
	g.check(t, r, s)
	g.reject = false
	r.InboxOnly = true
	if _, calls := g.check(t, r, s); len(calls) == 0 || !strings.HasPrefix(calls[0], "EXAMINE ") {
		t.Fatal("extra probe before first full check", calls)
	}
	r.InboxOnly = false
	p, _ := g.check(t, r, s)
	r.InboxOnly, r.Checkpoints = true, p.Checkpoints
	g.noCondstore = true
	if _, calls := g.check(t, r, s); len(calls) != 3 || strings.Contains(calls[0], "HIGHESTMODSEQ") ||
		!strings.Contains(calls[2], "FLAGGED") {
		t.Fatal("expected standard check without CONDSTORE", calls)
	}
}

func TestGmailInboxUntrustedStatus(t *testing.T) {
	r, s, g := gmailFixture(t)
	p, _ := g.check(t, r, s)
	r.InboxOnly = true
	r.Checkpoints = p.Checkpoints
	ok := "$tag OK done\r\n"
	for _, reply := range []string{"$tag BAD unsupported\r\n", ok, g.status("INBOX") + g.status("INBOX") + ok,
		g.status("box1") + ok, strings.Replace(g.status("INBOX"), "HIGHESTMODSEQ", "OTHER", 1) + ok} {
		g.inboxReply = reply
		_, calls := g.check(t, r, s)
		if len(calls) < 3 || !strings.HasPrefix(calls[1], "EXAMINE") || !strings.Contains(calls[2], "ALL") {
			t.Fatal("trusted invalid status", calls)
		}
	}
}

func TestGmailRepeatedSync(t *testing.T) {
	r, s, g := gmailFixture(t)
	if !testing.Short() {
		g.delay = 20 * time.Millisecond
	}
	p, _ := g.check(t, r, s)
	r.Checkpoints = p.Checkpoints
	if _, calls := g.check(t, r, s); len(calls) != 1 || !strings.Contains(calls[0], "HIGHESTMODSEQ") {
		t.Fatal(calls)
	}
	r.Checkpoints = nil
	fresh, err := openStore(r)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if _, calls := g.check(t, r, fresh); len(calls) != 1 {
		t.Fatal("cache lost across restart", calls)
	}
}

func TestGmailRefreshChangedLabel(t *testing.T) {
	r, s, g := gmailFixture(t)
	g.check(t, r, s)
	g.rev["box1"]++
	g.starred["box1"] = 5
	_, calls := g.check(t, r, s)
	if len(calls) != 4 || !strings.Contains(calls[1], "box1") || count(t, s, "SELECT count(*) FROM importance JOIN messages ON id=message WHERE remote='box1' AND uid=5 AND marked=1") != 1 {
		t.Fatal(calls)
	}
	g.starred["box1"] = 12
	g.rev["box1"]++
	g.check(t, r, s)
	if count(t, s, "SELECT count(*) FROM importance JOIN messages ON id=message WHERE remote='box1' AND uid=12 AND marked=1") != 1 || count(t, s, "SELECT count(*) FROM importance WHERE marked=1") != 1 {
		t.Fatal("missed a change with unchanged counts")
	}
	// Local contents must agree even with a valid server revision.
	if _, err := s.Exec("DELETE FROM importance"); err != nil {
		t.Fatal(err)
	}
	_, calls = g.check(t, r, s)
	if len(calls) != 4 || count(t, s, "SELECT count(*) FROM importance WHERE marked=1") != 1 {
		t.Fatal(calls)
	}
}
func TestGmailFallbacks(t *testing.T) {
	r, s, g := gmailFixture(t)
	g.check(t, r, s)
	r.Secret.Login = "another@example.test"
	if _, calls := g.check(t, r, s); len(calls) < 20 {
		t.Fatal("reused another login")
	}
	g.rev["box4"] = 0
	if _, calls := g.check(t, r, s); len(calls) != 4 || !strings.Contains(calls[1], "box4") {
		t.Fatal(calls)
	}
	g.reject = true
	if _, calls := g.check(t, r, s); len(calls) < 20 || !strings.HasPrefix(calls[1], "LIST") {
		t.Fatal("fallback failed", calls)
	}
	g.reject = false
	r.Endpoint.Host = "imap.example.test"
	if _, calls := g.check(t, r, s); strings.Contains(calls[0], "RETURN") {
		t.Fatal("non-Gmail used extension")
	}
}
func TestGmailInitialCounts(t *testing.T) {
	r, s, g := gmailFixture(t)
	if _, err := s.Exec("INSERT INTO initial_import VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	_, calls := g.check(t, r, s)
	for _, cmd := range calls {
		if strings.HasPrefix(cmd, "STATUS ") {
			t.Fatal("redundant count", cmd)
		}
	}
	if len(calls) < 20 {
		t.Fatal("initial import skipped snapshots")
	}
	if _, calls = g.check(t, r, s); len(calls) != 1 {
		t.Fatal("first refresh after import", calls)
	}
}

func TestGmailCatalogWithMemoryHints(t *testing.T) {
	r, s, g := gmailFixture(t)
	p, _ := g.check(t, r, s)
	r.Checkpoints = p.Checkpoints
	g.rev["INBOX"]++
	g.starred["INBOX"] = 2000
	_, calls := g.check(t, r, s)
	if len(calls) != 3 || !strings.HasPrefix(calls[1], "EXAMINE") || !strings.Contains(calls[2], "FLAGGED") ||
		count(t, s, "SELECT count(*) FROM importance JOIN messages ON id=message WHERE remote='INBOX' AND uid=2000 AND marked=1") != 1 {
		t.Fatal("did not reconcile changed label with fresh catalog", calls)
	}
	// A replaced local UID invalidates the previous proof even with
	// unchanged counts and flags.
	m := &gmailPass{status: map[string]GmailFolder{"INBOX": {Selectable: true, Valid: 1, Next: 5001, Count: 2643, ModSeq: g.rev["INBOX"]}}, next: make(map[string][32]byte)}
	ids := make([]uint32, 2643)
	for i := range ids {
		ids[i] = uint32(i + 1)
	}
	key, ok := m.digest("INBOX", snapshot{ids: ids, next: 5001, valid: 1, flagged: map[uint32]bool{2000: true}})
	if !ok {
		t.Fatal("missing reference digest")
	}
	m.prior = key[:]
	if _, ok := m.reuse(s, "INBOX"); !ok {
		t.Fatal("did not reuse matching state")
	}
	if _, err := s.Exec("UPDATE messages SET uid=5000 WHERE remote='INBOX' AND uid=2000"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.reuse(s, "INBOX"); ok {
		t.Fatal("reused invalid local UID")
	}
}

func TestGmailInterruptedCatalog(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	go func() {
		defer peer.Close()
		fmt.Fprint(peer, "* PREAUTH [CAPABILITY IMAP4rev1 LIST-STATUS CONDSTORE] ready\r\n")
		bufio.NewReader(peer).ReadString('\n')
		fmt.Fprint(peer, "* LIST () \"/\" INBOX\r\n")
	}()
	c, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Terminate()
	m := &mailbox{Client: c}
	names, pass, err := m.gmailCatalog(request{})
	if err == nil || pass != nil || len(names) != 0 || detailFor(err).Command != "LIST_STATUS" {
		t.Fatalf("used incomplete catalog: %v", err)
	}
}
