//go:build !windows

package wails

import (
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
)

func unsupportedAppearance() platform.NativeAppearanceResult {
	return platform.NativeAppearanceResult{Fallback: true, Reason: "native Windows material is unavailable"}
}

func systemDark() bool { return false }

func supportsBackdrop() bool { return false }

func supportsLegacyAcrylic() bool { return false }

func (d *DesktopHost) applyMaterial(_ string, _ int) platform.NativeAppearanceResult {
	return unsupportedAppearance()
}

func setNativeTheme(_ unsafe.Pointer, _ string) platform.NativeAppearanceResult {
	return unsupportedAppearance()
}

func setNativeAccent(_ unsafe.Pointer, _ string) platform.NativeAppearanceResult {
	return unsupportedAppearance()
}
