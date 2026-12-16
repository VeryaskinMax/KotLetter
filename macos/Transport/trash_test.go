package main

import (
	"bufio"
	"fmt"
	"net"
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
		worker, remote := net.Pipe()
		done := make(chan []string, 1)
		go func(valid int) {
			defer remote.Close()
			remote.SetDeadline(time.Now().Add(4 * time.Second))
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
					if step.reject && line[2] == "EXPUNGE" {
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
		err = s.purge(r, &mailbox{Client: c})
		worker.Close()
		sent := <-done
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
