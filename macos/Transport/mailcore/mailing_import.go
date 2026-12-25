package mailcore

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

const badList = notice("Не удалось прочитать список. Выберите текст в UTF-8, CSV или книгу XLSX с колонкой Email.")
const importLimit = 12 << 20

func importAddresses(filename string) (string, error) {
	file, err := os.Open(filename)
	if err != nil {
		return "", badList
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > importLimit {
		return "", notice("Выберите файл адресов размером до 12 МБ.")
	}
	if strings.EqualFold(path.Ext(filename), ".xlsx") {
		book, err := zip.NewReader(file, info.Size())
		if err != nil {
			return "", badList
		}
		rows, err := sheetRows(book)
		if err != nil {
			return "", badList
		}
		return addressRows(rows)
	}
	data, err := io.ReadAll(io.LimitReader(file, importLimit+1))
	if err != nil || len(data) > importLimit || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", badList
	}
	text := strings.TrimPrefix(string(data), "\uFEFF")
	if !strings.EqualFold(path.Ext(filename), ".csv") {
		return text, nil
	}
	header, _, _ := strings.Cut(text, "\n")
	reader := csv.NewReader(strings.NewReader(text))
	if strings.Contains(header, ";") {
		reader.Comma = ';'
	} else if strings.Contains(header, "\t") {
		reader.Comma = '\t'
	}
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	var rows [][]string
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(rows) >= 50000 {
			return "", badList
		}
		rows = append(rows, row)
	}
	return addressRows(rows)
}

// Only the selected address column is imported, never other addresses in a
// notes column. An ambiguous table requires an explicit header.
func addressRows(rows [][]string) (string, error) {
	if len(rows) == 0 {
		return "", badList
	}
	address, name := -1, -1
	for i, val := range rows[0] {
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "email", "e-mail", "почта", "адрес", "адрес почты", "электронная почта":
			if address >= 0 {
				return "", badList
			}
			address = i
		case "имя", "name", "first name":
			name = i
		}
	}
	if address >= 0 {
		rows = rows[1:]
	} else {
		switch len(rows[0]) {
		case 1:
			address = 0
		case 2:
			address, name = 0, 1
			if strings.Contains(rows[0][1], "@") {
				address, name = 1, 0
			}
		default:
			return "", badList
		}
	}
	var b strings.Builder
	for i, row := range rows {
		cell := func(n int) string {
			if n < 0 || n >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[n])
		}
		a, n := cell(address), cell(name)
		if a == "" && n == "" {
			continue
		}
		if strings.ContainsAny(n, "@<>\"\r\n") || strings.ContainsAny(a, "\r\n,;") || a == "" {
			return "", notice(fmt.Sprintf("Проверьте строку данных %d. Нужен один адрес на строку.", i+1))
		}
		if n == "" {
			b.WriteString(a)
		} else {
			fmt.Fprintf(&b, "\"%s\" <%s>", n, a)
		}
		b.WriteByte('\n')
		if b.Len() > importLimit {
			return "", badList
		}
	}
	if b.Len() == 0 {
		return "", badList
	}
	return strings.TrimSpace(b.String()), nil
}

type cellText struct {
	Text string `xml:"t"`
	Runs []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

func (v cellText) value() string {
	var b strings.Builder
	b.WriteString(v.Text)
	for _, r := range v.Runs {
		b.WriteString(r.Text)
	}
	return b.String()
}

// Read only text cells on the first worksheet. Never extract the archive,
// evaluate formulas, or follow external workbook relationships.
func sheetRows(book *zip.Reader) ([][]string, error) {
	read := func(name string, v any) error {
		f, e := book.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		return xml.NewDecoder(io.LimitReader(f, importLimit)).Decode(v)
	}
	var wb struct {
		Sheets []struct {
			ID string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	var refs struct {
		Links []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if read("xl/workbook.xml", &wb) != nil || len(wb.Sheets) == 0 || read("xl/_rels/workbook.xml.rels", &refs) != nil {
		return nil, badList
	}
	var file string
	for _, link := range refs.Links {
		if link.ID == wb.Sheets[0].ID {
			file = strings.TrimPrefix(link.Target, "/")
			if !strings.HasPrefix(file, "xl/") {
				file = "xl/" + file
			}
		}
	}
	if !strings.HasPrefix(file, "xl/worksheets/") || path.Clean(file) != file {
		return nil, badList
	}
	var pool struct {
		Values []cellText `xml:"si"`
	}
	for _, f := range book.File {
		if f.Name == "xl/sharedStrings.xml" && read(f.Name, &pool) != nil {
			return nil, badList
		}
	}
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Type    string   `xml:"t,attr"`
				Ref     string   `xml:"r,attr"`
				Value   string   `xml:"v"`
				Inline  cellText `xml:"is"`
				Formula *string  `xml:"f"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := read(file, &sheet); err != nil || len(sheet.Rows) > 50000 {
		return nil, badList
	}
	var rows [][]string
	total := 0
	for _, r := range sheet.Rows {
		var row []string
		for _, c := range r.Cells {
			col := 0
			for _, ch := range c.Ref {
				if ch < 'A' || ch > 'Z' {
					break
				}
				col = col*26 + int(ch-'A') + 1
				if col > 256 {
					return nil, badList
				}
			}
			if col == 0 {
				col = len(row) + 1
			}
			if col > 256 || c.Formula != nil {
				return nil, badList
			}
			v := c.Value
			switch c.Type {
			case "s":
				idx, e := strconv.Atoi(v)
				if e != nil || idx < 0 || idx >= len(pool.Values) {
					return nil, badList
				}
				v = pool.Values[idx].value()
			case "inlineStr":
				v = c.Inline.value()
			}
			total += len(v)
			if total > importLimit {
				return nil, badList
			}
			for len(row) < col {
				row = append(row, "")
			}
			row[col-1] = v
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
