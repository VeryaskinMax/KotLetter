package mailcore

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

var messageIDs = regexp.MustCompile(`<[^<>[:space:]]+>`)

func plainHTML(src string) string {
	t := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	skip := ""
	for {
		kind := t.Next()
		switch kind {
		case html.ErrorToken:
			return strings.TrimSpace(b.String())
		case html.StartTagToken, html.EndTagToken:
			tag, _ := t.TagName()
			name := string(tag)
			if name == "script" || name == "style" {
				if kind == html.StartTagToken {
					skip = name
				} else if skip == name {
					skip = ""
				}
			}
			if skip == "" && (name == "p" || name == "br" || name == "div" || name == "li") {
				b.WriteByte('\n')
			}
		case html.TextToken:
			if skip == "" {
				b.Write(t.Text())
			}
		}
	}
}
func saveFile(dir *os.Root, name string, src io.Reader) (file, error) {
	f, tmp, err := temporaryAttachment(dir, ".part-")
	if err != nil {
		return file{}, err
	}
	defer dir.Remove(tmp)
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), src)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return file{}, err
	}
	key := hex.EncodeToString(h.Sum(nil))
	err = dir.Rename(tmp, key)
	return file{Name: filepath.Base(name), Key: key}, err
}
func parse(src io.Reader, date int64, dir *os.Root) (letter, error) {
	if file, ok := src.(*os.File); ok {
		info, err := file.Stat()
		if err != nil {
			return letter{}, err
		}
		if info.Size() > downloadBytes {
			return letter{}, tooLarge
		}
		return parseComplete(io.NewSectionReader(file, 0, info.Size()), io.NewSectionReader(file, 0, info.Size()), date, dir)
	}
	// Retain the source of a malformed message so one bad MIME part cannot stop the folder.
	var original io.Reader
	switch source := src.(type) {
	case *bytes.Reader:
		if source.Len() > automaticBytes {
			return headerOnly(source, date)
		}
		// Keep an independent cursor for a possible fallback attachment.
		backup := *source
		original = &backup
	case *bytes.Buffer:
		if source.Len() > automaticBytes {
			return headerOnly(source, date)
		}
		original = bytes.NewReader(source.Bytes())
		src = bytes.NewReader(source.Bytes())
	default:
		raw, err := io.ReadAll(io.LimitReader(src, automaticBytes+1))
		if err != nil {
			return letter{}, err
		}
		if len(raw) > automaticBytes {
			return headerOnly(bytes.NewReader(raw), date)
		}
		src, original = bytes.NewReader(raw), bytes.NewReader(raw)
	}
	return parseComplete(src, original, date, dir)
}

