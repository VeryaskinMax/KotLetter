package transfer

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// The Swift exporter and Kotlin importer own the schema. Keep secrets,
// ambiguous JSON and pathological nesting out of the channel in both directions.
func validPayload(data []byte) bool {
	if len(data) > MaxPayload || !utf8.Valid(data) {
		return false
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return value(d, 0)
}

func value(d *json.Decoder, depth int) bool {
	if depth > 12 {
		return false
	}
	v, err := d.Token()
	if err != nil {
		return false
	}
	if v != json.Delim('{') && v != json.Delim('[') {
		return true
	}
	fields := make(map[string]bool)
	for i := 0; d.More(); i++ {
		if i >= 20000 {
			return false
		}
		if v == json.Delim('{') {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || fields[name] {
				return false
			}
			fields[name] = true
			switch strings.ToLower(name) {
			case "password", "imappassword", "smtppassword", "credentials", "secret", "grant", "bearer", "token", "accesstoken", "refreshtoken":
				return false
			}
		}
		if !value(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}
