package wails

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Only opt into transparent WebView2 composition when DWM supports both
// materials. On older Windows, Wails would otherwise enable legacy blur.
func WindowBackgroundType() application.BackgroundType {
	if supportsBackdrop() {
		return application.BackgroundTypeTranslucent
	}
	return application.BackgroundTypeSolid
}

func (d *DesktopHost) SetWindowMaterial(material string, blur int) platform.NativeAppearanceResult {
	return application.InvokeSyncWithResult(func() platform.NativeAppearanceResult {
		if d.closing.Load() {
			return platform.NativeAppearanceResult{Fallback: true, Reason: "window closing"}
		}
		return d.applyMaterial(material, min(96, max(0, blur)))
	})
}

// WindowBackground matches the boot placeholder and the launch overlay.
func WindowBackground(mode string) application.RGBA {
	if mode == "dark" || (mode == "system" && systemDark()) {
		return application.NewRGB(0, 0, 0)
	}
	return application.NewRGB(255, 255, 255)
}

func (d *DesktopHost) SetWindowTheme(mode string) platform.NativeAppearanceResult {
	// Accent changes also send the mode. Avoid repainting the entire native
	// window and allocating a new Windows brush for the same background.
	if colour := WindowBackground(mode); d.canvas.Swap(colour) != colour {
		d.window.SetBackgroundColour(colour)
	}
	return setNativeTheme(d.window.NativeWindow(), mode)
}

func (d *DesktopHost) SetWindowAccent(colour string) platform.NativeAppearanceResult {
	return setNativeAccent(d.window.NativeWindow(), colour)
}
