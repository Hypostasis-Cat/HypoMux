//go:build windows

package update

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestHandoffMatchesSameInstallation(t *testing.T) {
	root := `C:\Apps\HypoMux\hypomux.exe`
	if !matchesUI(root, `c:\apps\hypomux\HypoMux-UI.exe`) {
		t.Fatal("rejected same installation")
	}
	for _, other := range []string{`C:\Apps\Old\hypomux-ui.exe`, `C:\Apps\HypoMux\hypomux.exe`, `hypomux-ui.exe`, `C:\Apps\HypoMux\other.exe`} {
		if matchesUI(root, other) {
			t.Errorf("accepted unrelated process %q", other)
		}
	}
}

func TestHandoffWaitsForAllHandles(t *testing.T) {
	signal := func(initial uint32) windows.Handle {
		h, err := windows.CreateEvent(nil, 1, initial, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		return h
	}
	agent, ui := signal(1), signal(0)
	if err := waitForExit(5*time.Millisecond, agent, ui); err == nil {
		t.Fatal("installed with UI still open")
	}
	if err := windows.SetEvent(ui); err != nil {
		t.Fatal(err)
	}
	if err := waitForExit(time.Second, agent, ui); err != nil {
		t.Fatal(err)
	}
	if err := waitForExit(time.Second, agent, 0); err != nil {
		t.Fatal(err)
	}
}
