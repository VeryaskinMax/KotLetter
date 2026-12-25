package mailcore

import (
	"bytes"
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// Simulate DATA through the real net/smtp writer, including the final dot.
// Both endpoints stay in memory and no credentials are used.
func TestSubmissionFinalSMTPReply(t *testing.T) {
	for _, reply := range []string{"250 ok", "450 try later", "550 refused", ""} {
		t.Run(reply, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(3 * time.Second))
			gotBody := make(chan bool, 1)
			go func() {
				c := textproto.NewConn(server)
				defer c.Close()
				defer close(gotBody)
				c.PrintfLine("220 ready")
				for _, prefix := range []string{"EHLO ", "MAIL FROM:", "RCPT TO:", "DATA"} {
					cmd, err := c.ReadLine()
					if err != nil || !strings.HasPrefix(cmd, prefix) {
						return
					}
					if prefix == "DATA" {
						c.PrintfLine("354 send message")
					} else {
						c.PrintfLine("250 ok")
					}
				}
				body, err := c.ReadDotBytes()
				gotBody <- err == nil && string(body) == "hello\n"
				if reply != "" {
					c.PrintfLine("%s", reply)
				}
			}()
			c, err := smtp.NewClient(client, "example.test")
			if err != nil {
				t.Fatal(err)
			}
			err = deliverSMTP(c, "from@example.test", []byte("hello\r\n"), []string{"to@example.test"})
			if !<-gotBody {
				t.Fatal("did not receive complete DATA")
			}
			if (err == nil) != (reply == "250 ok") || errors.Is(err, unconfirmedSMTP) != (reply == "") {
				t.Fatal("wrong SMTP result", err)
			}
		})
	}
}

func submissionFixture(t *testing.T) (request, *store, []folder) {
	t.Helper()
	r, s, _ := setup(t)
	r.Draft = draft{From: "from@test.invalid", To: "to@test.invalid", CC: "cc@test.invalid", Subject: "Проверка", Body: "Текст"}
	r.DraftKey, r.DraftDigest = "reply-42", "snapshot"
	list := []folder{{"Sent Items", systemFolders[1], "/", true, true}}
	if err := s.catalog(list, true); err != nil {
		t.Fatal(err)
	}
	return r, s, list
}

func TestSubmissionLostResponse(t *testing.T) {
	for _, mode := range []string{"provider copy", "already imported", "no provider copy", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			r, s, list := submissionFixture(t)
			if mode == "legacy" {
				r.DraftKey, r.DraftDigest = "", ""
			}
			var submitted []byte
			if err := s.send(r, func(_ request, wire []byte, _ []string) error {
				submitted = bytes.Clone(wire)
				return unconfirmedSMTP
			}); !errors.Is(err, unconfirmedSMTP) {
				t.Fatal(err)
			}
			s.Close()
			s, err := openStore(r)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			c := &testFiling{}
			if err = s.fileSent(list, c); err != nil || c.appends != 0 || count(t, s, "SELECT count(*) FROM messages") != 0 {
				t.Fatal("unconfirmed copy filed during sync", err)
			}
			rows, err := s.pendingSent()
			if err != nil || len(rows) != 1 {
				t.Fatal("pending after restart", err)
			}
			msg := rows[0]
			if msg.Date == 0 || msg.MID == "" || msg.Subject != r.Draft.Subject || !strings.Contains(msg.To, r.Draft.To) || !strings.Contains(msg.CC, r.Draft.CC) || msg.DraftKey != r.DraftKey || msg.DraftDigest != r.DraftDigest {
				t.Fatal("pending header or draft association lost")
			}
			r.ID, r.Name, r.Target = msg.ID, msg.MID, "sent"
			if found, err := s.checkPendingSent(r, c); err != nil || found || c.appends != 0 {
				t.Fatal("lookup had side effects", err)
			}
			alreadySaved := mode == "provider copy" || mode == "already imported"
			if alreadySaved {
				c.stored = submitted
				if found, err := s.checkPendingSent(r, c); err != nil || !found {
					t.Fatal("copy not found", err)
				}
			}
			if mode == "already imported" {
				if err = s.insert(list[0], 8, 14, letter{MessageID: msg.MID, Seen: true}, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if err = s.resolvePendingSent(r); err != nil {
				t.Fatal(err)
			}
			if count(t, s, "SELECT count(*) FROM messages") != 1 {
				t.Fatal("missing or duplicate local copy before sync")
			}
			if err = s.resolvePendingSent(r); err != staleSubmission {
				t.Fatal("duplicate resolution", err)
			}
			for range 2 {
				if err = s.fileSent(list, c); err != nil {
					t.Fatal(err)
				}
			}
			want := 1
			if alreadySaved {
				want = 0
			}
			if c.appends != want || !bytes.Equal(submitted, c.stored) || count(t, s, "SELECT count(*) FROM messages") != 1 {
				t.Fatal("copy filed more than once or modified")
			}
			if rows, err = s.pendingSent(); err != nil || len(rows) != 0 {
				t.Fatal("pending not cleared", err)
			}
		})
	}
}

func TestSubmissionConcurrentDecision(t *testing.T) {
	r, s, _ := submissionFixture(t)
	if rows, err := s.pendingSent(); err != nil || len(rows) != 0 {
		t.Fatal("empty database", err)
	}
	reject := notice("refused")
	calls := 0
	submit := func(_ request, _ []byte, _ []string) error { calls++; return reject }
	err := s.send(r, func(_ request, _ []byte, _ []string) error {
		rows, err := s.pendingSent()
		if err != nil || len(rows) != 1 {
			t.Fatal("missing reservation", err)
		}
		r.ID, r.Name, r.Target = rows[0].ID, rows[0].MID, "notSent"
		if err = s.resolvePendingSent(r); err == nil {
			t.Fatal("settled a live send")
		}
		if err = s.send(r, submit); err != pendingSubmission || calls != 0 {
			t.Fatal("concurrent resend", err)
		}
		return unconfirmedSMTP
	})
	if err != unconfirmedSMTP {
		t.Fatal(err)
	}
	if err = s.send(r, submit); err != pendingSubmission || calls != 0 {
		t.Fatal("unresolved resend", err)
	}
	other := r
	other.DraftKey = "other"
	if err = s.send(other, func(request, []byte, []string) error { return unconfirmedSMTP }); err != unconfirmedSMTP {
		t.Fatal(err)
	}
	stale := r
	stale.ID++
	if err = s.resolvePendingSent(stale); err != staleSubmission {
		t.Fatal("mismatched id", err)
	}
	if err = s.resolvePendingSent(r); err != nil {
		t.Fatal(err)
	}
	if err = s.send(r, submit); err != reject || calls != 1 {
		t.Fatal("manual retry after negative decision", err)
	}
	if rows, err := s.pendingSent(); err != nil || len(rows) != 1 || rows[0].DraftKey != other.DraftKey || count(t, s, "SELECT count(*) FROM sent_drafts") != 1 || count(t, s, "SELECT count(*) FROM messages") != 0 {
		t.Fatal("unrelated entry lost or rejection queued", err)
	}
}
