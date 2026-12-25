package mailcore

import (
	"testing"
	"time"
)

func TestCleanupGracePeriod(t *testing.T) {
	_, s, _ := setup(t)
	bin := folder{"Bin", "Корзина", "/", true, true}
	junk := folder{"Junk", "Спам", "/", true, true}
	nested := folder{"Bin/Nested", "Корзина/Архив", "/", true, true}
	if err := s.catalog([]folder{bin, junk, nested}, true); err != nil {
		t.Fatal(err)
	}
	for _, f := range []folder{bin, junk, nested} {
		for uid := uint32(1); uid <= 3; uid++ {
			if err := s.insert(f, 5, uid, letter{}, "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.Exec("UPDATE folders SET valid=5;UPDATE messages SET pending='Входящие' WHERE uid=2; UPDATE messages SET local_override='Архив' WHERE uid=3"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	policy := CleanupPolicy{2, 1, now, now}
	trash, spam := policy.rules()[0], policy.rules()[1]
	verify := func(rule cleanupRule, at int64, remote string) {
		t.Helper()
		got, err := s.expired(rule, at)
		if err != nil || (remote == "" && len(got) != 0) || (remote != "" && (len(got) != 1 || got[0].Remote != remote || got[0].UID != 1)) {
			t.Fatalf("%+v: %+v %v", rule, got, err)
		}
	}
	if (CleanupPolicy{}).NeedsSync(s.DB, now) || !policy.NeedsSync(s.DB, now) {
		t.Fatal("initial check")
	}
	verify(trash, now, "")
	verify(spam, now, "")
	if policy.NeedsSync(s.DB, now+dayMillis-1) || !policy.NeedsSync(s.DB, now+dayMillis) {
		t.Fatal("deadline")
	}
	verify(trash, now+dayMillis, "")
	verify(spam, now+dayMillis, "Junk")
	verify(trash, now+2*dayMillis-1, "")
	verify(trash, now+2*dayMillis, "Bin")
	verify(cleanupRule{trash.role, 0, now}, now+4*dayMillis, "")
	verify(cleanupRule{trash.role, 1, now + 1}, now+4*dayMillis, "")
	if _, err := s.Exec("UPDATE folders SET valid=6;UPDATE messages SET valid=6"); err != nil {
		t.Fatal(err)
	}
	verify(spam, now+4*dayMillis, "")
	if _, err := s.Exec("UPDATE folders SET selected=0"); err != nil {
		t.Fatal(err)
	}
	verify(spam, now+10*dayMillis, "")
}
