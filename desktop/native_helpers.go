package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	desktopplatform "github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/setup"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/update"
)

// Installer entrypoints must retain the invoking installer's token. They do
// not create desktop windows or initialize WebView; runtime detection only
// reads registry metadata. Ordinary GUI startup still normalizes privileges.
func runNativeHelper(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "--help", "-h":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: hypomux.exe --help")
			return 2, true
		}
		fmt.Fprintln(os.Stdout, "usage: hypomux.exe [--silent] [--background]\n"+
			"       hypomux.exe --setup-transaction --help\n"+
			"       hypomux.exe --webview-check [user | machine]\n"+
			"       hypomux.exe --recover-network\n"+
			"       hypomux.exe --core-service-self-test\n"+
			"For scripting, use hypomux-cli.exe --help.")
		return 0, true
	case systemproxy.GuardArgument:
		if len(args) != 1 {
			return 2, true
		}
		if systemproxy.RunGuard() != nil {
			return 1, true
		}
		return 0, true
	case "--setup-transaction":
		return setup.Run(args[1:], os.Stdout), true
	case "--run-update":
		const usage = "usage: hypomux.exe --run-update INSTALLER AGENT_PID TOKEN SHA256 UI_PID"
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Fprintln(os.Stdout, usage)
			return 0, true
		}
		code := update.RunUpdateHelper(args[1:])
		if code == 2 {
			fmt.Fprintln(os.Stderr, usage)
		}
		return code, true
	case "--webview-check":
		const usage = "usage: hypomux.exe --webview-check [user | machine]"
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Fprintln(os.Stdout, usage)
			return 0, true
		}
		if len(args) > 2 || (len(args) == 2 && args[1] != "user" && args[1] != "machine") {
			fmt.Fprintln(os.Stderr, usage)
			return 2, true
		}
		var available bool
		if len(args) == 2 && args[1] == "machine" {
			available = desktopplatform.WebView2MachineAvailable()
		} else {
			available = desktopplatform.WebView2Available()
		}
		if !available {
			return 1, true
		}
		return 0, true
	case "--core-service-self-test", "--recover-network":
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Fprintln(os.Stdout, "usage: hypomux.exe", args[0])
			return 0, true
		}
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: hypomux.exe", args[0])
			return 2, true
		}
		if args[0] == "--recover-network" {
			if err := recoverOffline(); err != nil {
				log.Printf("recover HypoMux system proxy: %v", err)
				return 1, true
			}
			return 0, true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := runCoreServiceSelfTest(ctx); err != nil {
			log.Printf("Core Service self-test failed: %v", err)
			return 1, true
		}
		return 0, true
	}
	return 0, false
}
