package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Inspect the packages selected by the current build tags, including imports
// through helpers. Checking just the source of main.go misses those edges.
func TestDesktopDependencyBoundaries(t *testing.T) {
	const desktop = "github.com/Hypostasis-Cat/HypoMux/desktop"
	const core = "github.com/Hypostasis-Cat/HypoMux/engine"
	const wails = "github.com/wailsapp/wails"
	clients := []string{
		"internal/app", "internal/config", "internal/processes", "internal/mpcatalog", "internal/routing",
		"internal/rulepublish", "internal/subscription", "internal/update", "internal/controlapi", "internal/agent",
		"internal/services", "internal/engineclient", "internal/tray", "internal/session", "internal/systemproxy",
		"internal/usersecret",
	}
	automation := append([]string{"internal/ui", "internal/appearance", "internal/storage", "internal/platform", "frontend"}, clients...)
	forbidden := map[string][]string{
		".":                    {"internal/ui", "internal/appearance", "internal/platform/wails", "frontend"},
		"cmd/hypomux-ui":       clients,
		"cmd/hypomux-cli":      automation,
		"cmd/hypomux-mcp":      automation,
		"internal/control":     {"internal"},
		"internal/agentclient": automation,
		"internal/agentpeer":   append([]string{"internal/agentclient"}, automation...),
		"internal/controlapi":  {"internal/agentclient", "internal/agent", "internal/services", "internal/engineclient", "internal/session", "internal/storage", "internal/ui", "internal/platform"},
		"internal/agent":       {"internal/agentclient", "internal/agentpeer", "internal/controlapi", "internal/ui"},
		"internal/adapters":    {"internal"},
		"internal/observe":     {"internal"},
		"internal/hotspot":     {"internal"},
		"internal/networkplan": {"internal"},
		"internal/session":     {"internal/agent", "internal/engineclient", "internal/services", "internal/storage", "internal/ui"},
		"internal/systemproxy": {"internal/agent", "internal/session", "internal/engineclient", "internal/control", "internal/services", "internal/ui", "internal/tray"},
		"internal/services":    {"internal/app", "internal/subscription", "internal/update", "internal/agent", "internal/control", "internal/session", "internal/ui", "internal/tray"},
	}
	// The composition root is the only place where profile editing,
	// rule publication, update handoff and network control meet. Guard
	// direct package edges as well as the transitive client exclusions.
	allowed := map[string][]string{
		"internal/app":            {"adapters", "config", "mpcatalog", "routing", "rulepublish", "subscription"},
		"internal/jsonobject":     {},
		"internal/config":         {"adapters", "jsonobject", "networkplan", "platform", "routing", "storage"},
		"internal/routing":        {"adapters", "jsonobject", "networkplan"},
		"internal/mpcatalog":      {"adapters", "jsonobject", "routing"},
		"internal/rulepublish":    {"mpcatalog", "routing", "storage"},
		"internal/subscription":   {"routing", "systemproxy"},
		"internal/usersecret":     {"routing"},
		"internal/processes":      {},
		"internal/update":         {"jsonobject", "maintenance", "platform", "releaseversion"},
		"internal/maintenance":    {},
		"internal/storage":        {},
		"internal/platform":       {},
		"internal/releaseversion": {},
	}
	for name := range allowed {
		forbidden[name] = []string{"internal/agent", "internal/engineclient", "internal/control", "internal/services", "internal/ui", "internal/tray"}
	}
	args := []string{"list", "-mod=readonly", "-f", `{{.ImportPath}}|{{join .Imports " "}}|{{join .Deps " "}}`}
	for name := range forbidden {
		if name == "." {
			args = append(args, name)
		} else {
			args = append(args, "./"+name)
		}
	}
	output, err := exec.Command("go", args...).Output()
	if err != nil {
		if failure, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list: %v\n%s", err, failure.Stderr)
		}
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		path, lists, _ := strings.Cut(line, "|")
		imports, deps, _ := strings.Cut(lists, "|")
		name := strings.TrimPrefix(path, desktop+"/")
		if path == desktop {
			name = "."
		}
		banned, found := forbidden[name]
		if !found {
			t.Fatalf("unexpected package %q", path)
		}
		delete(forbidden, name)
		if required, ok := allowed[name]; ok {
			for _, dep := range strings.Fields(imports) {
				if local, ok := strings.CutPrefix(dep, desktop+"/internal/"); ok && !slices.Contains(required, local) {
					t.Errorf("%s has an unexpected dependency on %s", name, dep)
				}
			}
		}
		switch name {
		case "internal/jsonobject", "internal/routing", "internal/control", "internal/adapters", "internal/networkplan", "internal/observe", "internal/hotspot":
			// fmt itself imports os. Check direct access to side effects separately.
			for _, dep := range strings.Fields(imports) {
				switch dep {
				case "os", "os/exec", "net", "net/http", "syscall", "golang.org/x/sys/windows":
					t.Errorf("%s must not perform platform I/O via %s", name, dep)
				}
			}
		}
		for _, dep := range strings.Fields(deps) {
			under := func(root string) bool { return dep == root || strings.HasPrefix(dep, root+"/") }
			if under(core) || (name != "cmd/hypomux-ui" && under(wails)) {
				t.Errorf("%s must not link %s", name, dep)
			}
			for _, denied := range banned {
				if under(desktop + "/" + denied) {
					t.Errorf("%s must not link %s", name, dep)
				}
			}
		}
	}
	for name := range forbidden {
		t.Errorf("go list did not check %s", name)
	}
}
