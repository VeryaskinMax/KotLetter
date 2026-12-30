package mailcore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A test-only executable replaces the network boundary in the UI acceptance host.
// All database and synchronisation operations use the application implementation.
func TestUIBridge(t *testing.T) {
	if os.Getenv("KOTLETTER_UI_TEST") != "1" {
		t.Skip("used by Tests/ui.sh")
	}
	var r request
	if e := json.NewDecoder(os.Stdin).Decode(&r); e != nil {
		t.Fatal(e)
	}
	enc := json.NewEncoder(os.Stdout)
	var value any
	var e error
	c := newFixture()
	// Exercise the real non-blocking profile lock without opening a network connection.
	if (r.Endpoint.Host == "bin.example.test" && (r.Action == "sync" || r.Action == "purge")) ||
		(r.Endpoint.Host == "parallel.example.test" && r.Action == "sync") {
		release, err := lock(r)
		if err != nil {
			enc.Encode(map[string]any{"error": safe(err)})
			return
		}
		defer release()
	}
	switch r.Action {
	case "mailView":
		if r.Endpoint.Host == "read-error.example.test" {
			e = notice("test read failure")
		} else {
			value, e = run(r, func(progress) {})
		}
	case "syncDrafts":
		value = true // test host must never log into an external IMAP server
	case "applyMoveRules":
		// Keep the progress state observable even on tiny synthetic mailboxes.
		time.Sleep(600 * time.Millisecond)
		value, e = run(r, func(progress) {})
	case "scrollFixture", "threadFixture", "mappingFixture", "readerFixture":
		var s *store
		s, e = openStore(r)
		if e == nil {
			defer s.Close()
			if r.Action == "readerFixture" {
				e = readerFixture(s, 120)
			} else if r.Action == "mappingFixture" {
				inbox := folder{"INBOX", "Входящие", "/", true, true}
				e = s.catalog([]folder{inbox, {"Filed", "Архив", "/", true, false}}, true)
				if e == nil {
					_, e = s.Exec("UPDATE folders SET valid=1,baseline=50000")
				}
				if e == nil {
					_, e = s.Exec("INSERT INTO inventory VALUES('INBOX',16637,0)")
				}
				for i := 1; i <= r.Size && e == nil; i++ {
					e = s.insert(inbox, 1, uint32(i), letter{Subject: "Письмо", Date: int64(i)}, "", "")
				}
			} else if r.Action == "scrollFixture" {
				inbox := folder{"INBOX", "Входящие", "/", true, true}
				draft := folder{"Drafts", systemFolders[2], "/", true, true}
				spam := folder{"Junk", systemFolders[3], "/", true, true}
				trash := folder{"Trash", systemFolders[4], "/", true, true}
				e = s.catalog([]folder{inbox, draft, spam, trash}, true)
				if e == nil {
					_, e = s.Exec("UPDATE folders SET valid=1")
				}
				for _, box := range []folder{draft, spam, trash} {
					if e == nil {
						e = s.insert(box, 1, 1, letter{Subject: "Служебное письмо", Address: "service@example.test"}, "", "")
					}
				}
				for i := 1; i <= 100 && e == nil; i++ {
					address := []string{"news@github.com", "news@figma.com", "news@notion.so", "news@example.test"}[(i-1)%4]
					if i == 100 || i == 1 {
						address = "pair@example.test"
					}
					msg := letter{Version: 2, Subject: fmt.Sprintf("Письмо %03d", i), MessageID: fmt.Sprintf("<scroll-%d@test>", i), Sender: address, Address: address, Body: "Предпросмотр сообщения", Date: int64(100000 + i), Seen: true}
					e = s.insert(inbox, 1, uint32(i), msg, "", "")
				}
			} else {
				e = comparisonThread(s)
			}
		}
		value = true
	case "checkPendingSent":
		// Isolated UI tests must never connect to a real IMAP server.
		value = false
	case "send", "sendMailing":
		if r.Draft.Subject == "Sender switch fixture" && (r.Profile != "00000000-0000-0000-0000-000000000022" ||
			r.Secret.Login != "second" || r.Endpoint.Host != "second-smtp.example.test" ||
			r.Draft.From != "second@example.test" || r.Draft.Body != "\n\nВторой" || r.Draft.To != "recipient@example.test") {
			e = notice("Профиль, адресат, подпись или настройки отправителя не совпадают.")
			break
		}
		var s *store
		s, e = openStore(r)
		if e == nil {
			defer s.Close()
			e = s.send(r, func(_ request, wire []byte, recipients []string) error {
				if r.Endpoint.Host == "parallel.example.test" {
					// A second SMTP attempt must fail the test, even if the UI groups copies.
					f, err := os.OpenFile(filepath.Join(r.Root, r.Profile+"-smtp"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
					if err != nil {
						return err
					}
					defer f.Close()
					_, err = f.Write(wire)
					return err
				}
				for _, recipient := range recipients {
					if recipient == "unknown@example.test" {
						return unconfirmedSMTP
					}
					if recipient == "reject@example.test" {
						if r.Action == "sendMailing" {
							return recipientRefusal(550)
						}
						return notice("Тестовый сервер отклонил отправку.")
					}
				}
				return nil
			})
		}
		value = true
	case "pushSeen":
		value = true
	case "purge":
		if r.Endpoint.Host == "offline.example.test" {
			_, e = purgeLogin(r, func(request) (*mailbox, error) {
				return nil, loginFailure(interruptedLogin, os.ErrDeadlineExceeded, "connect", "DIAL")
			}, func(p progress) { enc.Encode(progressResponse(p)) }, func(time.Duration) { time.Sleep(200 * time.Millisecond) })
			break
		}
		if r.Endpoint.Host != "bin.example.test" || len(r.Trash) != 1 || r.Trash[0].Remote != "Trash" || r.Trash[0].UID != 1 || r.Trash[0].Valid != 1 {
			e = connectionError
			break
		}
		path := filepath.Join(r.Root, r.Profile+"-calls")
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		enc.Encode(progressResponse(progress{Purge: &purgeProgress{Stage: "deleting", Total: 1, InFlight: 1}}))
		time.Sleep(200 * time.Millisecond)
		_, e = f.WriteString("p")
		enc.Encode(progressResponse(progress{Purge: &purgeProgress{Stage: "deleting", Total: 1, Deleted: 1}}))
		f.Close()
		value = true
	case "serverFolderCounts":
		// Leave time to edit the mapping while the first STATUS is outstanding.
		time.Sleep(2 * time.Second)
		reportFolderCounts(t.Context(), r.Folders, func(name string) (int, error) {
			if c.boxes[name] == nil {
				return 0, connectionError
			}
			return c.messageCount(name)
		}, func(p progress) { enc.Encode(progressResponse(p)) })
		value = true
	case "smtp", "imap", "checkFolders":
		if r.Secret.Login != "anna" || r.Secret.Password != "fixture" {
			e = loginError
		} else if r.Action == "checkFolders" {
			value, e = c.folders()
		} else {
			value = true
		}
	case "newFolder", "renameFolder", "reparentFolder":
		// Record the server boundary without sending folder commands over IMAP.
		if r.Endpoint.Host != "pause.example.test" || r.Secret.Login != "anna" {
			e = connectionError
			break
		}
		f, err := os.OpenFile(filepath.Join(r.Root, r.Profile+"-folder-edits"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, e = fmt.Fprintln(f, r.Action, r.Folder, r.Target, r.Name)
		f.Close()
		value = true
	case "discover":
		list, _ := c.folders()
		list = append(list, folder{"Container", "Container", "/", false, false}, folder{"Container/Team", "Container/Team", "/", true, true})
		value = list
	case "watchInbox":
		value = false
		if r.Inbox == nil || r.Secret.Login != "anna" || r.Secret.Password != "fixture" {
			e = loginError
			break
		}
		switch r.Endpoint.Host {
		case "imap.gmail.com", "IMAP.Googlemail.com.":
			// Simulate the initial IDLE handshake without a network connection.
			time.Sleep(500 * time.Millisecond)
			if r.Inbox.Next == 3 {
				e = atStage(io.ErrUnexpectedEOF, "idle", "IDLE", "INBOX", nil)
				break
			}
			enc.Encode(map[string]any{"progress": progress{InboxReady: true, InboxChanged: r.Inbox.Next == 2}})
			if r.Inbox.Next == 4 {
				e = atStage(io.ErrUnexpectedEOF, "idle", "IDLE", "INBOX", nil)
				break
			}
			io.Copy(io.Discard, os.Stdin)
		case "unready.example.test":
			// A temporary outage before the first IDLE acknowledgement.
			e = atStage(io.ErrUnexpectedEOF, "idle", "IDLE", "INBOX", nil)
		case "recover.example.test":
			// A second EXAMINE must use the newest successful inbox cursor.
			if r.Inbox.Next == 2 {
				enc.Encode(map[string]any{"progress": progress{InboxReady: true, InboxChanged: true}})
				io.Copy(io.Discard, os.Stdin)
				break
			}
			enc.Encode(map[string]any{"progress": progress{InboxReady: true}})
			e = atStage(io.ErrUnexpectedEOF, "idle", "IDLE", "INBOX", nil)
		case "instant.example.test", "lost.example.test":
			enc.Encode(map[string]any{"progress": progress{InboxReady: true}})
			time.Sleep(600 * time.Millisecond)
			if r.Endpoint.Host == "lost.example.test" {
				e = atStage(io.ErrUnexpectedEOF, "idle", "IDLE", "INBOX", nil)
				break
			}
			for range 8 {
				enc.Encode(map[string]any{"progress": progress{InboxChanged: true}})
			}
			io.Copy(io.Discard, os.Stdin)
		}
	case "sync":
		if r.Endpoint.Host == "parallel.example.test" {
			value, e = true, parallelSendFixture(r)
			break
		}
		if r.Endpoint.Host == "moves.example.test" {
			// A manual move is already queued before the user applies the
			// rule. Drain both together and report only the confirmed batch.
			value = true
			if r.Move == nil {
				break
			}
			s, err := openStore(r)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			list, err := s.folders()
			if err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 100; i++ {
				c.boxes["INBOX"].data[uint32(i)] = raw(i)
			}
			c.boxes["Junk"] = &sampleBox{1, map[uint32]string{1: raw(101)}}
			e = s.flush(r, c, list, func(p progress) {
				enc.Encode(progressResponse(p))
				time.Sleep(180 * time.Millisecond)
			})
			break
		}
		if r.Endpoint.Host == "diagnostic.example.test" {
			path := filepath.Join(r.Root, r.Profile+"-calls")
			if _, err := os.Stat(path); os.IsNotExist(err) {
				if err := os.WriteFile(path, []byte("failed"), 0600); err != nil {
					t.Fatal(err)
				}
				d := detailFor(atStage(io.ErrUnexpectedEOF, "snapshot", "EXAMINE", "INBOX", nil))
				enc.Encode(progressResponse(progress{Diagnostic: &d}))
				d.Command, d.Attempt, d.Reason = "UID_SEARCH_UNSEEN", 2, "unavailable"
				enc.Encode(map[string]any{"diagnostic": d, "error": "private mailbox anna@example.test"})
				return
			}
			value = true
			break
		}
		if r.Endpoint.Host == "instant.example.test" || r.Endpoint.Host == "lost.example.test" || r.Endpoint.Host == "timer.example.test" {
			f, err := os.OpenFile(filepath.Join(r.Root, r.Profile+"-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			kind := "f"
			if r.RetrySkipped {
				kind = "m"
			} else if r.InboxOnly {
				kind = "i"
			}
			_, e = f.WriteString(kind)
			f.Close()
			enc.Encode(map[string]any{"progress": progress{Inbox: &inboxCursor{1, 1, 0}, Counted: true}})
			if r.MeasureSync {
				enc.Encode(progressResponse(progress{Timings: []syncTiming{{Command: "DIAL", Count: 1, MaxMs: 17, TotalMs: 17}}}))
			}
			time.Sleep(80 * time.Millisecond)
			value = true
			break
		}
		if r.Endpoint.Host == "idle.example.test" {
			// Bind the hint to the temporary profile so cross-profile reuse fails.
			hint := checkpoint{Valid: 1, Next: 101, Count: 100, Digest: r.Profile}
			enc.Encode(map[string]any{"progress": progress{Loaded: 100, Total: 100, Counted: true,
				Unchanged: r.Checkpoints["INBOX"] == hint, Checkpoints: map[string]checkpoint{"INBOX": hint}}})
			value = true
			break
		}
		if r.Endpoint.Host == "counter.example.test" || r.Endpoint.Host == "bin.example.test" {
			path := filepath.Join(r.Root, r.Profile+"-calls")
			f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.WriteString("x"); err != nil {
				t.Fatal(err)
			}
			info, err := f.Stat()
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			enc.Encode(map[string]any{"progress": progress{Loaded: int(info.Size()), Total: 50, Counted: true}})
			time.Sleep(250 * time.Millisecond)
			value = true
			break
		}
		if r.Endpoint.Host == "pause.example.test" {
			enc.Encode(map[string]any{"progress": progress{Loaded: 4, Total: 20, Counted: true}})
			time.Sleep(45 * time.Second)
			value = true
			break
		}
		if r.Endpoint.Host == "offline.example.test" {
			e = connectionError
			break
		}
		if r.Endpoint.Host == "ready.example.test" {
			value = true
			break
		}
		// Match the production worker's parent-lifetime check during the UI test.
		go func() { io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
		var s *store
		s, e = openStore(r)
		if e == nil {
			defer s.Close()
			if r.Endpoint.Host == "attachments.example.test" {
				c.boxes["INBOX"].data[5] = "From: sender@example.test\r\nSubject: Sample\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=sample.bin\r\n\r\nreceived attachment"
				e = s.synchronize(r, c, func(progress) {})
			} else {
				e = syncUIFixture(r, s, c, func(p progress) { enc.Encode(map[string]any{"progress": p}); time.Sleep(1 * time.Second) })
			}
		}
		value = true
	default:
		value, e = run(r, func(progress) {})
	}
	if e != nil {
		enc.Encode(failureResponse(r.Action, e))
	} else {
		enc.Encode(map[string]any{"result": value})
	}
}

// The first worker holds the profile lock until Swift has checked the local
// copy. Only the follow-up worker may file it on the simulated IMAP server.
func parallelSendFixture(r request) error {
	s, err := openStore(r)
	if err != nil {
		return err
	}
	defer s.Close()
	base := filepath.Join(r.Root, r.Profile)
	list := []folder{{"INBOX", systemFolders[0], "/", true, true}, {"Sent Items", systemFolders[1], "/", true, true}}
	if _, err := os.Stat(base + "-held"); os.IsNotExist(err) {
		if err := s.catalog(list, true); err != nil {
			return err
		}
		if err := os.WriteFile(base+"-held", nil, 0600); err != nil {
			return err
		}
		for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
			if _, err := os.Stat(base + "-release"); err == nil {
				return nil
			}
			time.Sleep(25 * time.Millisecond)
		}
		return os.ErrDeadlineExceeded
	}
	wire, err := os.ReadFile(base + "-smtp")
	if err != nil {
		return err
	}
	c := &testFiling{}
	for range 2 {
		if err := s.fileSent(list, c); err != nil {
			return err
		}
	}
	if c.appends != 1 || !bytes.Equal(c.stored, wire) {
		return notice("Expected exactly one matching Sent copy")
	}
	return os.WriteFile(base+"-filed", nil, 0600)
}

func comparisonThread(s *store) error {
	inbox := folder{"INBOX", "Входящие", "/", true, true}
	sent := folder{"Sent", "Отправленные", "/", true, true}
	if err := s.catalog([]folder{inbox, sent}, true); err != nil {
		return err
	}
	topic := "Айдентика «Севера» — финальный пакет"
	original := letter{MessageID: "<original@example.test>", Subject: topic, Sender: "Анна Белова", Address: "anna@sever.example", To: "max@sever.example", Body: "Максим, отправлю финальные материалы в четверг. Какие версии логотипа нужны для передачи разработчикам?", Date: 1796803200, Seen: true}
	reply := letter{MessageID: "<reply@example.test>", ParentID: original.MessageID, Refs: []string{original.MessageID}, Subject: "Re: " + topic, Sender: "Максим Соколов", Address: "max@sever.example", To: "Анна Белова <anna@sever.example>", Body: "Анна, нужны версии для светлого и тёмного фона. Добавь, пожалуйста, примеры для презентации и сайта.", Date: original.Date + 3600, Seen: true}
	last := letter{MessageID: "<last@example.test>", ParentID: reply.MessageID, Refs: []string{original.MessageID, reply.MessageID}, Subject: "Re: " + topic, Sender: original.Sender, Address: original.Address, To: original.To, Body: "Собрала финальные материалы по айдентике. В пакете есть всё, чтобы передать макеты в работу.", Date: reply.Date + 3600}
	self := letter{MessageID: "<self@example.test>", Subject: "Проверка Отправленных KotLetter", Sender: reply.Sender, Address: reply.Address, To: reply.Address, Body: "Проверка сохранения отправленной копии.", Date: last.Date + 3600, Seen: true}
	for _, row := range []struct {
		box folder
		uid uint32
		msg letter
	}{{inbox, 1, original}, {sent, 1, reply}, {inbox, 2, last}, {inbox, 3, self}, {sent, 2, self}} {
		row.msg.Version = 2
		if err := s.insert(row.box, 1, row.uid, row.msg, "", ""); err != nil {
			return err
		}
	}
	return nil
}

// A timer tick starts a new worker. The test server must remember moves made
// by the previous worker, or it silently puts the mail back in the inbox.
func syncUIFixture(r request, s *store, c *fixture, report func(progress)) error {
	if r.Endpoint.Host != "imap.example.test" {
		return s.synchronize(r, c, report)
	}
	path := filepath.Join(r.Root, r.Profile+"-fixture.json")
	mail := make(map[string]map[uint32]string)
	if data, err := os.ReadFile(path); err == nil {
		if err = json.Unmarshal(data, &mail); err != nil {
			return err
		}
		for name, box := range c.boxes {
			if saved := mail[name]; saved != nil {
				box.data = saved
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := s.synchronize(r, c, report); err != nil {
		return err
	}
	for name, box := range c.boxes {
		mail[name] = box.data
	}
	data, err := json.Marshal(mail)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func TestUITimerPreservesMoveAcrossWorkers(t *testing.T) {
	r, s, c := setup(t)
	r.Endpoint.Host = "imap.example.test"
	r.Size = 100
	syncOK(t, r, s, c)
	if _, err := s.Exec("UPDATE messages SET pending='Filed' WHERE remote='INBOX' AND uid=5"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := syncUIFixture(r, s, newFixture(), func(progress) {}); err != nil {
			t.Fatal(err)
		}
		if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX'") != 4 ||
			count(t, s, "SELECT count(*) FROM messages WHERE remote='Filed'") != 2 {
			t.Fatal("the next worker lost the confirmed move")
		}
	}
}
