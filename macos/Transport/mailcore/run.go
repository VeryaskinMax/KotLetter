package mailcore

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"syscall"
	"time"
)

func run(r request, report func(progress)) (_ any, returnedErr error) {
	switch r.Action {
	case "importAddresses":
		return importAddresses(r.Name)
	case "watchVisible":
		return watchVisible(r, report)
	case "watchInbox":
		if r.Inbox == nil || r.Inbox.Valid == 0 {
			return false, nil
		}
		c, err := imapLogin(r)
		if err != nil {
			return nil, err
		}
		defer c.Terminate()
		c.watchFlags = r.WatchFlags
		return c.watchInbox(*r.Inbox, report, idleRenewal)
	case "senderIcon":
		icon := senderIcon(r.Name, siteIconClient)
		if icon == nil {
			icon = []byte{}
		}
		return icon, nil
	case "serverFolderCounts":
		// The profile may not exist yet. This connection never opens a local
		// store or selects a mailbox and is disposable when the sheet closes.
		c, err := imapLogin(r)
		if err != nil {
			return nil, err
		}
		defer c.Logout()
		reportFolderCounts(r.context(), r.Folders, c.messageCount, report)
		return true, nil
	case "imap", "checkFolders":
		c, e := imapLogin(r)
		if e != nil {
			return nil, e
		}
		defer c.Logout()
		if r.Action == "checkFolders" {
			folders, err := c.folders()
			if err != nil {
				return nil, notice("Вход в IMAP выполнен, но сервер не предоставил список папок. Повторите проверку.")
			}
			sort.Slice(folders, func(i, j int) bool { return folders[i].Remote < folders[j].Remote })
			return folders, nil
		}
		return true, nil
	case "smtp":
		c, e := smtpLogin(r)
		if e != nil {
			return nil, e
		}
		c.Quit()
		return true, nil
	}
	s, e := openStore(r)
	if e != nil {
		return nil, stepError("Открытие локальной базы профиля", 0, e)
	}
	defer s.Close()
	if r.Action == "restore" {
		release, err := s.lockAttachmentFiles(syscall.LOCK_SH)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	switch r.Action {
	case "correspondents":
		return s.correspondents(r.Target)
	case "previewMailing":
		if len(r.Recipients) != 1 {
			return nil, invalidMailing
		}
		return personalize(r.Draft, r.Recipients[0])
	case "createMailing":
		return true, s.createMailing(r)
	case "mailings":
		return s.mailings()
	case "mailingReport":
		return s.mailingReport(r.Name)
	case "removeMailing":
		return true, s.removeMailing(r)
	case "mailingRetry":
		return true, s.retryMailing(r.Name, r.ID)
	case "mailingMessage":
		return s.mailingMessage(r.Name, r.ID)
	case "send", "sendMailing":
		return true, s.send(r, submitSMTP)
	case "pendingSent":
		return s.pendingSent()
	case "resolvePendingSent":
		return true, s.resolvePendingSent(r)
	case "checkPendingSent":
		c, err := imapLogin(r)
		if err != nil {
			return nil, err
		}
		defer c.Logout()
		return s.checkPendingSent(r, c)
	case "mailView":
		page, err := s.page(r)
		if err != nil {
			return nil, err
		}
		counts, err := s.folderCounts()
		return map[string]any{"page": page, "labels": counts["labels"], "counts": counts}, err
	case "locate":
		return s.locate(r)
	case "list":
		return s.page(r)
	case "trashItems":
		return s.trashItems(r)
	case "folderTrashIDs":
		return s.folderTrashIDs(r)
	case "folderTrash":
		return true, s.queueFolderTrash(r)
	case "folderIDs":
		if err := s.excludeDraftCopies(&r); err != nil {
			return nil, err
		}
		where, args := s.pageFilter(r)
		rows, e := s.Query("SELECT m.id"+where, args...)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		ids := []int64{}
		for rows.Next() {
			var id int64
			if e = rows.Scan(&id); e != nil {
				return nil, e
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	case "setImportant":
		ids, err := json.Marshal(r.IDs)
		if err != nil {
			return nil, err
		}
		_, err = s.Exec(`INSERT INTO importance SELECT id,?,1 FROM messages
			WHERE id IN (SELECT value FROM json_each(?))
			ON CONFLICT(message) DO UPDATE SET marked=excluded.marked,dirty=1`, r.Flagged, string(ids))
		return true, err
	case "replaceTags", "renameTag", "deleteTag":
		return true, s.editLabels(r)
	case "related":
		return s.related(r)
	case "draftOriginal":
		return s.draftOriginal(r.ID, r.Name)
	case "selectedLetters", "forwardLetters":
		return s.selectedLetters(r.IDs, r.Action == "forwardLetters")
	case "addresses":
		ids, err := json.Marshal(r.IDs)
		if err != nil {
			return nil, err
		}
		rows, err := s.Query(`SELECT DISTINCT json_extract(m.content,'$.Address') AS address
		  FROM json_each(?) j JOIN messages m ON m.id=j.value JOIN folders f USING(remote)
		  WHERE address<>'' AND (?<>'Корзина' OR coalesce(m.local_override,f.local)<>'Спам')
		  ORDER BY address`, string(ids), r.Target)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		addresses := []string{}
		for rows.Next() {
			var address string
			if err := rows.Scan(&address); err != nil {
				return nil, err
			}
			addresses = append(addresses, address)
		}
		return addresses, rows.Err()
	case "folderEditStarted":
		var exists bool
		e := s.QueryRow("SELECT EXISTS(SELECT 1 FROM folder_retire_jobs WHERE job=?)", r.Name).Scan(&exists)
		return exists, e
	case "offlinePaths":
		return s.offlinePaths()
	case "folderState":
		folders, err := s.folders()
		if err != nil {
			return nil, err
		}
		paths, err := s.offlinePaths()
		if err != nil {
			return nil, err
		}
		var importing, cleanup bool
		if err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM initial_import), EXISTS(SELECT 1 FROM discarded_files)").Scan(&importing, &cleanup); err != nil {
			return nil, err
		}
		return map[string]any{"folders": folders, "offlinePaths": paths, "importing": importing, "cleanup": cleanup}, nil
	case "cleanDiscardedFiles":
		return true, s.cleanDiscardedFiles(r)
	case "folderCounts":
		return s.folderCounts()
	case "counts":
		return s.unreadCounts()
	case "batchSeen", "batchMove", "folderSeen":
		return true, s.mutateSelection(r)
	case "open":
		if e = s.markOpened(r.ID); e != nil {
			return nil, e
		}
		return s.readThread(r.ID, r.CompactThread)
	case "readMessage":
		return s.readMessage(r.ID)
	case "editDraft":
		return s.editDraft(r.ID)
	case "threadOutline":
		return s.threadOutline(r)
	case "read":
		return s.read(r.ID)
	case "folders":
		return s.folders()
	case "folderSettings":
		return s.folderSettings()
	case "labelCounts":
		return s.labelCounts()
	case "tags":
		rows, e := s.Query("SELECT DISTINCT name FROM tags ORDER BY name")
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		list := []string{}
		for rows.Next() {
			var n string
			if e = rows.Scan(&n); e != nil {
				return nil, e
			}
			list = append(list, n)
		}
		return list, rows.Err()
	case "label":
		if strings.TrimSpace(r.Tag) == "" {
			return nil, notice("Введите название метки.")
		}
		_, e = s.Exec("INSERT OR IGNORE INTO tags VALUES(?,?)", r.ID, r.Tag)
		return true, e
	case "unlabel":
		_, e = s.Exec("DELETE FROM tags WHERE message=? AND name=?", r.ID, r.Tag)
		return true, e
	}
	if r.Action == "pushSeen" {
		c, err := imapLogin(r)
		if err != nil {
			return false, err
		}
		defer c.Logout()
		return true, s.flushSeen(c)
	}
	if r.Action == "restore" {
		return s.restore(r)
	}
	unlock, e := lock(r)
	if e != nil {
		return nil, e
	}
	defer unlock()
	switch r.Action {
	case "retireDrafts":
		return true, s.retireDrafts(r.Paths)
	case "confirm":
		return true, s.saveCatalog(r.Folders, true, r.Initial, r.KeepFolders, r.DiscardFolders)
	case "removeLocalFolders":
		return true, s.finishFolders(r, false)
	case "applyMoveRules":
		return s.stageRules(r)
	case "apply":
		return true, s.applyRules(r)
	}
	login := func() (*mailbox, error) { return imapLogin(r) }
	attempts := 0
	if r.Action == "sync" {
		if r.MeasureSync {
			r.timings = newSyncTimings()
			defer func() {
				if len(r.timings.rows) > 0 {
					report(progress{Timings: r.timings.rows})
				}
			}()
		}
		// Number the connection attempts within this worker, including reconnects.
		defer func() {
			if returnedErr != nil && attempts > 1 {
				d := detailFor(returnedErr)
				d.Attempt = attempts
				returnedErr = diagnosticError{returnedErr, d}
			}
		}()
		publish := report
		report = func(p progress) {
			if p.Diagnostic != nil {
				p.Diagnostic.Attempt = attempts
			}
			publish(p)
		}
		login = func() (*mailbox, error) {
			attempt := r
			return syncLogin(func() (*mailbox, error) {
				if err := r.context().Err(); err != nil {
					return nil, err
				}
				attempts++
				attempt.loginAttempt++
				return imapLogin(attempt)
			}, report, func(d time.Duration) {
				started := time.Now()
				waitForRetry(r.context(), d)
				r.timings.add("RETRY_WAIT", "", started)
			})
		}
	}
	if r.Action == "purge" {
		login = func() (*mailbox, error) {
			return purgeLogin(r, imapLogin, report, time.Sleep)
		}
	}
	c, e := login()
	if e != nil {
		return nil, e
	}
	if r.Action == "sync" || r.Action == "purge" {
		defer c.finishSync()
	} else {
		defer c.Logout()
	}
	if e = s.reconcileFolderChange(c); e != nil {
		return nil, stepError("Проверка операций с папками", 0, e)
	}
	switch r.Action {
	case "syncDraftRetirements":
		return true, s.syncDraftRetirements(r.Paths, c)
	case "syncDrafts":
		list, e := s.folders()
		if e != nil {
			return nil, e
		}
		return true, s.syncDrafts(r.DraftOwner, list, c)
	case "sync":
		c.reconnect = login
		err := s.synchronize(r, c, report)
		if stopped := r.context().Err(); stopped != nil {
			return nil, stopped
		}
		disconnected := false
		select {
		case <-c.LoggedOut():
			disconnected = true
		default:
		}
		var step operationError
		fetchFailed := errors.As(err, &step) && step.step == "IMAP FETCH"
		var cleanupFailure cleanupError
		if err != nil && !errors.As(err, &cleanupFailure) && !fetchFailed && !c.retriedSnapshot && (transient(err) || disconnected) {
			d := detailFor(err)
			report(progress{Diagnostic: &d})
			second, loginErr := login()
			if loginErr != nil {
				return nil, loginErr
			}
			second.reconnect = c.reconnect
			second.retriedSnapshot = true
			defer second.finishSync()
			err = s.synchronize(r, second, report)
		}
		if errors.As(err, &step) && step.step == "IMAP FETCH" && transient(step.cause) {
			return nil, diagnosticError{notice(step.Error() + ". Загруженные письма сохранены. Загрузка продолжится при следующей проверке."), detailFor(err)}
		}
		return true, err
	case "discover":
		list, e := c.folders()
		if e != nil {
			return nil, e
		}
		old, e := s.folders()
		if e != nil {
			return nil, e
		}
		byName := map[string]folder{}
		for _, f := range old {
			byName[f.Remote] = f
		}
		for i, f := range list {
			if saved, ok := byName[f.Remote]; ok {
				list[i].Local = saved.Local
				list[i].Selected = saved.Selected && f.Selectable
			} else if len(old) > 0 {
				list[i].Selected = false
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Remote < list[j].Remote })
		return list, nil
	case "purge":
		return true, s.purge(r, c, report)
	case "removeFolders":
		return true, s.retireFolders(r, c)
	case "newFolder", "renameFolder", "reparentFolder":
		return true, s.changeFolder(r, c)
	}
	return nil, notice("Неизвестная операция.")
}
