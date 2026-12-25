package mailcore

import (
	"errors"
	"testing"
)

func TestDraftRetirementsRequireExplicitLinkAndOriginalMailbox(t *testing.T) {
	_, s, c := draftSetup(t)
	c.boxes["Drafts"].data[7] = raw(7)
	if _, err := s.Exec(`UPDATE folders SET valid=777 WHERE remote='Drafts';
		INSERT INTO draft_links(key,remote,valid,uid,retire) VALUES ('selected','Drafts',777,7,1), ('other','Drafts',777,8,0)`); err != nil {
		t.Fatal(err)
	}
	apply := func(keys ...string) error { return s.syncDraftRetirements(keys, c) }
	if err := apply("selected", "other"); !errors.Is(err, draftChanged) || c.removes != 0 {
		t.Fatal(err)
	}
	if _, err := s.Exec("UPDATE folders SET selected=0 WHERE remote='Drafts'"); err != nil {
		t.Fatal(err)
	}
	if err := apply("selected"); !errors.Is(err, draftMapping) || c.removes != 0 {
		t.Fatal(err)
	}
	if _, err := s.Exec("UPDATE folders SET selected=1 WHERE remote='Drafts'"); err != nil {
		t.Fatal(err)
	}
	c.boxes["Drafts"].valid = 778
	if err := apply("selected"); !errors.Is(err, draftChanged) || c.removes != 0 {
		t.Fatal(err)
	}
	c.boxes["Drafts"].valid = 777
	if err := apply("selected"); err != nil || c.removes != 1 || c.writes != 0 {
		t.Fatal(err)
	}
	if err := apply("selected"); !errors.Is(err, draftChanged) || c.removes != 1 {
		t.Fatal(err)
	}
}
