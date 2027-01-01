//go:build !windows

package platform

import "os"

func DefaultLanguage() string {
	if displayLanguage([]string{os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")}) == "zh" {
		return "zh"
	}
	return "en"
}
