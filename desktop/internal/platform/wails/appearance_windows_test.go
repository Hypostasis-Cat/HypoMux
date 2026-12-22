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

func TestThemeKeepsWindowOpaqueEvenWithoutNativeCaptionSupport(t *testing.T) {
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

func TestNativeMaterialValuesDistinguishMicaAndSolid(t *testing.T) {
	mica, micaOK := nativeMaterialValue("mica")
	solid, solidOK := nativeMaterialValue("solid")
	if !micaOK || !solidOK {
		t.Fatal("supported window materials were not resolved")
	}
	if mica != 2 || solid != 1 || mica == solid {
		t.Fatalf("unexpected DWM backdrop values: mica=%d solid=%d", mica, solid)
	}
}
