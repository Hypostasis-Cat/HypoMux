package build

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"
	"testing"
)

// The Windows build embeds the checked-in ICO without regenerating it.
// Keep native sizes for tray, taskbar and common fractional DPI settings.
func TestApplicationIcons(t *testing.T) {
	app, err := png.Decode(bytes.NewReader(Icon))
	if err != nil {
		t.Fatal(err)
	}
	if r := app.Bounds(); r.Dx() != r.Dy() || r.Dx() < 256 {
		t.Fatalf("invalid application PNG size %v", r)
	}
	ico, err := os.ReadFile("windows/icon.ico")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../frontend/static/support/icon.ico", "../../support/icon.ico"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, ico) {
			t.Fatalf("%s differs from windows/icon.ico", path)
		}
	}
	order := binary.LittleEndian
	if len(ico) < 6 || order.Uint32(ico) != 0x10000 {
		t.Fatal("invalid ICO header")
	}
	n := int(order.Uint16(ico[4:]))
	if len(ico) < 6+16*n {
		t.Fatal("truncated ICO directory")
	}
	sizes := make(map[int]bool)
	for i := range n {
		entry := ico[6+16*i:]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		start := uint64(order.Uint32(entry[12:]))
		end := start + uint64(order.Uint32(entry[8:]))
		if entry[0] != entry[1] || start < uint64(6+16*n) || end > uint64(len(ico)) {
			t.Fatalf("invalid directory entry %d", i)
		}
		frame, err := png.Decode(bytes.NewReader(ico[start:end]))
		if err != nil || frame.Bounds().Dx() != size || frame.Bounds().Dy() != size {
			t.Fatalf("invalid %d px PNG frame: %v", size, err)
		}
		sizes[size] = true
	}
	for _, size := range []int{16, 20, 24, 32, 40, 48, 64, 80, 96, 128, 256} {
		if !sizes[size] {
			t.Errorf("missing %d px Windows icon", size)
		}
	}
}
