package remoteclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// ValidateObject applies the pairing plan key rules before a typed decode.
func ValidateObject(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if utf8.Valid(data) && uniqueKeys(d, 0) == nil {
		if _, err := d.Token(); err == io.EOF {
			return nil
		}
	}
	return errors.New("invalid pairing document")
}
