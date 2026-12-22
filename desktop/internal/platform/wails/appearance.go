package wails

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func (d *DesktopHost) SetWindowMaterial(material string) platform.NativeAppearanceResult {
	return setNativeMaterial(d.window.NativeWindow(), material)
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
