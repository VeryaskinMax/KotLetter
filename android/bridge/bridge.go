// Package bridge exposes the Android inbox and a separate offline demo.
// Keep mobile bindings and their dependencies outside the desktop module.
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"

	"kotletter/transport/mailcore"
)

// Mailbox holds no open database handles. Each command owns its connection.
type Mailbox struct {
	liveSignal chan struct{}
	root       string
	mu         sync.Mutex
	cancel     context.CancelFunc
	stats      syncProgress
}

const pageSize = 100
const extendedSize = 2 * pageSize

func (m *Mailbox) demo() bool { return filepath.Base(m.root) == demoProfile }

// OpenDemo accepts the app's private files directory, never a mailbox path.
func OpenDemo(filesDir string) (*Mailbox, error) {
	root := filepath.Join(filesDir, demoProfile)
	if err := seedDemo(root); err != nil {
		return nil, err
	}
	return &Mailbox{root: root}, nil
}

// Inbox returns mailView's page and counters in the same snapshot as on Mac.
func (m *Mailbox) Inbox(query string, unreadOnly, importantOnly bool) ([]byte, error) {
	return m.InboxPage(query, unreadOnly, importantOnly, 1)
}

// InboxPage is one-based. The total in the response counts all local matches,
// including those outside the current 200-message page.
func (m *Mailbox) InboxPage(query string, unreadOnly, importantOnly bool, page int) ([]byte, error) {
	size := extendedSize
	if m.demo() {
		size = pageSize
	}
	if page < 1 || page > math.MaxInt/size {
		return nil, errors.New("invalid")
	}
	return execute(m.root, map[string]any{
		"action": "mailView", "folder": "Входящие", "page": page, "size": size,
		"query": strings.TrimSpace(query), "unreadOnly": unreadOnly, "importantOnly": importantOnly,
	})
}

// OpenMessage returns just the requested card. Opening a real message here
// does not enqueue flag updates. The caller explicitly controls SetSeen.
func (m *Mailbox) OpenMessage(id int64) ([]byte, error) {
	action := "readMessage"
	if m.demo() {
		action = "open"
	}
	raw, err := execute(m.root, map[string]any{"action": action, "id": id})
	if err != nil {
		return nil, err
	}
	return m.readerResult(id, raw)
}

func execute(root string, fields map[string]any) ([]byte, error) {
	return executeContext(context.Background(), root, fields, nil)
}

// Keep just the terminal line of the core's JSON stream, even when writes
// split a line or contain multiple progress and diagnostic events.
type lastLine []byte

func (line *lastLine) Write(data []byte) (int, error) {
	return line.write(data, nil)
}

func (line *lastLine) write(data []byte, onLine func([]byte)) (int, error) {
	n := len(data)
	for len(data) > 0 {
		if len(*line) > 0 && (*line)[len(*line)-1] == '\n' {
			*line = (*line)[:0]
		}
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			*line = append(*line, data...)
			break
		}
		*line = append(*line, data[:end+1]...)
		if onLine != nil {
			onLine(*line)
		}
		data = data[end+1:]
	}
	return n, nil
}

type commandOutput struct {
	lastLine
	onLine func([]byte)
}

func (out *commandOutput) Write(data []byte) (int, error) {
	return out.lastLine.write(data, out.onLine)
}

func executeContext(ctx context.Context, root string, fields map[string]any, onLine func([]byte)) ([]byte, error) {
	fields["root"], fields["attachments"], fields["profile"] = root, root, filepath.Base(root)
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	output := commandOutput{onLine: onLine}
	cmd := mailcore.ReadCommand(bytes.NewReader(payload))
	clear(payload)
	// Only commands that can publish MIME files or update attachment
	// references participate. Reading the inbox must not trigger a GC scan.
	switch fields["action"] {
	case "sync", "syncDrafts", "syncDraftRetirements", "removeFolders", "send", "restore", "resolvePendingSent", "cleanDiscardedFiles":
		box := &Mailbox{root: root}
		box.startParts(false)
		defer box.endParts(false)
	}
	if err := cmd.Execute(ctx, &output); err != nil {
		return nil, err
	}
	return output.result()
}

// Keep results raw to avoid a float64 round trip for 64-bit message IDs.
func (line lastLine) result() ([]byte, error) {
	var envelope struct {
		Result     json.RawMessage
		Error      string
		Diagnostic *struct{ Stage, Command, Reason string }
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return nil, errors.New("sync")
	}
	if envelope.Error != "" {
		if d := envelope.Diagnostic; d != nil {
			return nil, syncError(d.Stage, d.Command, d.Reason)
		}
		// restore only exposes a public notice. An exact size refusal is the
		// sole error on which we can safely continue with another message.
		switch envelope.Error {
		case "Сервер отклонил аутентификацию. Проверьте логин, пароль приложения и доступность парольного входа.":
			return nil, errors.New("authentication")
		case "Соединение с почтовым сервером прервалось при подключении или входе.":
			return nil, errors.New("network")
		case "Не удалось установить защищённое соединение. Проверьте сервер, порт, режим TLS и сертификат.":
			return nil, errors.New("tls")
		case "Вход в IMAP выполнен, но сервер не предоставил список папок. Повторите проверку.":
			return nil, errors.New("folders")
		case "Письмо больше 128 МиБ. Откройте его на сайте почтового сервиса.":
			return nil, errOversize
		case "Сервер не подтвердил отправку. Перед повтором проверьте доставку.",
			"SMTP принял письмо. Локальная запись не завершена. Повторная отправка может создать копию.",
			"Отправка этого черновика не подтверждена. Проверьте результат под названием профиля.":
			return nil, errors.New("uncertain")
		case "Сервер отклонил письмо. Черновик сохранён.":
			return nil, errors.New("smtp")
		case "Проверьте адреса получателей.":
			return nil, errors.New("recipients")
		case "Проверьте тему письма.":
			return nil, errors.New("subject")
		case "Проверьте адрес отправителя.":
			return nil, errors.New("invalid")
		case "Не удалось прочитать вложение.":
			return nil, errAttachment
		case "В настройках профиля свяжите «Корзину» ровно с одной серверной папкой.":
			return nil, errors.New("move_target")
		case "Состав писем изменился. Проверьте папку и повторите перемещение.":
			return nil, errors.New("stale")
		case "Сначала синхронизируйте изменения отметок писем в этой папке.":
			return nil, errors.New("flags_pending")
		case "Результат отправки уже изменился. Проверьте список писем.":
			return nil, errors.New("stale")
		case "Дождитесь завершения работы с письмом и повторите проверку.":
			return nil, errors.New("busy")
		case "Для проверки выберите одну серверную папку «Отправленные» в настройках профиля.":
			return nil, errors.New("sent_folder")
		}
		return nil, errors.New("storage")
	}
	if envelope.Result == nil {
		return nil, errors.New("sync")
	}
	return envelope.Result, nil
}
