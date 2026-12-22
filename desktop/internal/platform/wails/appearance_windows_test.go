//go:build windows

package wails

import (
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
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

func TestWindowBackgroundTypeFollowsDWMSupport(t *testing.T) {
	want := application.BackgroundTypeSolid
	if supportsBackdrop() {
		want = application.BackgroundTypeTranslucent
	}
	if got := WindowBackgroundType(); got != want {
		t.Fatalf("background type = %v, want %v", got, want)
	}
}
