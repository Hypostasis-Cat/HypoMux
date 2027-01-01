//go:build windows

package platform

import "golang.org/x/sys/windows"

// DefaultLanguage is used only when no supported preference has been saved.
// The Agent can start before a WebView exists, including at Windows sign-in.
func DefaultLanguage() string {
	for _, read := range []func(uint32) ([]string, error){
		windows.GetUserPreferredUILanguages, windows.GetSystemPreferredUILanguages,
	} {
		if tags, err := read(windows.MUI_LANGUAGE_NAME); err == nil {
			if language := displayLanguage(tags); language != "" {
				return language
			}
		}
	}
	return "en"
}
