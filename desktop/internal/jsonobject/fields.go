// Package jsonobject reads named fields without encoding/json's last-key-wins
// behavior. Each caller validates the schema and any nested objects it owns.
package jsonobject

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fields returns the original names for presence checks and rejects collisions
// with the case-insensitive field matching used by encoding/json on structs.
func Fields(data []byte) (map[string]json.RawMessage, error) {
	return readFields(data, false)
}

// FoldedFields is for file formats whose schema uses lowercase ASCII keys.
// Presence checks and encoding/json's struct decoding must agree on casing.
// RPCs with an explicit field list use Fields for exact names instead.
func FoldedFields(data []byte) (map[string]json.RawMessage, error) {
	return readFields(data, true)
}

func foldName(r rune) rune {
	if r < utf8.RuneSelf {
		return unicode.ToLower(r)
	}
	// SimpleFold cycles through each class in ascending order. Include the
	// non-ASCII aliases of ASCII keys (e.g. Kelvin sign and K).
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			if next < utf8.RuneSelf {
				return unicode.ToLower(next)
			}
			return next
		}
		r = next
	}
}

func readFields(data []byte, foldedKeys bool) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("JSON 必须使用 UTF-8 编码")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("必须是 JSON 对象")
	}
	fields := make(map[string]json.RawMessage)
	var seen map[string]struct{}
	if !foldedKeys {
		seen = make(map[string]struct{})
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("无效的 JSON 字段名")
		}
		folded := strings.Map(foldName, key)
		if foldedKeys {
			key = folded
		}
		if _, duplicate := seen[folded]; duplicate || fields[key] != nil {
			return nil, errors.New("JSON 中存在重复字段")
		}
		if seen != nil {
			seen[folded] = struct{}{}
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil, err
		}
		fields[key] = raw
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("JSON 对象没有正确结束")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("JSON 包含多余内容")
	}
	return fields, nil
}
