package bridge

import (
	"bytes"
	"testing"
)

func TestTransferRestoresFolderMapping(t *testing.T) {
	root := t.TempDir()
	m, err := OpenAccount(root, "55555555-5555-4555-8555-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	old, err := m.TransferCatalog()
	if err != nil {
		t.Fatal(err)
	}
	change := []byte(`[{"Remote":"INBOX","Local":"Входящие","Delimiter":"/","Selected":true,"Selectable":true},
		{"Remote":"A","Local":"Счета","Delimiter":"/","Selected":true,"Selectable":true},
		{"Remote":"B","Local":"Счета","Delimiter":"/","Selected":false,"Selectable":true}]`)
	if err := m.ConfigureFolders(change); err != nil {
		t.Fatal(err)
	}
	updated, err := m.TransferCatalog()
	if err != nil || bytes.Equal(updated, old) {
		t.Fatal("missing change", err)
	}
	other, err := OpenAccount(root, "44444444-4444-4444-8444-444444444444")
	if err != nil || other.RestoreTransferCatalog(old) == nil {
		t.Fatal("cross-account recovery")
	}
	for range 2 {
		if err := m.RestoreTransferCatalog(old); err != nil {
			t.Fatal(err, string(old))
		}
		got, err := m.TransferCatalog()
		if err != nil || !bytes.Equal(got, old) {
			t.Fatal("incomplete rollback", err, string(got))
		}
	}
}
