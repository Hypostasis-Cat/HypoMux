//go:build windows

package agentpeer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestPeerRolesRequireRecognizedRegularSibling(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for name, want := range map[string]control.Role{
		"hypomux.exe": control.Launcher, "HypoMux-UI.exe": control.Desktop,
		"hypomux-cli.exe": control.CLI, "hypomux-mcp.exe": control.MCP,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if role, err := RoleForImage(dir, path); err != nil || role != want {
			t.Fatal(name, role, err)
		}
		if _, err := RoleForImage(other, path); err == nil {
			t.Fatal("accepted another installation", name)
		}
	}
	path := filepath.Join(other, "hypomux.exe")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := RoleForImage(other, path); err == nil {
		t.Fatal("accepted a directory")
	}
	if _, err := RoleForImage(dir, filepath.Join(dir, "unrecognized.exe")); err == nil {
		t.Fatal("unknown peer role")
	}
}
