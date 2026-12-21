package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Inspect the actual Core build graph. It must remain runnable independently
// of desktop clients and the runtime state machine must stay platform-free.
func TestCoreDependencyBoundaries(t *testing.T) {
	const root = "github.com/Hypostasis-Cat/HypoMux/"
	const runtime = root + "engine/internal/runtime"
	const protocol = root + "engine/internal/protocol"
	const control = root + "engine/internal/control"
	const server = root + "engine/internal/server"
	out, err := exec.Command("go", "list", "-mod=readonly", "-deps", "-f",
		`{{.ImportPath}}|{{join .Imports " "}}`, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	checked := map[string]bool{runtime: false, protocol: false, control: false, server: false}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		path, imports, _ := strings.Cut(line, "|")
		if strings.HasPrefix(path, root+"desktop") || strings.HasPrefix(path, "github.com/wailsapp/") {
			t.Errorf("Core must not link %s", path)
		}
		if _, domain := checked[path]; !domain {
			continue
		}
		checked[path] = true
		for _, dep := range strings.Fields(imports) {
			if path == control {
				if dep == protocol || dep == server || strings.HasPrefix(dep, root+"engine/internal/api/") {
					t.Errorf("resource owner must not import wire types from %s", dep)
				}
				continue
			}
			if path == server {
				if dep == root+"engine/internal/wfp" {
					t.Errorf("protocol handlers must not own WFP handles via %s", dep)
				}
				continue
			}
			if strings.HasPrefix(dep, root) {
				t.Errorf("%s must not depend on resource owners via %s", path, dep)
			}
			switch dep {
			case "os", "os/exec", "net", "net/http", "syscall", "golang.org/x/sys/windows":
				t.Errorf("%s must not perform platform I/O via %s", path, dep)
			}
		}
	}
	for path, seen := range checked {
		if !seen {
			t.Errorf("missing dependency check for %s", path)
		}
	}
}