func parseComplete(src, original io.Reader, date int64, dir *os.Root) (letter, error) {
	if dir == nil {
		return letter{}, attachmentUnavailable
	}
	m, err := parseMIME(src, date, dir)
	if err != nil {
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			return m, err
		}
		attachment, e := saveFile(dir, "Оригинал.eml", original)
		if e != nil {
			return m, e
		}
		m.Files = append(m.Files, attachment)
		var corrupt base64.CorruptInputError
		m.Warning = "Некорректная структура MIME"
		if errors.Is(err, contentLimit) {
			m.Warning = string(contentLimit)
		}
		if errors.As(err, &corrupt) {
			m.Warning = "Повреждённая кодировка Base64"
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			m.Warning = "Неполная MIME-часть"
		}
		if m.Body == "" {
			m.Body = m.Warning + ". Исходное письмо доступно во вложении."
		}
	}
	if m.HTML != "" {
		m.HTML, m.ExternalImages = displayHTML(m.HTML, m.Files, m.ContentBase)
	}
	return m, nil
}
func parseMIME(src io.Reader, date int64, dir *os.Root) (letter, error) {
	m := letter{Version: 2, Date: date, Refs: []string{}, Files: []file{}, Tags: []string{}, Count: 1}
	rd, err := mail.CreateReader(src)
	if rd == nil || (err != nil && !message.IsUnknownCharset(err)) {
		return m, notice("Не удалось разобрать формат письма.")
	}
	defer rd.Close()
	h := rd.Header
	m.Subject, _ = h.Subject()
	m.MessageID = messageIDs.FindString(h.Get("Message-ID"))
	m.ParentID = messageIDs.FindString(h.Get("In-Reply-To"))
	m.Refs = append(m.Refs, messageIDs.FindAllString(h.Get("References")+" "+h.Get("In-Reply-To"), -1)...)
	if addrs, _ := h.AddressList("From"); len(addrs) > 0 {
		m.Address = addrs[0].Address
		m.Sender = addrs[0].Name
	}
	if m.Sender == "" {
		m.Sender = m.Address
	}
	m.To, _ = h.Text("To")
	m.CC, _ = h.Text("Cc")
	if m.Date <= 0 {
		if d, e := h.Date(); e == nil {
			m.Date = d.Unix()
		}
	}
	if dir == nil {
		return m, nil
	} // Header-only view of an incomplete message.
	var plain, alternative []string
	remaining := int64(textBytes)
	for count := 0; ; count++ {
		part, e := rd.NextPart()
		if e == io.EOF {
			break
		}
		if part == nil || (e != nil && !message.IsUnknownCharset(e)) {
			return m, notice("Не удалось прочитать содержимое письма.")
		}
		if count >= maxParts {
			return m, contentLimit
		}
		name := ""
		switch header := part.Header.(type) {
		case *mail.AttachmentHeader:
			name, _ = header.Filename()
		case *mail.InlineHeader:
			kind, params, _ := header.ContentType()
			_, disp, _ := header.ContentDisposition()
			name = disp["filename"]
			if name == "" {
				name = params["name"]
			}
			if name == "" && (kind == "text/plain" || kind == "text/html") {
				data, e := io.ReadAll(io.LimitReader(part.Body, remaining+1))
				remaining -= int64(len(data))
				if remaining < 0 {
					return m, contentLimit
				}
				if e != nil {
					return m, e
				}
				if kind == "text/plain" {
					plain = append(plain, string(data))
				} else {
					alternative = append(alternative, string(data))
					m.ContentBase = part.Header.Get("Content-Base")
					if m.ContentBase == "" {
						m.ContentBase = part.Header.Get("Content-Location")
					}
					if m.ContentBase == "" {
						m.ContentBase = h.Get("Content-Base")
					}
				}
				continue
			}
		}
		if name == "" {
			name = "Вложение"
		}
		attachment, e := saveFile(dir, name, part.Body)
		if e != nil {
			return m, e
		}
		attachment.CID = strings.Trim(strings.TrimSpace(part.Header.Get("Content-ID")), "<>")
		attachment.Location = strings.TrimSpace(part.Header.Get("Content-Location"))
		switch h := part.Header.(type) {
		case *mail.AttachmentHeader:
			attachment.Media, _, _ = h.ContentType()
		case *mail.InlineHeader:
			attachment.Media, _, _ = h.ContentType()
		}
		m.Files = append(m.Files, attachment)
	}
	m.HTML = strings.Join(alternative, "\n")
	if len(plain) == 0 {
		plain = []string{plainHTML(m.HTML)}
	}
	m.Body = strings.Join(plain, "\n")
	return m, nil
}

type embeddedImage struct {
	id, media, name string
	data            []byte
}

