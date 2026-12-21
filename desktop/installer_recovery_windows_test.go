package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Compile the actual installer in both scopes with inert, temporary payloads.
// Neither of the produced installers is executed.
func TestInstallerBothScopesCompileNSIS(t *testing.T) {
	compiler := os.Getenv("MAKENSIS")
	if compiler == "" {
		t.Skip("set MAKENSIS to run NSIS integration tests")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "build", "windows", "nsis")
	bin := filepath.Join(root, "bin")
	for _, path := range []string{dir, bin} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"../icon.ico", "project.nsi", "wails_tools.nsh", "version.nsh", "install-directory.nsh", "compare-install-directories.ps1", "compute-payload-hashes.ps1", "legacy-v22-recover.ps1", "stop-core-for-upgrade.ps1"} {
		data, err := os.ReadFile(filepath.Join("build", "windows", "nsis", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"hypomux.exe", "hypomux-ui.exe", "hypomux-cli.exe", "hypomux-engine.exe", "sing-box.exe", "wintun.dll", "../build/windows/nsis/MicrosoftEdgeWebview2Setup.exe"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, scope := range []string{"machine", "user"} {
		args := []string{"/V2", "/DARG_WAILS_AMD64_BINARY=" + filepath.Join(bin, "hypomux.exe"), "/DHYPOMUX_INSTALLER_OUTFILE=" + filepath.Join(bin, scope+".exe")}
		if scope == "user" {
			args = append(args, "/DWAILS_INSTALL_SCOPE=user", "/DREQUEST_EXECUTION_LEVEL=user")
		}
		cmd := exec.Command(compiler, append(args, "project.nsi")...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s installer compilation: %v\n%s", scope, err, out)
		}
	}
}

func TestInstallerUninstallRecoveryStopsOnFailureNSIS(t *testing.T) {
	compiler := os.Getenv("MAKENSIS")
	if compiler == "" {
		t.Skip("set MAKENSIS to run NSIS integration tests")
	}
	b, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	fn := installerFunction(t, strings.ReplaceAll(string(b), "\r\n", "\n"), "un.RecoverNetwork")
	for _, tc := range []struct {
		core, agent string
		missing     bool
	}{{"0", "0", false}, {"5", "0", false}, {"0", "7", false}, {"timeout", "0", false}, {"0", "error", false}, {"0", "0", true}, {"5", "0", true}} {
		t.Run(fmt.Sprintf("%s-%s-missing=%t", tc.core, tc.agent, tc.missing), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			payload := filepath.Join(dir, "fallback.exe")
			if err := os.WriteFile(payload, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			if !tc.missing {
				if err := os.WriteFile(filepath.Join(dir, "bin", "hypomux-engine.exe"), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Keep the production branches and use a harmless embedded payload.
			fixture := strings.Replace(fn, `..\..\..\bin\hypomux-engine.exe`, payload, 1)
			lines := strings.Split(strings.Replace(fixture, "Function un.RecoverNetwork", "Function CheckRecovery", 1), "\n")
			count := 0
			for i, line := range lines {
				if strings.HasPrefix(strings.TrimSpace(line), "nsExec::ExecToStack ") {
					code := tc.core
					if strings.Contains(line, "--recover-network") {
						code = tc.agent
					}
					lines[i] = "Push \"fixture\"\nPush \"" + code + "\""
					if count == 0 {
						lines[i] = "IfFileExists \"$2\" +3\nSetErrorLevel 79\nAbort\n" + lines[i]
					}
					count++
				}
			}
			if count != 2 {
				t.Fatalf("expected two checked recovery calls, got %d", count)
			}
			probe := filepath.Join(dir, "probe.exe")
			source := fmt.Sprintf(`Unicode true
!include "LogicLib.nsh"
!define PRODUCT_EXECUTABLE "hypomux.exe"
!define WAILS_INSTALL_SCOPE "user"
Name "Uninstall recovery fixture"
OutFile "%s"
RequestExecutionLevel user
SilentInstall silent
Var HypoMuxSetupHelper
LangString UninstallNetworkFailed 1033 "Recovery failed"
%s
Section
    InitPluginsDir
    StrCpy $INSTDIR "%s"
    Call CheckRecovery
    SetErrorLevel 0
SectionEnd
`, probe, strings.Join(lines, "\n"), dir)
			nsi := filepath.Join(dir, "probe.nsi")
			if err := os.WriteFile(nsi, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(compiler, "/V2", nsi).CombinedOutput(); err != nil {
				t.Fatalf("compile probe: %v\n%s", err, out)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, probe, "/S").CombinedOutput()
			if tc.agent == "0" && tc.core == "0" {
				if err != nil {
					t.Fatalf("successful recovery blocked: %v\n%s", err, out)
				}
			} else if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 76 {
				t.Fatalf("failure did not stop uninstall: %v\n%s", err, out)
			}
		})
	}
}
