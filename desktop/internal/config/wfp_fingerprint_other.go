//go:build !windows

package config

import "runtime"

func wfpPlatformFingerprint() string {
	return runtime.GOOS
}