// The draft stays self-contained for offline editing. On the wire HTML references
// related MIME parts, so the recipient does not need data-URL support.
func embeddedImages(markup string) (string, []embeddedImage, error) {
	if !strings.Contains(markup, "data:image/") {
		return markup, nil, nil
	}
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return "", nil, err
	}
	var images []embeddedImage
	seen := map[string]bool{}
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode || node.Data != "img" {
			continue
		}
		name := ""
		for _, attr := range node.Attr {
			if attr.Key == "alt" {
				name = filepath.Base(attr.Val)
			}
		}
		for i, a := range node.Attr {
			if a.Key != "src" || !strings.HasPrefix(a.Val, "data:image/") {
				continue
			}
			prefix, encoded, ok := strings.Cut(a.Val, ",")
			if !ok || !strings.HasSuffix(prefix, ";base64") {
				return "", nil, notice("Не удалось прочитать изображение в письме.")
			}
			media := strings.TrimSuffix(strings.TrimPrefix(prefix, "data:"), ";base64")
			switch media {
			case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
			default:
				return "", nil, notice("Неподдерживаемый тип изображения.")
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(data) == 0 {
				return "", nil, notice("Не удалось прочитать изображение в письме.")
			}
			digest := sha256.Sum256(data)
			id := hex.EncodeToString(digest[:]) + "@kotletter"
			node.Attr[i].Val = "cid:" + id
			if !seen[id] {
				if name == "" {
					name = "image." + strings.TrimPrefix(media, "image/")
				}
				images = append(images, embeddedImage{id, media, name, data})
				seen[id] = true
			}
		}
	}
	var buf strings.Builder
	if err = html.Render(&buf, doc); err != nil {
		return "", nil, err
	}
	return buf.String(), images, nil
}

func bodyPart(parent *message.Writer, media, encoding string, params map[string]string) (*message.Writer, error) {
	var header message.Header
	header.SetContentType(media, params)
	if encoding != "" {
		header.Set("Content-Transfer-Encoding", encoding)
	}
	return parent.CreatePart(header)
}

func writeBody(w *message.Writer, d draft) error {
	markup, images, err := embeddedImages(d.HTML)
	if err != nil {
		return err
	}
	alternative, err := bodyPart(w, "multipart/alternative", "", nil)
	if err != nil {
		return err
	}
	for _, text := range []struct{ media, data string }{{"text/plain", d.Body}, {"text/html", markup}} {
		if text.media == "text/html" && text.data == "" {
			continue
		}
		parent := alternative
		if text.media == "text/html" && len(images) > 0 {
			parent, err = bodyPart(alternative, "multipart/related", "", map[string]string{"type": "text/html"})
			if err != nil {
				return err
			}
		}
		part, err := bodyPart(parent, text.media, "quoted-printable", map[string]string{"charset": "utf-8"})
		if err != nil {
			return err
		}
		if _, err = io.WriteString(part, text.data); err != nil {
			return err
		}
		if err = part.Close(); err != nil {
			return err
		}
		if parent == alternative {
			continue
		}
		for _, image := range images {
			var h message.Header
			h.SetContentType(image.media, nil)
			h.SetContentDisposition("inline", map[string]string{"filename": image.name})
			h.Set("Content-ID", "<"+image.id+">")
			h.Set("Content-Transfer-Encoding", "base64")
			pic, err := parent.CreatePart(h)
			if err != nil {
				return err
			}
			if _, err = pic.Write(image.data); err != nil {
				return err
			}
			if err = pic.Close(); err != nil {
				return err
			}
		}
		if err = parent.Close(); err != nil {
			return err
		}
	}
	return alternative.Close()
}

func outgoing(d draft) ([]byte, []string, error) {
	return buildOutgoing(d, func(path string) (io.ReadCloser, error) { return os.Open(path) })
}

func buildOutgoing(d draft, open func(string) (io.ReadCloser, error)) ([]byte, []string, error) {
	return buildMessage(d, open, "")
}

