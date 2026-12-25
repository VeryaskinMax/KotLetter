package bridge

import (
	"encoding/json"
	"testing"
)

func TestConfigureSharedLocalPaths(t *testing.T) {
	m := account(t, t.TempDir())
	list := []folder{
		{"INBOX", "Входящие", "/", true, true},
		{"[Gmail]/All Mail", "Входящие", "/", true, true},
		{"Спам", "Спам", "|", true, true},
		{"Нежелательная почта", " Спам ", "|", true, true},
	}
	raw, _ := json.Marshal(list)
	if err := m.ConfigureFolders(raw); err != nil {
		t.Fatal(err)
	}
	s, err := m.readSummary(false)
	if err != nil || len(s.Folders) != len(list) {
		t.Fatalf("expected every source to survive confirmation: %+v %v", s, err)
	}
	locals := map[string]string{}
	for _, f := range s.Folders {
		locals[f.Remote] = f.Local
	}
	if locals["INBOX"] != "Входящие" || locals["[Gmail]/All Mail"] != "Входящие" ||
		locals["Спам"] != "Спам" || locals["Нежелательная почта"] != "Спам" {
		t.Fatalf("mapping lost: %v", locals)
	}
}

func TestConfigureFoldersValidation(t *testing.T) {
	inbox := folder{"INBOX", "Входящие", ".", true, true}
	m := account(t, t.TempDir())
	for _, tc := range [][]folder{
		{}, {{"INBOX", "Входящие", ".", true, false}},
		{{"INBOX", "Другая", ".", true, true}},
		{inbox, inbox},
		{inbox, {"INBOX", "Другая", ".", true, true}},
		{inbox, {"INBOX.Sent", "  ", ".", true, true}},
		{inbox, {"INBOX.Sent", "Почта", ".", false, true}},
		{inbox, {"INBOX.Sent\r\n", "Почта", ".", true, true}},
	} {
		raw, _ := json.Marshal(tc)
		checkError(t, m.ConfigureFolders(raw), "invalid")
	}
	raw, _ := json.Marshal([]folder{inbox, {"Box", "Блок", ".", false, false}})
	if err := m.ConfigureFolders(raw); err != nil {
		t.Fatal(err)
	}
	s, err := m.readSummary(false)
	if err != nil || !s.importing || len(s.Folders) != 1 || s.Folders[0].Remote != "INBOX" {
		t.Fatalf("wrong initial selection %+v %v", s, err)
	}
	checkError(t, m.SyncInbox("127.0.0.1", 1, "reader", "fixture"), "busy")
	_, err = CheckFolders("https://example.test", 993, "reader", "fixture")
	checkError(t, err, "invalid")
}
