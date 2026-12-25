package mailcore

import (
	"encoding/json"
	"testing"
)

func TestRuleMoveProgressScopesQueuedAndLocalMail(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	// One earlier move goes to the same destination. A message on Filed
	// only needs its local override reset, without a server command.
	if _, err := s.Exec(`UPDATE messages SET pending='Filed' WHERE remote='INBOX' AND uid=1;
		UPDATE messages SET local_override='Local' WHERE remote='Filed'`); err != nil {
		t.Fatal(err)
	}
	r.Action, r.Target = "applyMoveRules", "Filed"
	r.Addresses = []string{"sender@example.test"}
	r.Rules = []rule{{Field: "sender", Op: "equals", Value: r.Addresses[0], Target: r.Target, Enabled: true}}
	v, err := run(r, func(progress) {})
	if err != nil {
		t.Fatal(err)
	}
	batch := v.(ruleMoveBatch)
	if batch.Total != 5 || len(batch.Pending) != 4 {
		t.Fatal(batch)
	}
	r = request{Action: "sync", Root: r.Root, Attachments: r.Attachments, Profile: r.Profile, Move: &batch}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded request
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	var events []moveProgress
	var last progress
	if err = s.synchronize(decoded, c, func(p progress) {
		if p.Move != nil {
			events = append(events, *p.Move)
		}
		last = p
	}); err != nil {
		t.Fatal(err)
	}
	if len(events) < 4 || events[0].Moved != 1 || last.Move != nil || !last.Counted {
		t.Fatal(events, last)
	}
	for i, e := range events {
		if e.Total != 5 || e.Moved > 5 || (i > 0 && e.Moved < events[i-1].Moved) {
			t.Fatal("invalid counters", events)
		}
	}
	if end := events[len(events)-1]; end.Moved != 5 || end.Updated != 5 || end.UpdateTotal != 5 {
		t.Fatal("expected 4 confirmed, 1 local, 5 refreshed", events)
	}
	if len(c.boxes["Filed"].data) != 6 {
		t.Fatal("tracking must not skip the earlier request")
	}
}

func TestRuleMoveProgressLostConfirmation(t *testing.T) {
	r, s, c := setup(t)
	syncOK(t, r, s, c)
	r.Action, r.Target = "applyMoveRules", "Filed"
	r.Addresses = []string{"sender@example.test"}
	r.Rules = []rule{{Field: "sender", Op: "equals", Value: r.Addresses[0], Target: r.Target, Enabled: true}}
	batch, err := s.stageRules(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Move, r.Action = &batch, "sync"
	var last moveProgress
	report := func(p progress) {
		if p.Move != nil {
			last = *p.Move
		}
	}
	c.moveReplyLost = true
	if err := s.synchronize(r, c, report); err == nil || last.Moved != 0 || last.Total != 5 {
		t.Fatal("unconfirmed MOVE counted", last, err)
	}
	if err := s.synchronize(r, c, report); err != nil {
		t.Fatal(err)
	}
	if last.Moved != 4 || last.Total != 5 || len(c.boxes["Filed"].data) != 6 {
		t.Fatal("a missing row is not a confirmation", last)
	}
}

func TestRuleMoveProgressRetryNeverDoubleCounts(t *testing.T) {
	b := ruleMoveBatch{Total: 2, Pending: []int64{-9007199254740993, 5}}
	var last moveProgress
	report := func(p progress) { last = *p.Move }
	b.begin(report)
	b.confirm(-9007199254740993, report)
	b.begin(report)
	b.confirm(-9007199254740993, report)
	b.confirm(37, report)
	if last.Moved != 1 || last.Total != 2 {
		t.Fatal(last)
	}
	b.confirm(5, report)
	if last.Moved != 2 {
		t.Fatal(last)
	}
}
