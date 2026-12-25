package mailcore

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

func TestTrashSelectionExcludesSentReply(t *testing.T) {
	r, s, _ := setup(t)
	bin := folder{"Bin", "Корзина", "/", true, true}
	sent := folder{"Sent", "Отправленные", "/", true, true}
	if err := s.catalog([]folder{bin, sent}, true); err != nil {
		t.Fatal(err)
	}
	const ref = "<original@test>"
	if err := s.insert(bin, 5, 7, letter{MessageID: ref}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(sent, 5, 7, letter{MessageID: "<reply@test>", Refs: []string{ref}}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(bin, 5, 8, letter{}, "", ""); err != nil {
		t.Fatal(err)
	}
	var original, reply int64
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='Bin' AND uid=7").Scan(&original); err != nil {
		t.Fatal(err)
	}
	if err := s.QueryRow("SELECT id FROM messages WHERE remote='Sent'").Scan(&reply); err != nil {
		t.Fatal(err)
	}
	r.IDs = []int64{original, reply}
	items, err := s.trashItems(r)
	if err != nil || !reflect.DeepEqual(items, []trashItem{{ID: original, Remote: "Bin", Valid: 5, UID: 7}}) {
		t.Fatal("only the selected copy in Trash may be purged", items, err)
	}
}

// The mock records only commands after authentication, with a synthetic PREAUTH greeting.
func TestTrashPurgesOnlyConfirmedUIDs(t *testing.T) {
	r, s, _ := setup(t)
	box := folder{"Bin", "Корзина", "/", true, true}
	if err := s.catalog([]folder{box}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(box, 5, 7, letter{}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(box, 5, 9, letter{}, "", ""); err != nil {
		t.Fatal(err)
	}
	r.Group = true
	items, err := s.trashItems(r)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	// A move and a new arrival while the confirmed purge waits for sync.
	if _, err := s.Exec("UPDATE messages SET pending='Входящие' WHERE uid=9; INSERT INTO inventory VALUES('Bin',3,0)"); err != nil {
		t.Fatal(err)
	}
	if err := s.insert(box, 5, 8, letter{}, "", ""); err != nil {
		t.Fatal(err)
	}
	r.Trash = items
	for _, step := range []struct {
		valid  int
		reject bool
	}{{6, false}, {5, true}, {5, false}} {
		valid := step.valid
		rejectAt := 0
		if step.reject {
			rejectAt = 2
		}
		sent, events, err := runTrashFixture(t, r, s, valid, rejectAt)
		last := events[len(events)-1]
		if last.Skipped != 1 || (err == nil && (last.Deleted != 1 || last.InFlight != 0)) {
			t.Fatal(last)
		}
		var count, history int
		if e := s.QueryRow("SELECT (SELECT count(*) FROM messages),history FROM inventory WHERE remote='Bin'").Scan(&count, &history); e != nil {
			t.Fatal(e)
		}
		if valid == 6 || step.reject {
			if err == nil || count != 3 || history != 3 {
				t.Fatal("failed purge changed the local mailbox", count, history, err)
			}
		} else if count != 2 || history != 2 {
			t.Fatal("local mailbox out of sync", count, history)
		}
		if valid == 6 {
			if err == nil || len(sent) > 0 {
				t.Fatal("UIDVALIDITY mismatch accepted", sent)
			}
			continue
		}
		if (err != nil) != step.reject || !reflect.DeepEqual(sent, []string{"STORE 7 +FLAGS.SILENT (\\Deleted)", "EXPUNGE 7"}) {
			t.Fatal("wrong UID set or command", sent, err)
		}
	}
	remaining, err := s.trashItems(r)
	if err != nil || len(remaining) != 1 || remaining[0].UID != 8 {
		t.Fatal("unexpected remaining messages", remaining, err)
	}
}

func runTrashFixture(t *testing.T, r request, s *store, valid, rejectAt int) ([]string, []purgeProgress, error) {
	t.Helper()
	worker, remote := net.Pipe()
	done := make(chan []string, 1)
	go func(valid int) {
		defer remote.Close()
		remote.SetDeadline(time.Now().Add(15 * time.Second))
		fmt.Fprint(remote, "* PREAUTH [CAPABILITY IMAP4rev1 UIDPLUS] fixture\r\n")
		reader := bufio.NewScanner(remote)
		var uids []string
		for reader.Scan() {
			line := strings.Fields(reader.Text())
			if len(line) < 2 {
				break
			}
			switch strings.ToUpper(line[1]) {
			case "CAPABILITY":
				fmt.Fprint(remote, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n")
			case "SELECT":
				fmt.Fprintf(remote, "* FLAGS (\\Seen \\Deleted)\r\n* 3 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n", valid)
			case "UID":
				uids = append(uids, strings.Join(line[2:], " "))
				if len(uids) == -rejectAt {
					// Drop the connection after receiving the command, before its reply.
					done <- uids
					return
				}
				if len(uids) == rejectAt && line[2] == "EXPUNGE" {
					fmt.Fprintf(remote, "%s NO denied\r\n", line[0])
					continue
				}
			}
			fmt.Fprintf(remote, "%s OK done\r\n", line[0])
		}
		done <- uids
	}(valid)
	c, err := client.New(worker)
	if err != nil {
		t.Fatal(err)
	}
	var events []purgeProgress
	err = s.purge(r, &mailbox{Client: c}, func(p progress) { events = append(events, *p.Purge) })
	worker.Close()
	sent := <-done
	return sent, events, err
}

func TestPurgeLogin(t *testing.T) {
	timeoutErr := loginFailure(interruptedLogin, os.ErrDeadlineExceeded, "connect", "DIAL")
	for _, tc := range []struct {
		name          string
		first, second error
		calls         int
	}{
		{"timeout", timeoutErr, timeoutErr, 2}, {"recovered", timeoutErr, nil, 2},
		{"credentials", loginError, nil, 1}, {"tls", connectionError, nil, 1}, {"missing", missingLogin, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, delays, retries := 0, 0, 0
			_, err := purgeLogin(request{Action: "purge"}, func(r request) (*mailbox, error) {
				calls++
				if r.loginAttempt != calls {
					t.Fatal(r.loginAttempt)
				}
				if calls == 1 {
					if connectBudget(r) != 12*time.Second {
						t.Fatal("first budget")
					}
					return nil, tc.first
				}
				if connectBudget(r) != timeout {
					t.Fatal("fallback budget")
				}
				return &mailbox{}, tc.second
			}, func(p progress) {
				if p.Purge.Stage == "retry" {
					retries++
					if p.Diagnostic == nil || p.Diagnostic.Reason != "timeout" || progressResponse(p)["progress"] == nil {
						t.Fatal(p)
					}
				} else if p.Purge.Stage != "connecting" || p.Purge.Attempt != calls+1 {
					t.Fatal(p)
				}
			}, func(d time.Duration) {
				delays++
				if d != 3*time.Second {
					t.Fatal(d)
				}
			})
			want := tc.first
			if tc.calls == 2 {
				want = tc.second
			}
			if !errors.Is(err, want) || calls != tc.calls || delays != calls-1 || retries != delays {
				t.Fatal(err, calls, delays, retries)
			}
			if err != nil && failureResponse("purge", err)["diagnostic"].(syncDiagnostic).Attempt != calls {
				t.Fatal(err)
			}
		})
	}
}

func TestPurgeBatches(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sizes    []int
		rejectAt int
	}{
		{"three sources", []int{2, 477, 3879}, 0},
		{"second batch rejected", []int{503}, 4},
		{"second batch loses response", []int{503}, -4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, _ := setup(t)
			var bins []folder
			for i := range tc.sizes {
				bins = append(bins, folder{fmt.Sprintf("Bin|%d", i), "Корзина", "|", true, true})
			}
			if err := s.catalog(bins, true); err != nil {
				t.Fatal(err)
			}
			total, batches := 0, 0
			for i, n := range tc.sizes {
				b := bins[i]
				total += n
				batches += (n + purgeBatchSize - 1) / purgeBatchSize
				// Sparse UIDs with ten digits exercise the worst-case command length.
				_, err := s.Exec("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO messages(remote,valid,uid,thread,stamp,sender,subject,seen,content) SELECT ?,5,1000000000+i*3,CAST(i AS TEXT),i,'test','test',1,'{}' FROM n", n, b.Remote)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.Exec("INSERT INTO inventory VALUES(?,?,0)", b.Remote, n); err != nil {
					t.Fatal(err)
				}
			}
			r.Group = true
			items, err := s.trashItems(r)
			if err != nil || len(items) != total {
				t.Fatal(len(items), err)
			}
			r.Trash = items
			cmds, events, err := runTrashFixture(t, r, s, 5, tc.rejectAt)
			confirmed := total
			if tc.rejectAt != 0 {
				confirmed = purgeBatchSize
				batches = 2
				if err == nil || detailFor(err).Command != "UID_EXPUNGE" || events[len(events)-1].InFlight != purgeBatchSize {
					t.Fatal(err, events)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if len(cmds) != 2*batches {
				t.Fatal(len(cmds))
			}
			for i := 0; i < len(cmds); i += 2 {
				fields := strings.Fields(cmds[i])
				if fields[0] != "STORE" || len(cmds[i]) > 4000 || cmds[i+1] != "EXPUNGE "+fields[1] {
					t.Fatal("invalid UID pair", i)
				}
			}
			var last purgeProgress
			for _, e := range events {
				if e.Total != total || e.Deleted < last.Deleted || e.InFlight > purgeBatchSize || e.Skipped != 0 {
					t.Fatal(e)
				}
				if e.Deleted > last.Deleted && (e.Deleted != last.Deleted+last.InFlight || e.InFlight != 0) {
					t.Fatal(last, e)
				}
				last = e
			}
			left, err := s.trashItems(r)
			if err != nil || len(left) != total-confirmed || last.Deleted != confirmed || count(t, s, "SELECT sum(history) FROM inventory") != total-confirmed {
				t.Fatal(err, len(left), last)
			}
			t.Logf("confirmed %d of %d in %d UID pairs, remaining %d", confirmed, total, batches, len(left))
		})
	}
}
