package bridge

import (
	"encoding/json"
	"testing"
)

func TestAndroidRuleHistory(t *testing.T) {
	m, db := moveFixture(t)
	rules := []byte(`{"rules":[
        {"field":"sender","op":"contains","value":"example","target":"Корзина","enabled":false},
        {"field":"domain","op":"equals","value":" @Example.TEST ","target":"Архив","enabled":true},
        {"field":"subject","op":"contains","value":"СЧёт","target":"Корзина","enabled":true}],
        "blocked":["spam@example.test"]}`)
	_, err := db.Exec(`INSERT INTO folders(remote,local,delimiter,selectable,selected,valid) VALUES
        ('Sent','Отправленные','/',1,1,11),('Junk','Спам','/',1,1,12);
        UPDATE messages SET content='{"Address":"Buyer@Example.test","Subject":"счёт"}';
        UPDATE messages SET remote='Sent', valid=11 WHERE id=-8;
        UPDATE messages SET content='{"Address":"SPAM@Example.Test"}' WHERE id=-2;
        UPDATE messages SET content='{"Address":"other@test.local","Subject":"Мой Счёт"}' WHERE id=-3`)
	moveOK(t, err)
	run := func() (int64, error) { return m.ApplyRules(rules, "", nil) }
	if _, err = run(); err == nil {
		t.Fatal("stale generation")
	}
	_, err = db.Exec("DELETE FROM messages WHERE id=-5")
	moveOK(t, err)
	data, err := m.RuleSenders(moveIDs(-2, largeID, -4), "Архив")
	moveOK(t, err)
	var senders []string
	moveOK(t, json.Unmarshal(data, &senders))
	if len(senders) != 2 {
		t.Fatal(senders)
	}
	n, err := run()
	moveOK(t, err)
	if n != 4 {
		t.Fatalf("got %d moves", n)
	}
	for id, want := range map[int64]string{largeID: "Архив", -2: "Спам", -3: "Корзина", -4: "Архив", -6: "", -7: "", -8: ""} {
		var got string
		moveOK(t, db.QueryRow("SELECT pending FROM messages WHERE id=?", id).Scan(&got))
		if got != want {
			t.Fatalf("%d moved to %q instead of %q", id, got, want)
		}
	}
	_, err = run()
	checkError(t, err, "move_pending")
	_, err = db.Exec("UPDATE messages SET pending='' WHERE id<>-4; UPDATE messages SET pending='Входящие' WHERE id=-4")
	moveOK(t, err)
	_, err = m.ApplyRules(rules, "Архив", []byte("[]"))
	checkError(t, err, "invalid")
	n, err = m.ApplyRules(rules, "Архив", []byte(`["buyer@example.test","spam@example.test"]`))
	moveOK(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	var previous string
	moveOK(t, db.QueryRow("SELECT pending FROM messages WHERE id=-4").Scan(&previous))
	if previous != "Входящие" {
		t.Fatal("replaced pending move")
	}
	requireMoves(t, m, 2)
}

func TestAndroidRuleGuard(t *testing.T) {
	m, db := moveFixture(t)
	_, err := db.Exec("DELETE FROM messages WHERE id=-5")
	moveOK(t, err)
	data := []byte(`{"rules":[{"field":"sender","op":"equals","value":"x@test.local","target":"Архив","enabled":true}]}`)
	_, err = m.ApplyRules(data, "", nil)
	checkError(t, err, "stale")
	_, err = db.Exec("DELETE FROM draft_links; UPDATE folders SET local='Архив' WHERE remote='Trash'")
	moveOK(t, err)
	_, err = m.ApplyRules(data, "", nil)
	checkError(t, err, "move_target")
	fields := map[string]any{}
	s, err := m.readSummary(false)
	moveOK(t, err)
	moveOK(t, attachRules(fields, data, s, false))
	if fields["rules"].([]mailRule)[0].Target != "Входящие" {
		t.Fatal("unsafe fallback")
	}
	_, err = m.ApplyRules([]byte(`{"rules":[{"field":"bogus","enabled":true}]}`), "", nil)
	checkError(t, err, "invalid")
	if !m.beginBatch() {
		t.Fatal("busy")
	}
	defer m.endBatch()
	_, err = m.ApplyRules(data, "", nil)
	checkError(t, err, "busy")
	requireMoves(t, m, 0)
}
