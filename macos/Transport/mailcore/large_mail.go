package mailcore

import (
	"bytes"
	"io"
	"os"
)

const (
	automaticBytes = 32 << 20
	downloadBytes  = 128 << 20
	textBytes      = 4 << 20
	maxParts       = 512
	contentLimit   = notice("Превышен лимит текста или числа частей письма")
	tooLarge       = notice("Письмо больше 128 МиБ. Откройте его на сайте почтового сервиса.")
)

// Keep the real header for routing, threading and search. Never parse truncated
// attachment data or mark this record as a complete offline copy.
func headerOnly(src io.Reader, date int64) (letter, error) {
	head, err := io.ReadAll(io.LimitReader(src, 1<<20))
	if err != nil {
		return letter{}, err
	}
	if at := bytes.Index(head, []byte("\r\n\r\n")); at >= 0 {
		head = head[:at+4]
	} else if at := bytes.Index(head, []byte("\n\n")); at >= 0 {
		head = head[:at+2]
	} else {
		head = nil
	}
	m, _ := parseMIME(bytes.NewReader(head), date, nil)
	m.Version = 2
	m.NeedsDownload = true
	m.Body, m.HTML, m.Files = "", "", nil
	m.Warning = "Большое письмо. Загружены только заголовки."
	return m, nil
}

func (c *mailbox) downloadLarge(uid uint32, dir *os.Root) (letter, error) {
	sizes, err := c.messageSizes([]uint32{uid})
	if err != nil {
		return letter{}, err
	}
	return downloadParts(int(sizes[uid]), dir, func(offset, size int) (io.Reader, int64, error) {
		group, err := c.fetchWindow([]uint32{uid}, offset, size)
		return group[uid].body, group[uid].stamp, err
	})
}

// Each piece is discarded before requesting another. The file is unlinked
// while open, so cancellation and abrupt worker termination leave no raw copy.
func downloadParts(total int, dir *os.Root, fetch func(int, int) (io.Reader, int64, error)) (letter, error) {
	if total > downloadBytes {
		return letter{}, tooLarge
	}
	if total <= 0 {
		return letter{}, io.ErrUnexpectedEOF
	}
	file, tmp, err := temporaryAttachment(dir, ".download-")
	if err != nil {
		return letter{}, err
	}
	defer file.Close()
	if err = dir.Remove(tmp); err != nil {
		return letter{}, err
	}
	var stamp int64
	for offset := 0; offset < total; {
		size := min(total-offset, importBatchBytes)
		piece, date, e := fetch(offset, size)
		if e != nil {
			return letter{}, e
		}
		if piece == nil {
			return letter{}, io.ErrUnexpectedEOF
		}
		if offset == 0 {
			stamp = date
		}
		n, e := io.Copy(file, io.LimitReader(piece, int64(size)+1))
		if e != nil {
			return letter{}, e
		}
		if n != int64(size) {
			return letter{}, io.ErrUnexpectedEOF
		}
		offset += size
	}
	return parse(file, stamp, dir)
}
