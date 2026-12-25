package bridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const composeFrom = "me@example.test"

func uploadPart(t *testing.T, m *Mailbox, name string, src []byte) draftPart {
	t.Helper()
	u, err := m.BeginUpload(name)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	for chunk := range slices.Chunk(src, maxAttachmentChunk) {
		if err := u.WriteChunk(chunk); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := u.Finish()
	if err != nil {
		t.Fatal(err)
	}
	var p draftPart
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	checkError(t, u.WriteChunk(src), "attachment")
	return p
}

func TestUploadParts(t *testing.T) {
	m := account(t, t.TempDir())
	data := bytes.Repeat([]byte("test"), 131072)
	p := uploadPart(t, m, "../../file\\тест\u202e.txt", data)
	if p.Name != "тест.txt" || p.Token != fmt.Sprintf("%x", sha256.Sum256(data)) || p.Size != int64(len(data)) {
		t.Fatal("invalid outgoing file metadata")
	}
	if p != uploadPart(t, m, p.Name, data) {
		t.Fatal("repeat upload changed content")
	}
	path, err := m.draftPath(p.Token)
	if err != nil || path != testProfile+"/"+p.Token {
		t.Fatalf("wrong profile path: %s %v", path, err)
	}
	full := filepath.Join(m.root, path)
	if info, err := os.Stat(full); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("attachment permissions")
	}
	if _, err := m.draftPath("../" + p.Token); err == nil {
		t.Fatal("accepted traversal")
	}
	if err := m.verifyDraftParts([]draftPart{p}); err != nil {
		t.Fatal(err)
	}
	checkError(t, m.verifyDraftParts([]draftPart{p, p}), "duplicate")
	checkError(t, m.verifyDraftParts([]draftPart{p, {Token: "other", Size: composeLimit}}), "too_large")
	if err := os.WriteFile(full, make([]byte, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	checkError(t, m.verifyDraftParts([]draftPart{p}), "attachment")
	if err := os.Rename(full, full+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(full+".bak", full); err != nil {
		t.Fatal(err)
	}
	if _, err := m.draftSize(p.Token); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestUploadAbort(t *testing.T) {
	m := account(t, t.TempDir())
	for _, oversize := range []bool{false, true} {
		u, err := m.BeginUpload("x.txt")
		if err != nil {
			t.Fatal(err)
		}
		if oversize {
			checkError(t, u.WriteChunk(make([]byte, maxAttachmentChunk+1)), "too_large")
		}
		u.Close()
		u.Close()
		if _, err := u.Finish(); err == nil {
			t.Fatal("unfinished file accepted")
		}
	}
	files, err := os.ReadDir(filepath.Join(m.root, testProfile))
	if err != nil || len(files) != 0 {
		t.Fatal("leaked partial upload")
	}
}

func TestForwardRepeatedBytes(t *testing.T) {
	m, _ := storedCard(t, "")
	p := uploadPart(t, m, "first.txt", []byte("same"))
	files := []storedPart{{Name: p.Name, Key: p.Token}, {Name: "second.txt", Key: p.Token}}
	parts, err := m.copyDraftParts(readerID, files)
	if err != nil || len(parts) != 2 || parts[0].Token == parts[1].Token {
		t.Fatal("distinct MIME parts lost", err)
	}
	d := composeForTest(t, m, "new")
	d.Files = parts
	d = saveOutgoing(t, m, d)
	reopened, err := m.loadDraft(d.Key)
	if err != nil || !slices.Equal(reopened.Files, d.Files) {
		t.Fatal("saved duplicate missing", err)
	}
	wire, err := m.wireDraft(reopened)
	if err != nil || len(wire.Paths) != 2 || wire.Filenames[wire.Paths[1]] != "second.txt" {
		t.Fatal("filenames merged", err)
	}
	if _, err := m.draftPath(p.Token + ".1/../etc"); err == nil {
		t.Fatal("invalid copy token")
	}
	if err := os.WriteFile(filepath.Join(m.root, wire.Paths[1]), []byte("evil"), 0600); err != nil {
		t.Fatal(err)
	}
	checkError(t, m.verifyDraftParts(parts), "attachment")
}

func composeForTest(t *testing.T, m *Mailbox, mode string) mobileDraft {
	t.Helper()
	raw, err := m.ComposeMessage(mode, readerID, composeFrom)
	if err != nil {
		t.Fatal(err)
	}
	var d mobileDraft
	if err := json.Unmarshal(raw, &d); err != nil || !accountID.MatchString(d.Key) || d.From != composeFrom || d.Revision != "" {
		t.Fatalf("invalid composer response: %v", err)
	}
	return d
}

func TestComposeMessage(t *testing.T) {
	m, db := storedCard(t, "")
	p := uploadPart(t, m, "данные.pdf", []byte("test"))
	source := map[string]any{
		"Subject": "Встреча", "Address": "alice@example.test", "Sender": "Алиса",
		"To": "Me <ME@example.test>, Bob <bob@example.test>", "CC": "carol@example.test, Alice@EXAMPLE.test, bob@example.test",
		"Refs": []string{"<old@example.test>"}, "MessageID": "<reply@example.test>", "Body": "Первая\nВторая",
		"Files": []storedPart{{Name: p.Name, Key: p.Token}},
	}
	update := func() {
		raw, _ := json.Marshal(source)
		if _, err := db.Exec("UPDATE messages SET content=? WHERE id=?", string(raw), readerID); err != nil {
			t.Fatal(err)
		}
	}
	update()
	newDraft := composeForTest(t, m, "new")
	if newDraft.To != "" || newDraft.Body != "" || newDraft.Subject != "" || len(newDraft.Files) > 0 {
		t.Fatal("new message prefilled from unrelated source")
	}
	reply := composeForTest(t, m, "reply")
	if reply.To != "alice@example.test" || reply.CC != "" || reply.Subject != "Re: Встреча" || reply.Key == newDraft.Key ||
		reply.Parent != "<reply@example.test>" || !slices.Equal(reply.Refs, []string{"<old@example.test>"}) || len(reply.Files) != 0 || !strings.Contains(reply.Body, "> Первая\n> Вторая") {
		t.Fatalf("wrong reply: %+v", reply)
	}
	for _, mode := range []string{"reply", "forward"} {
		raw, err := m.ComposeLocalizedMessage(mode, readerID, composeFrom, "en")
		var english mobileDraft
		if err != nil || json.Unmarshal(raw, &english) != nil || !strings.Contains(english.Body, "Первая") ||
			mode == "reply" && !strings.Contains(english.Body, " wrote:") ||
			mode == "forward" && !strings.Contains(english.Body, "Forwarded message") {
			t.Errorf("incorrect English attribution for %s: %s %v", mode, english.Body, err)
		}
	}
	all := composeForTest(t, m, "replyAll")
	if all.To != "alice@example.test, bob@example.test" || all.CC != "carol@example.test" {
		t.Fatalf("wrong participants: %q %q", all.To, all.CC)
	}
	fw := composeForTest(t, m, "forward")
	if fw.To != "" || fw.CC != "" || fw.Parent != "" || len(fw.Refs) != 0 || fw.Subject != "Fwd: Встреча" || !slices.Equal(fw.Files, []draftPart{p}) || !strings.Contains(fw.Body, "Первая\nВторая") {
		t.Fatalf("wrong forward: %+v", fw)
	}
	if flags, err := m.currentFlags(readerID); err != nil || flags.Seen {
		t.Fatal("composer modified source")
	}
	source["Subject"], source["Address"] = "RE: Встреча", composeFrom
	update()
	if d := composeForTest(t, m, "reply"); d.To != "bob@example.test" || d.Subject != "RE: Встреча" {
		t.Fatal("incorrect self reply")
	}
	source["NeedsDownload"] = true
	update()
	_, err := m.ComposeMessage("forward", readerID, composeFrom)
	checkError(t, err, "headers_only")
	_, err = m.ComposeMessage("reply", 1, composeFrom)
	checkError(t, err, "stale")
	_, err = m.ComposeMessage("new", 0, composeFrom+"\r\nCC: hidden@example.test")
	checkError(t, err, "invalid")
	_, err = m.ComposeMessage("bad-mode", readerID, composeFrom)
	checkError(t, err, "invalid")
}

func saveOutgoing(t *testing.T, m *Mailbox, d mobileDraft) mobileDraft {
	t.Helper()
	raw, _ := json.Marshal(d)
	rev, err := m.SaveDraft(raw)
	if err != nil || rev == "" {
		t.Fatalf("save outgoing: %v", err)
	}
	d.Revision = rev
	return d
}

func configureSent(t *testing.T, m *Mailbox, remote string) {
	t.Helper()
	raw, _ := json.Marshal([]folder{{"INBOX", "Входящие", "/", true, true}, {remote, "Отправленные", "/", true, true}})
	if err := m.ConfigureFolders(raw); err != nil {
		t.Fatal(err)
	}
}

func TestSendDraftGuards(t *testing.T) {
	m := account(t, t.TempDir())
	checkError(t, CheckSMTP("smtp://invalid", 465, "u", "p"), "invalid")
	require := func(d mobileDraft, code string) {
		t.Helper()
		checkError(t, m.SendDraft(d.Key, d.Revision, "127.0.0.1", 465, "u", "p", "127.0.0.1", 993), code)
	}
	d := composeForTest(t, m, "new")
	require(d, "stale")
	d = saveOutgoing(t, m, d)
	require(d, "recipients")
	d.To = "bad"
	old := d
	d = saveOutgoing(t, m, d)
	require(old, "stale")
	require(d, "subject")
	d.Subject = "Проверка"
	d = saveOutgoing(t, m, d)
	require(d, "sent_folder")
	configureSent(t, m, "INBOX/Outbox")
	require(d, "sent_folder")
	configureSent(t, m, "Sent")
	require(d, "recipients")
	raw, err := m.PendingSubmissions()
	if err != nil || string(raw) != "[]" {
		t.Fatal("invalid draft was queued")
	}
	checkError(t, m.ResolveSubmission("missing", true), "stale")
	_, err = m.CheckSubmission("missing", "127.0.0.1", 993, "u", "p")
	checkError(t, err, "stale")
}