// Only an IMAP draft may be incomplete. Never relax SMTP validation.
func buildMessage(d draft, open func(string) (io.ReadCloser, error), draftMID string) ([]byte, []string, error) {
	if d.Mailing != nil {
		return nil, nil, notice("Подтвердите индивидуальную отправку через предпросмотр рассылки.")
	}
	var buf bytes.Buffer
	var h mail.Header
	from, err := mail.ParseAddress(d.From)
	if err != nil {
		return nil, nil, notice("Проверьте адрес отправителя.")
	}
	h.SetAddressList("From", []*mail.Address{from})
	h.SetDate(time.Now())
	if draftMID != "" {
		h.Set("Message-ID", draftMID)
	} else if err = h.GenerateMessageID(); err != nil {
		return nil, nil, err
	}
	if strings.ContainsAny(d.Subject, "\r\n") || (draftMID == "" && strings.TrimSpace(d.Subject) == "") {
		return nil, nil, notice("Проверьте тему письма.")
	}
	h.SetSubject(d.Subject)
	var recipients []string
	for _, field := range []struct{ k, v string }{{"To", d.To}, {"Cc", d.CC}} {
		if (field.k == "Cc" || draftMID != "") && strings.TrimSpace(field.v) == "" {
			continue
		}
		addresses, e := mail.ParseAddressList(strings.ReplaceAll(field.v, ";", ","))
		if e != nil || len(addresses) == 0 {
			if draftMID != "" && !strings.ContainsAny(field.v, "\r\n\x00") {
				h.SetText(field.k, field.v)
				continue
			}
			return nil, nil, notice("Проверьте адреса получателей.")
		}
		h.SetAddressList(field.k, addresses)
		for _, a := range addresses {
			recipients = append(recipients, a.Address)
		}
	}
	if d.Parent != "" && messageIDs.FindString(d.Parent) == d.Parent {
		h.Set("In-Reply-To", d.Parent)
		refs := messageIDs.FindAllString(strings.Join(d.Refs, " ")+" "+d.Parent, -1)
		h.Set("References", strings.Join(refs, " "))
	}
	h.SetContentType("multipart/mixed", nil)
	w, err := message.CreateWriter(&buf, h.Header)
	if err != nil {
		return nil, nil, err
	}
	if err = writeBody(w, d); err != nil {
		return nil, nil, err
	}
	for _, path := range d.Paths {
		f, e := open(path)
		if e != nil {
			return nil, nil, notice("Не удалось прочитать вложение.")
		}
		var a mail.AttachmentHeader
		a.SetContentType("application/octet-stream", nil)
		name := d.Filenames[path]
		if name == "" {
			name = path
		}
		a.SetFilename(filepath.Base(name))
		a.SetContentDisposition("attachment", map[string]string{"filename": filepath.Base(name)})
		a.Set("Content-Transfer-Encoding", "base64")
		p, e := w.CreatePart(a.Header)
		if e == nil {
			_, e = io.Copy(p, f)
			if e == nil {
				e = p.Close()
			}
		}
		f.Close()
		if e != nil {
			return nil, nil, e
		}
	}
	if err = w.Close(); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), recipients, nil
}
func submitSMTP(r request, data []byte, to []string) error {
	c, err := smtpLogin(r)
	if err != nil {
		return err
	}
	defer c.Close()
	return deliverSMTP(c, r.Draft.From, data, to)
}

func deliverSMTP(c *smtp.Client, from string, data []byte, to []string) error {
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, a := range to {
		if err := c.Rcpt(a); err != nil {
			// Only a permanent refusal at RCPT is specific to this recipient.
			// A temporary failure or rejection of DATA should pause a mailing.
			var reply *textproto.Error
			if errors.As(err, &reply) && (reply.Code == 550 || reply.Code == 551 || reply.Code == 553) {
				return recipientRefusal(reply.Code)
			}
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(data); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		// A negative final reply explicitly rejects the message. An interrupted
		// connection leaves its fate unknown even if the body was transmitted.
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code >= 400 && reply.Code < 600 {
			return notice("Сервер отклонил письмо. Черновик сохранён.")
		}
		return unconfirmedSMTP
	}
	return nil
}
