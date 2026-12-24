//go:build windows

package wails

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	dwmUseHostBackdropBrush = 17
	dwmUseImmersiveDarkMode = 20
	dwmBorderColour         = 34
	dwmSystemBackdropType   = 38
	dwmColourNone           = 0xFFFFFFFE

	dwmBackdropNone    = 1
	dwmBackdropMica    = 2
	dwmBackdropAcrylic = 3
	dwmBackdropMicaAlt = 4
)

func systemDark() bool { return w32.IsCurrentlyDarkMode() }

func supportsBackdrop() bool { return w32.SupportsBackdropTypes() }

var windowCompositionAttribute = windows.NewLazySystemDLL("user32.dll").NewProc("SetWindowCompositionAttribute")

func supportsLegacyAcrylic() bool {
	// ACCENT_ENABLE_ACRYLICBLURBEHIND appeared in Windows 10 1803.
	// The accent policy is undocumented, so check both the export and result.
	return w32.IsWindowsVersionAtLeast(10, 0, 17134) && windowCompositionAttribute.Find() == nil
}

func transparencyDisabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	enabled, _, err := key.GetIntegerValue("EnableTransparency")
	return err == nil && enabled == 0
}

var dwmSetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")

func setDWMAttribute(hwnd unsafe.Pointer, attribute uint32, value *uint32) error {
	if hwnd == nil {
		return fmt.Errorf("native window is not ready")
	}
	result, _, callError := dwmSetWindowAttribute.Call(
		uintptr(hwnd),
		uintptr(attribute),
		uintptr(unsafe.Pointer(value)),
		unsafe.Sizeof(*value),
	)
	if result != 0 {
		return fmt.Errorf("DwmSetWindowAttribute returned HRESULT 0x%X: %v", result, callError)
	}
	return nil
}

func nativeResult(err error) platform.NativeAppearanceResult {
	if err != nil {
		return platform.NativeAppearanceResult{Fallback: true, Reason: err.Error()}
	}
	return platform.NativeAppearanceResult{Applied: true}
}

func (d *DesktopHost) applyMaterial(material string, blur int) platform.NativeAppearanceResult {
	hwnd := d.window.NativeWindow()
	if hwnd == nil {
		return platform.NativeAppearanceResult{Fallback: true, Reason: "Windows backdrop unavailable"}
	}
	if !supportsBackdrop() {
		if !supportsLegacyAcrylic() {
			return platform.NativeAppearanceResult{Fallback: true, Reason: "Windows backdrop unavailable"}
		}
		return applyLegacyMaterial(material, transparencyDisabled(), func(policy w32.ACCENT_POLICY) bool {
			return setLegacyAccent(w32.HWND(uintptr(hwnd)), policy)
		})
	}
	// Keep the standard DWM recipe for zero additional blur. For larger
	// values, Windows Composition filters the host backdrop underneath WebView2.
	if material == "acrylic" && blur > 0 && !transparencyDisabled() {
		enabled := uint32(1)
		err := setDWMAttribute(hwnd, dwmUseHostBackdropBrush, &enabled)
		if err == nil {
			err = d.acrylic.Show(uintptr(hwnd), blur)
		}
		if err == nil {
			none := uint32(dwmBackdropNone)
			err = setDWMAttribute(hwnd, dwmSystemBackdropType, &none)
		}
		if err == nil {
			return nativeResult(nil)
		}
		d.acrylic.Hide()
		disabled := uint32(0)
		_ = setDWMAttribute(hwnd, dwmUseHostBackdropBrush, &disabled)
		result := setNativeMaterial(hwnd, material)
		result.FixedBlur = result.Applied
		if result.Applied {
			result.Reason = err.Error()
		}
		return result
	}
	d.acrylic.Hide()
	disabled := uint32(0)
	_ = setDWMAttribute(hwnd, dwmUseHostBackdropBrush, &disabled)
	return setNativeMaterial(hwnd, material)
}

