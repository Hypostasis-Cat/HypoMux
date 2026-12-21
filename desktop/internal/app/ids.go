package app

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// newRuleSetID mints an opaque identifier. It never encodes user text, so a
// rename cannot move the derived tag and watched file paths.
func newRuleSetID() string {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Sprintf("rs-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(random[:])
}
