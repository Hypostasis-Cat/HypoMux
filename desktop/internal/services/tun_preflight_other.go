//go:build !windows

package services

import "context"

func WFPAvailability() (supported, ready bool) { return false, false }

func inspectTunPlatform(_ context.Context, checkWFP bool) tunPlatformSnapshot {
	detail := "Windows Filtering Platform is unavailable on this platform"
	if !checkWFP {
		detail = "strict route is disabled"
	}
	return tunPlatformSnapshot{
		WFPDetail:      detail,
		RouteScanError: "TUN route preflight is only implemented on Windows",
	}
}
