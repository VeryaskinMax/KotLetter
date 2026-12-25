package mailcore

import (
	"reflect"
	"testing"
)

func TestCorrespondents(t *testing.T) {
	r, s, _ := setup(t)
	folders := []folder{}
	for _, name := range systemFolders {
		folders = append(folders, folder{name, name, "/", true, true})
	}
	if e := s.catalog(folders, true); e != nil {
		t.Fatal(e)
	}
	messages := []struct {
		box      int
		override string
		m        letter
	}{
		{0, "", letter{Sender: "Анна Котова", Address: "anna@example.test", To: "bystander@example.test", CC: "other@example.test", Date: 100}},
		{0, "", letter{Sender: "Старое имя", Address: "ANNA@example.test", Date: 10}},
		{1, "", letter{Sender: "Sender", Address: "me@example.test", To: "anna@example.test, Bob <bob@example.test>", CC: "carol@example.test, me@example.test", Date: 50}},
		{0, "Работа", letter{Address: "ME@example.test", To: "bob@example.test", Date: 80}},
		{0, "", letter{Address: "latest@example.test", Date: 300}},
		{2, "", letter{Address: "draft@example.test"}},
		{3, "", letter{Address: "spam@example.test"}},
		{4, "", letter{Address: "trash@example.test"}},
		{0, "Корзина", letter{Address: "moved@example.test"}},
		{0, "", letter{Address: "bogus"}},
	}
	for i, m := range messages {
		if err := s.insert(folders[m.box], 1, uint32(i+1), m.m, "", m.override); err != nil {
			t.Fatal(err)
		}
	}
	r.Action = "correspondents"
	r.Target = "me@example.test"
	list, err := run(r, func(progress) {})
	want := []mailingRecipient{{"Bob", "bob@example.test"}, {"Анна Котова", "anna@example.test"}, {"", "carol@example.test"}, {"", "latest@example.test"}}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("contacts: %+v %v", list, err)
	}
	r.Profile = "other"
	other, err := run(r, func(progress) {})
	if err != nil || len(other.([]mailingRecipient)) != 0 {
		t.Fatal(other, err)
	}
}
