//go:build windows

package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloseMatchesOnlyTheInstalledAgentAndUI(t *testing.T) {
	roots := []string{`C:\Tools\HypoMux\.`, `D:\Previous\App`}
	for image, match := range map[string]bool{
		`c:\tools\Hypomux\HypoMux.exe`: true, `D:\Previous\App\hypomux-ui.exe`: true,
		`D:\Previous\App\bin\hypomux.exe`: false, `C:\Tools\HypoMux2\hypomux.exe`: false,
		`C:\Tools\HypoMux\hypomux-cli.exe`: false, `C:\Tool\hypomux.exe`: false,
		`hypomux.exe`: false, `C:\Tools\HypoMux\other.exe`: false,
	} {
		if matchesInstallation(image, roots...) != match {
			t.Errorf("unexpected match for %s", image)
		}
	}
}

func TestClientPayloadDoesNotEnterProtectedCoreAndIsRequired(t *testing.T) {
	root := t.TempDir()
	payload, install := filepath.Join(root, "payload"), filepath.Join(root, "install")
	p := windowsPlatform{machine: true, coreBin: filepath.Join(root, "protected", "bin")}
	for _, dir := range []string{payload, install, p.coreBin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range append([]string{"hypomux.exe"}, payloadDigestNames...) {
		mustWrite(t, filepath.Join(payload, name), name)
	}
	items, err := makePlan(install, payload, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range clientPayload {
		var count int
		for _, item := range items {
			if filepath.Base(item.Source) != name {
				continue
			}
			count++
			if item.Target != filepath.Join(install, name) {
				t.Errorf("client target: %s", item.Target)
			}
		}
		if count != 1 {
			t.Fatalf("missing or duplicate %s in upgrade", name)
		}
		if err := os.Remove(filepath.Join(payload, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := makePlan(install, payload, p); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("missing client %s: %v", name, err)
		}
		mustWrite(t, filepath.Join(payload, name), name)
	}
}