func setLegacyAccent(hwnd w32.HWND, policy w32.ACCENT_POLICY) bool {
	data := w32.WINDOWCOMPOSITIONATTRIBDATA{
		Attrib: w32.WCA_ACCENT_POLICY,
		PvData: unsafe.Pointer(&policy),
		CbData: unsafe.Sizeof(policy),
	}
	ok, _, _ := windowCompositionAttribute.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&data)))
	return ok != 0
}

func applyLegacyMaterial(material string, disabled bool, apply func(w32.ACCENT_POLICY) bool) platform.NativeAppearanceResult {
	value, known := nativeMaterialValue(material)
	if known && value == dwmBackdropAcrylic && !disabled {
		// A zero alpha disables acrylic on Windows 10. Use a light neutral
		// tint and let the existing WebView theme control the opacity.
		policy := w32.ACCENT_POLICY{AccentState: w32.ACCENT_ENABLE_ACRYLICBLURBEHIND, AccentFlags: 2, GradientColor: 0x30808080}
		if apply(policy) {
			return platform.NativeAppearanceResult{Applied: true, FixedBlur: true}
		}
	}
	// Clear the previous effect on every exit, including a request for
	// unsupported Mica or a rejected acrylic update.
	cleared := apply(w32.ACCENT_POLICY{AccentState: w32.ACCENT_DISABLED})
	if cleared && known && value == dwmBackdropNone {
		return nativeResult(nil)
	}
	return platform.NativeAppearanceResult{Fallback: true, Reason: "Windows backdrop unavailable"}
}

func setNativeMaterial(hwnd unsafe.Pointer, material string) platform.NativeAppearanceResult {
	value, ok := nativeMaterialValue(material)
	if !ok {
		return platform.NativeAppearanceResult{Fallback: true, Reason: "unknown window material"}
	}
	if !supportsBackdrop() || (value != dwmBackdropNone && transparencyDisabled()) {
		return platform.NativeAppearanceResult{Fallback: true, Reason: "Windows backdrop unavailable"}
	}
	// Mica Alt retains more of the wallpaper colour under the light UI.
	// Prefer standard Mica to losing the backdrop if Windows rejects Alt.
	err := setDWMAttribute(hwnd, dwmSystemBackdropType, &value)
	if err != nil && value == dwmBackdropMicaAlt {
		value = dwmBackdropMica
		err = setDWMAttribute(hwnd, dwmSystemBackdropType, &value)
	}
	return nativeResult(err)
}

func nativeMaterialValue(material string) (uint32, bool) {
	switch strings.ToLower(material) {
	case "mica", "tabbed":
		return dwmBackdropMicaAlt, true
	case "acrylic":
		return dwmBackdropAcrylic, true
	case "solid", "wallpaper":
		return dwmBackdropNone, true
	default:
		return 0, false
	}
}

func setNativeTheme(hwnd unsafe.Pointer, mode string) platform.NativeAppearanceResult {
	var value uint32
	if strings.EqualFold(mode, "dark") {
		value = 1
	}
	return nativeResult(setDWMAttribute(hwnd, dwmUseImmersiveDarkMode, &value))
}

func setNativeAccent(hwnd unsafe.Pointer, colour string) platform.NativeAppearanceResult {
	hex := strings.TrimPrefix(colour, "#")
	if len(hex) != 6 {
		return platform.NativeAppearanceResult{Fallback: true, Reason: "accent must use #RRGGBB"}
	}
	if _, err := strconv.ParseUint(hex, 16, 32); err != nil {
		return platform.NativeAppearanceResult{Fallback: true, Reason: "invalid accent colour"}
	}
	// The accent belongs to Fluent/CSS controls. Applying it to
	// DWMWA_BORDER_COLOR creates a bright one-pixel frame around the whole
	// frameless window, so explicitly suppress the native border instead.
	value := uint32(dwmColourNone)
	return nativeResult(setDWMAttribute(hwnd, dwmBorderColour, &value))
}
