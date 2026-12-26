package releaseversion

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// CheckChannelAdvance permits a newer version or an exact retry on the
// requested channel. A published version cannot be reused with new content.
func CheckChannelAdvance(version Version, previous, candidate []byte) error {
	readVersion := func(manifest []byte) (Version, error) {
		var value struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(manifest, &value); err != nil {
			return Version{}, err
		}
		return Parse(value.Version)
	}
	next, err := readVersion(candidate)
	if err != nil {
		return fmt.Errorf("read candidate update manifest: %w", err)
	}
	if next != version {
		return fmt.Errorf("candidate manifest version %s does not match release %s", next, version)
	}
	current, err := readVersion(previous)
	if err != nil {
		return fmt.Errorf("read current update manifest: %w", err)
	}
	if current.Channel() != version.Channel() {
		return fmt.Errorf("current version %s does not belong to %s", current, version.Channel())
	}
	switch slices.Compare(Key(next.String()), Key(current.String())) {
	case -1:
		return fmt.Errorf("cannot move %s from %s back to %s", version.Channel(), current, next)
	case 0:
		if !bytes.Equal(previous, candidate) {
			return fmt.Errorf("cannot replace the published manifest for %s", next)
		}
	}
	return nil
}
