// Package frontend embeds only the assets shipped with the desktop client.
package frontend

import "embed"

//go:embed all:dist
var Assets embed.FS
