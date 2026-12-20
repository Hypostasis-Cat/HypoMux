// Package build holds the desktop client's application icon.
package build

import _ "embed"

//go:embed appicon.png
var Icon []byte
