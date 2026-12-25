package bridge

import (
	"bufio"
	"fmt"
	"maps"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/utf7"
)

const gmailStatusCaps = "LIST-STATUS CONDSTORE"

// Give the client the capabilities at login so a successful refresh must
// issue exactly one command. An empty reply models an interrupted connection.
func queryGmailStatus(t *testing.T, caps, reply string) (map[string]gmailFolder, error) {
	t.Helper()
	local, peer := net.Pipe()
	defer local.Close()
	peer.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan []string, 1)
	go func() {
		defer peer.Close()
		fmt.Fprintf(peer, "* PREAUTH [CAPABILITY IMAP4rev1 %s] fixture\r\n", caps)
		var commands []string
		reader := bufio.NewScanner(peer)
		for reader.Scan() {
			tag, cmd, _ := strings.Cut(reader.Text(), " ")
			commands = append(commands, cmd)
			if reply == "" || len(commands) > 1 {
				break
			}
			fmt.Fprint(peer, strings.ReplaceAll(strings.ReplaceAll(reply, "\n", "\r\n"), "$tag", tag))
		}
		done <- commands
	}()
	c, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	c.Timeout = 2 * time.Second
	folders, err := gmailStatus(c)
	c.Terminate()
	commands := <-done
	const want = `LIST "" "*" RETURN (STATUS (MESSAGES UIDNEXT UIDVALIDITY UNSEEN HIGHESTMODSEQ))`
	if caps == gmailStatusCaps {
		if len(commands) != 1 || commands[0] != want {
			t.Fatalf("expected one LIST-STATUS, got %q", commands)
		}
	} else if len(commands) != 0 {
		t.Fatalf("sent command without capabilities: %q", commands)
	}
	return folders, err
}

func TestGmailStatusCatalog(t *testing.T) {
	const label = "[Gmail]/Вся почта & архив"
	encoded, err := utf7.Encoding.NewEncoder().String(label)
	if err != nil {
		t.Fatal(err)
	}
	got, err := queryGmailStatus(t, gmailStatusCaps, fmt.Sprintf(`* LIST (\NOSELECT) "/" "[Gmail]"
* LIST (\All) "/" "%s"
* LIST (\NonExistent) "." "Inactive"
* LIST () NIL "inbox"
* STATUS INBOX (UIDNEXT 1 UIDVALIDITY 4294967295 UNSEEN 0 MESSAGES 0 HIGHESTMODSEQ 1)
* STATUS "%s" (highestmodseq 18446744073709551615 MESSAGES 3 UIDNEXT 4294967295 UIDVALIDITY 8 UNSEEN 2)
* LIST () "/" "Disabled"
$tag OK complete
`, encoded, encoded))
	want := map[string]gmailFolder{
		"[Gmail]":  {Delimiter: "/"},
		"Inactive": {Delimiter: "."},
		"Disabled": {Delimiter: "/", Selectable: true},
		"INBOX":    {Selectable: true, Valid: 4294967295, Next: 1, ModSeq: 1},
		label:      {Delimiter: "/", Selectable: true, Valid: 8, Next: 4294967295, Count: 3, Unseen: 2, ModSeq: 18446744073709551615},
	}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("catalog: %+v, %v", got, err)
	}
}

const gmailStatusList = "* LIST () \"/\" INBOX\n"
const gmailStatusItems = "MESSAGES 2 UIDNEXT 5 UIDVALIDITY 42 UNSEEN 1 HIGHESTMODSEQ 9"

func TestGmailStatusMissingCounter(t *testing.T) {
	items := strings.Fields(gmailStatusItems)
	for i := 0; i < len(items); i += 2 {
		t.Run(items[i], func(t *testing.T) {
			partial := strings.Join(append(items[:i:i], items[i+2:]...), " ")
			got, err := queryGmailStatus(t, gmailStatusCaps, gmailStatusList+"* STATUS INBOX ("+partial+")\n$tag OK done\n")
			if err != nil || !got["INBOX"].Selectable || got["INBOX"].ModSeq != 0 {
				t.Fatalf("incomplete snapshot: %+v, %v", got, err)
			}
		})
	}
}

func TestGmailStatusRejectsAmbiguousResults(t *testing.T) {
	const status = "* STATUS INBOX (" + gmailStatusItems + ")\n"
	const ok = "$tag OK done\n"
	for name, response := range map[string]string{
		"empty":             ok,
		"duplicate listing": gmailStatusList + "* LIST () NIL inbox\n" + status + ok,
		"duplicate status":  gmailStatusList + status + status + ok,
		"unknown folder":    gmailStatusList + "* STATUS Other (" + gmailStatusItems + ")\n" + ok,
		"bad UTF7":          "* LIST () NIL \"&bad\"\n" + ok,
		"bad item list":     gmailStatusList + "* STATUS INBOX NIL\n" + ok,
		"refused":           gmailStatusList + status + "$tag NO private server text\n",
		"interrupted":       "",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := queryGmailStatus(t, gmailStatusCaps, response)
			if got != nil || err != errGmailStatus {
				t.Fatalf("accepted malformed reply: %+v, %v", got, err)
			}
		})
	}
}

func TestGmailStatusRejectsBadCounters(t *testing.T) {
	for _, tc := range []struct{ old, bad string }{
		{"MESSAGES 2", "MESSAGES 4294967296"},
		{"UIDVALIDITY 42", "UIDVALIDITY 0"},
		{"UIDNEXT 5", "UIDNEXT 2"},
		{"UNSEEN 1", "UNSEEN 3"},
		{"HIGHESTMODSEQ 9", "HIGHESTMODSEQ -1"},
		{"HIGHESTMODSEQ 9", "HIGHESTMODSEQ 18446744073709551616"},
		{"UNSEEN 1", "UNSEEN 1 unseen 1"},
		{"HIGHESTMODSEQ 9", "HIGHESTMODSEQ 9 UNSEEN"},
	} {
		t.Run(tc.bad, func(t *testing.T) {
			items := strings.Replace(gmailStatusItems, tc.old, tc.bad, 1)
			got, err := queryGmailStatus(t, gmailStatusCaps, gmailStatusList+"* STATUS INBOX ("+items+")\n$tag OK done\n")
			if got != nil || err != errGmailStatus {
				t.Fatalf("accepted malformed reply: %+v, %v", got, err)
			}
		})
	}
}

func TestGmailStatusRequiresCapabilities(t *testing.T) {
	for _, caps := range []string{"CONDSTORE", "LIST-STATUS"} {
		got, err := queryGmailStatus(t, caps, "")
		if got != nil || err != errGmailStatus {
			t.Fatalf("accepted missing capabilities: %+v, %v", got, err)
		}
	}
}
