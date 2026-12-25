package bridge

import (
	"encoding/json"
	"errors"
	"path/filepath"
)

// Capture only configuration changed by ConfigureFolders. Includes hidden
// sources and offline retention, never UIDs, messages or transfer payloads.
// The Kotlin side stores this in the authenticated local undo journal.
func (m *Mailbox) TransferCatalog() ([]byte, error) {
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var snapshot []byte
	err = db.QueryRow("SELECT json_object('profile',?, "+
		"'folders',json((SELECT json_group_array(json_object('Remote',remote,'Local',local,"+
		"'Delimiter',delimiter,'Selectable',selectable,'Selected',selected,'Present',present)) "+
		"FROM (SELECT * FROM folders ORDER BY remote))), "+
		"'offline',json((SELECT json_group_array(remote) FROM (SELECT remote FROM offline_mailboxes ORDER BY remote))), "+
		"'initial',EXISTS(SELECT 1 FROM initial_import))", filepath.Base(m.root)).Scan(&snapshot)
	if err != nil {
		return nil, errors.New("storage")
	}
	return snapshot, nil
}

// RestoreTransferCatalog is for crash recovery before scheduling any work.
// No network operation is allowed between journal creation and commit.
func (m *Mailbox) RestoreTransferCatalog(data []byte) error {
	var snapshot struct {
		Profile string
		Folders []struct {
			Remote, Local, Delimiter      string
			Selectable, Selected, Present int
		}
		Offline []string
		Initial int
	}
	if json.Unmarshal(data, &snapshot) != nil || snapshot.Profile != filepath.Base(m.root) || len(snapshot.Folders) == 0 {
		return errors.New("invalid")
	}
	if !m.beginBatch() {
		return errors.New("busy")
	}
	defer m.endBatch()
	if !m.beginEdit() {
		return errors.New("busy")
	}
	defer m.endEdit()
	db, err := m.writeDB()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Only new, unpopulated sources could have been added. Leave all UID
	// baselines of existing folders untouched.
	if _, err = tx.Exec("DELETE FROM folders WHERE valid=0 AND baseline=0 AND remote NOT IN "+
		"(SELECT json_extract(value,'$.Remote') FROM json_each(?,'$.folders'))", string(data)); err != nil {
		return err
	}
	for _, f := range snapshot.Folders {
		if _, err = tx.Exec("UPDATE folders SET local=?,delimiter=?,selectable=?,selected=?,present=? WHERE remote=?",
			f.Local, f.Delimiter, f.Selectable, f.Selected, f.Present, f.Remote); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM offline_mailboxes; DELETE FROM initial_import"); err != nil {
		return err
	}
	for _, remote := range snapshot.Offline {
		if _, err = tx.Exec("INSERT INTO offline_mailboxes VALUES(?)", remote); err != nil {
			return err
		}
	}
	if snapshot.Initial != 0 {
		if _, err = tx.Exec("INSERT INTO initial_import VALUES(1)"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
