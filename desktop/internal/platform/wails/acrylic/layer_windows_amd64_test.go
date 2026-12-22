//go:build windows && amd64

package acrylic

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

// Run with HYPOMUX_TEST_ACRYLIC=1 in a Windows 11 desktop session. This
// creates a private hidden HWND, never a screenshot or a desktop capture.
func TestWindowsComposition(t *testing.T) {
	if os.Getenv("HYPOMUX_TEST_ACRYLIC") != "1" || !w32.SupportsBackdropTypes() {
		t.Skip("requires Windows Composition")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	// Check that floating-point arguments cross the x64 ABI intact.
	var s scope
	defer s.close()
	values := s.factory("Windows.Foundation.PropertyValue", "629BDBC8-D932-4FF4-96B9-8D96C5C1E858")
	box := s.get(values, 14, "CreateSingle", 0x42400000) // 48.0f
	property := s.query(box, "4BD682DD-7554-40E9-9A9B-82654EDE7E62")
	if s.err != nil {
		t.Fatal(s.err)
	}
	var value float32
	hr, _, _ := syscall.SyscallN(property.vtable[15], property.ptr(), uintptr(unsafe.Pointer(&value)))
	if hr != 0 || value != 48 {
		t.Fatalf("incorrect blur radius %g, HRESULT %x", value, hr)
	}
	hwnd := w32.CreateWindowEx(w32.WS_EX_NOREDIRECTIONBITMAP, w32.MustStringToUTF16Ptr("STATIC"), nil, w32.WS_POPUP, 0, 0, 640, 480, 0, 0, w32.GetModuleHandle(""), nil)
	if hwnd == 0 {
		t.Fatal("failed to create test HWND")
	}
	defer w32.DestroyWindow(hwnd)
	enabled := uint32(1)
	if hr := w32.DwmSetWindowAttribute(hwnd, 17, unsafe.Pointer(&enabled), 4); hr != 0 {
		t.Fatalf("host backdrop: %x", hr)
	}
	var layer Layer
	defer layer.Close()
	for _, radius := range []int{1, 24, 96, 48, 1} {
		if err := layer.Show(uintptr(hwnd), radius); err != nil {
			t.Fatalf("radius %d: %v", radius, err)
		}
		runtime.GC()
		if radius == 96 {
			layer.Hide()
		}
	}
	layer.Hide()
	layer.Close()
	liveEffects.Range(func(_, _ any) bool {
		t.Error("COM effect still pinned after the composition layer closed")
		return false
	})
}
