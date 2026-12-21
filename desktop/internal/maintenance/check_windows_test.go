//go:build windows

package maintenance

import (
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestMaintenanceMarkerTracksOwnerLifetime(t *testing.T) {
	name := "Local\\HypoMux-Test-" + rand.Text()
	if err := check(name); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateMutex(nil, false, p)
	if err != nil {
		t.Fatal(err)
	}
	err = check(name+"-absent", name)
	windows.CloseHandle(h)
	if !errors.Is(err, ErrActive) {
		t.Fatalf("ignored live marker: %v", err)
	}
	if err := check(name); err != nil {
		t.Fatalf("probe retained a marker: %v", err)
	}
}

func TestInstallerMutexMatchesNSIS(t *testing.T) {
	raw, err := os.ReadFile("../../build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `t "`+Installer+`"`) {
		t.Fatal("startup and installer use different mutex names")
	}
}
