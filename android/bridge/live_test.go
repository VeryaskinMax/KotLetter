package bridge

import (
	"kotletter/transport/mailcore"
	"testing"
)

func TestLiveViewPreservesQueuedAndReplaced(t *testing.T) {
	for _, change := range []string{"INSERT INTO seen_queue VALUES(-2)", "INSERT INTO importance VALUES(-2,0,1)", "UPDATE messages SET pending='Корзина' WHERE id=-2", "UPDATE messages SET uid=20 WHERE id=-2", "UPDATE folders SET valid=111 WHERE remote='INBOX'", "UPDATE folders SET selected=0 WHERE remote='INBOX'"} {
		m, db := moveFixture(t)
		draftSQL(t, db, change)
		v := m.NewLiveFolder()
		defer v.Cancel()
		n, err := v.commit([]liveRow{{id: -2, remote: "INBOX", valid: 10, uid: 2, next: mailcore.LiveFlags{Seen: true, Important: true}}})
		if err != nil || n != 0 {
			t.Fatal(change, err, n)
		}
	}
}
