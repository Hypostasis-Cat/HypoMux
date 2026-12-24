//go:build windows

package wails

import (
	"os"
	"runtime"
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

type themeTestWindow struct {
	application.Window
	background application.RGBA
	paints     int
}

func (w *themeTestWindow) NativeWindow() unsafe.Pointer { return nil }
func (w *themeTestWindow) SetBackgroundColour(colour application.RGBA) application.Window {
	w.background = colour
	w.paints++
	return w
}

func TestThemeMatchesBootBackgroundEvenWithoutNativeCaptionSupport(t *testing.T) {
	window := &themeTestWindow{}
	host := &DesktopHost{window: window}
	if WindowBackground("") != application.NewRGB(255, 255, 255) {
		t.Fatal("the default canvas must be opaque white")
	}
	host.SetWindowTheme("dark")
	host.SetWindowTheme("dark")
	if window.paints != 1 || window.background != application.NewRGB(0, 0, 0) {
		t.Fatalf("dark window background: %+v", window.background)
	}
	host.SetWindowTheme("light")
	if window.background != application.NewRGB(255, 255, 255) {
		t.Fatalf("light window background: %+v", window.background)
	}
}

func TestNativeMaterialValues(t *testing.T) {
	for material, want := range map[string]uint32{"mica": 4, "tabbed": 4, "acrylic": 3, "solid": 1, "wallpaper": 1} {
		if got, ok := nativeMaterialValue(material); !ok || got != want {
			t.Errorf("DWM backdrop for %q = %d, want %d", material, got, want)
		}
	}
	if _, ok := nativeMaterialValue("unknown"); ok {
		t.Fatal("unexpected support for unknown material")
	}
	if result := setNativeMaterial(nil, "mica"); !result.Fallback || result.Applied {
		t.Fatalf("cannot apply a backdrop before the native window exists: %+v", result)
	}
}

func TestWindowBackgroundTypeFollowsCompositionSupport(t *testing.T) {
	for _, tc := range []struct {
		modern, legacy bool
		want           application.BackgroundType
	}{
		{true, true, application.BackgroundTypeTranslucent},
		{true, false, application.BackgroundTypeTranslucent},
		{false, true, application.BackgroundTypeTransparent},
		{false, false, application.BackgroundTypeSolid},
	} {
		if got := windowBackgroundType(tc.modern, tc.legacy); got != tc.want {
			t.Fatalf("modern=%t legacy=%t: got %v, want %v", tc.modern, tc.legacy, got, tc.want)
		}
	}
}

func TestLegacyAcrylicOnlyRevealsAcceptedFixedBlur(t *testing.T) {
	for _, tc := range []struct {
		material                                   string
		disabled, rejected, wantApplied, wantFixed bool
	}{
		{"acrylic", false, false, true, true},
		{"acrylic", true, false, false, false},
		{"acrylic", false, true, false, false},
		{"mica", false, false, false, false},
		{"solid", false, false, true, false},
		{"wallpaper", true, false, true, false},
	} {
		var policies []w32.ACCENT_POLICY
		result := applyLegacyMaterial(tc.material, tc.disabled, func(policy w32.ACCENT_POLICY) bool {
			policies = append(policies, policy)
			return !tc.rejected
		})
		if result.Applied != tc.wantApplied || result.FixedBlur != tc.wantFixed || result.Fallback == tc.wantApplied {
			t.Fatalf("%+v: wrong material result %+v", tc, result)
		}
		if tc.material == "acrylic" && !tc.disabled {
			if policies[0].AccentState != w32.ACCENT_ENABLE_ACRYLICBLURBEHIND || policies[0].GradientColor>>24 == 0 {
				t.Fatalf("expected tinted acrylic, got %+v", policies)
			}
		} else if len(policies) != 1 {
			t.Fatalf("unexpected effect before reset: %+v", policies)
		}
		if !tc.wantFixed && policies[len(policies)-1].AccentState != w32.ACCENT_DISABLED {
			t.Fatalf("stale acrylic after %+v", tc)
		}
	}
}

func TestLegacyAcrylicOnHiddenWindow(t *testing.T) {
	if os.Getenv("HYPOMUX_TEST_ACRYLIC") != "1" || !supportsLegacyAcrylic() {
		t.Skip("requires a Windows desktop session")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := w32.CreateWindowEx(w32.WS_EX_NOREDIRECTIONBITMAP, w32.MustStringToUTF16Ptr("STATIC"), nil, w32.WS_POPUP, 0, 0, 320, 240, 0, 0, w32.GetModuleHandle(""), nil)
	if hwnd == 0 {
		t.Fatal("hidden window creation failed")
	}
	defer w32.DestroyWindow(hwnd)
	for _, material := range []string{"acrylic", "solid", "acrylic", "wallpaper"} {
		result := applyLegacyMaterial(material, false, func(policy w32.ACCENT_POLICY) bool { return setLegacyAccent(hwnd, policy) })
		if !result.Applied {
			t.Fatalf("Windows rejected %s: %+v", material, result)
		}
	}
}
