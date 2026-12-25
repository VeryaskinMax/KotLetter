package bridge

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

type mailRule struct {
	Field, Op, Value, Target string
	Enabled                  bool
}

type ruleSet struct {
	Rules   []mailRule
	Blocked []string
}

// mailcore reports confirmed MOVE and subsequent folder refresh separately
// for a batch to one destination. Never present one subset as the total.
func (m *Mailbox) trackMoves(fields map[string]any) {
	db, err := m.readOnlyDB()
	if err != nil {
		return
	}
	defer db.Close()
	rows, err := db.Query("SELECT id,pending FROM messages WHERE pending<>''")
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []int64
	var target string
	for rows.Next() {
		var id int64
		var name string
		if rows.Scan(&id, &name) != nil || target != "" && target != name {
			return
		}
		target = name
		ids = append(ids, id)
	}
	if rows.Err() == nil && len(ids) > 0 {
		fields["move"] = map[string]any{"target": target, "pending": ids, "total": len(ids)}
	}
}

// Keep the matcher in mailcore. Android only validates the configuration and
// enforces the same unambiguous server destination as a manual UID MOVE.
func attachRules(fields map[string]any, data []byte, snapshot inboxSummary, history bool) error {
	if len(data) == 0 && !history {
		return nil
	}
	var set ruleSet
	if json.Unmarshal(data, &set) != nil {
		return errors.New("invalid")
	}
	sources := map[string]int{}
	for _, f := range snapshot.Folders {
		if !f.Hidden {
			sources[f.Local]++
		}
	}
	var locals []string
	for _, f := range snapshot.localOnly {
		sources[f.Local]++
		locals = append(locals, f.Local)
	}
	if len(locals) > 0 {
		fields["localOnly"] = locals
	}
	var active []mailRule
	for _, r := range set.Rules {
		if !r.Enabled {
			continue
		}
		value := strings.TrimSpace(r.Value)
		if (r.Field != "sender" && r.Field != "subject" && r.Field != "domain") ||
			(r.Op != "contains" && r.Op != "equals") || value == "" ||
			(r.Field == "domain" && strings.TrimPrefix(value, "@") == "") ||
			r.Target == "" || r.Target == "Черновики" || r.Target == "Спам" {
			return errors.New("invalid")
		}
		if sources[r.Target] != 1 {
			if history {
				return errors.New("move_target")
			}
			// Do not let a lower priority rule move mail elsewhere when
			// the first matching destination is no longer available.
			r.Target = "Входящие"
		}
		active = append(active, r)
	}
	if len(set.Blocked) > 0 && sources["Спам"] != 1 {
		if history {
			return errors.New("move_target")
		}
		var protect []mailRule
		for _, address := range set.Blocked {
			protect = append(protect, mailRule{"sender", "equals", address, "Входящие", true})
		}
		active = append(protect, active...)
		set.Blocked = nil
	}
	if history && len(active) == 0 && len(set.Blocked) == 0 {
		return errors.New("invalid")
	}
	fields["rules"], fields["blocked"] = active, set.Blocked
	return nil
}

// RuleSenders resolves actual selected IDs, including collapsed thread
// members, rather than trusting the sender of the thread preview.
func (m *Mailbox) RuleSenders(ids []byte, target string) ([]byte, error) {
	var selected []int64
	if m.demo() || target == "" || json.Unmarshal(ids, &selected) != nil || len(selected) == 0 {
		return nil, errors.New("invalid")
	}
	return execute(m.root, map[string]any{"action": "addresses", "ids": selected, "target": target})
}

// ApplyRules queues a local transaction. A scoped request after a manual move
// must never degrade into applying all rules when the sender list is empty.
func (m *Mailbox) ApplyRules(data []byte, target string, senders []byte) (int64, error) {
	if m.demo() {
		return 0, errors.New("invalid")
	}
	fields := map[string]any{"action": "apply"}
	scoped := target != "" || len(senders) > 0
	if scoped {
		var addresses []string
		if target == "" || json.Unmarshal(senders, &addresses) != nil || len(addresses) == 0 {
			return 0, errors.New("invalid")
		}
		fields["action"], fields["target"], fields["addresses"] = "applyMoveRules", target, addresses
	}
	if !m.beginBatch() {
		return 0, errors.New("busy")
	}
	defer m.endBatch()
	if !m.beginEdit() {
		return 0, errors.New("busy")
	}
	defer m.endEdit()
	before, err := m.readSummary(false)
	if err != nil {
		return 0, err
	}
	if before.PendingFlags != 0 {
		return 0, errors.New("flags_pending")
	}
	// The unscoped desktop command can replace pending targets. Require
	// existing work to settle first. Scoped staging skips queued IDs itself.
	if !scoped && before.PendingMoves != 0 {
		return 0, errors.New("move_pending")
	}
	if err = attachRules(fields, data, before, true); err != nil {
		return 0, err
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return 0, err
	}
	defer db.Close()
	// Protect stale IMAP generations and linked drafts under custom mappings.
	var unsafe bool
	err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM messages m JOIN folders f USING(remote)
        WHERE f.selected AND f.present AND f.local NOT IN ('Отправленные','Черновики')
        AND (m.valid<>f.valid OR NOT f.selectable OR m.uid NOT BETWEEN 1 AND 4294967295
          OR EXISTS(SELECT 1 FROM draft_links d WHERE d.remote=m.remote AND d.valid=m.valid
            AND (d.uid=m.uid OR d.pending_uid=m.uid OR
            (d.pending_mid<>'' AND d.pending_mid=json_extract(m.content,'$.MessageID'))))))`).Scan(&unsafe)
	if err != nil {
		return 0, errors.New("storage")
	}
	if unsafe {
		return 0, errors.New("stale")
	}
	// Local-only rules never enter the MOVE queue. Include their changed
	// placements in the result so the list is refreshed immediately.
	var local map[int64]string
	if len(before.localOnly) != 0 {
		local, err = rulePlacements(db)
		if err != nil {
			return 0, errors.New("storage")
		}
	}
	if _, err = execute(m.root, fields); err != nil {
		return 0, err
	}
	var pending int64
	if db.QueryRow("SELECT count(*) FROM messages WHERE pending<>''").Scan(&pending) != nil {
		return 0, errors.New("storage")
	}
	if local != nil {
		after, err := rulePlacements(db)
		if err != nil {
			return 0, errors.New("storage")
		}
		for id, path := range after {
			if local[id] != path {
				pending++
			}
		}
	}
	return pending - before.PendingMoves, nil
}

func rulePlacements(db *sql.DB) (map[int64]string, error) {
	rows, err := db.Query(`SELECT id,local_override FROM messages WHERE local_override IN (SELECT path FROM android_local_folders)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]string{}
	for rows.Next() {
		var id int64
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		result[id] = path
	}
	return result, rows.Err()
}
