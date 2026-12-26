//go:build windows

package setup

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/maintenance"
	"golang.org/x/sys/windows"
)

func hideCommand(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// Run is called before desktop/WebView initialization. No public API exposes
// arbitrary transaction roots: machine journals always use protected ProgramData.
func Run(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintln(out, "usage: hypomux.exe --setup-transaction OPERATION [OPTIONS]")
		fmt.Fprintln(out, "operations: recover, check-space, begin, network-recovery, apply, commit, cancel-prepared, rollback, close, cleanup-previous")
		fs.PrintDefaults()
	}
	scope := fs.String("scope", "machine", "machine or user")
	install := fs.String("install-dir", "", "desktop destination")
	payload := fs.String("payload", "", "staged installer payload")
	digests := fs.String("payload-sha256", "", "expected staged payload SHA-256 digests")
	sizes := fs.String("payload-sizes", "", "uncompressed sizes before extraction")
	uninstaller := fs.Uint64("uninstaller-bytes", 0, "size of the signed uninstaller")
	previous := fs.String("previous-dir", "", "previous desktop directory")
	if len(args) == 0 {
		fs.Usage()
		return 2
	}
	switch args[0] {
	case "--help", "-h":
		fs.Usage()
		if len(args) == 1 {
			return 0
		}
		return 2
	case "recover", "check-space", "begin", "network-recovery", "apply", "commit", "cancel-prepared", "rollback", "close", "cleanup-previous":
	default:
		fmt.Fprintln(out, "unknown setup operation")
		return 2
	}
	for _, arg := range args[1:] {
		if arg == "--" {
			break
		}
		if arg == "--help" || arg == "-h" || arg == "-help" {
			fs.Usage()
			return 0
		}
	}
	if e := fs.Parse(args[1:]); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(out, "unexpected positional setup arguments")
		return 2
	}
	if *scope != "machine" && *scope != "user" {
		fmt.Fprintln(out, "invalid install scope")
		return 2
	}
	machine := *scope == "machine"
	if machine && !windows.GetCurrentProcessToken().IsElevated() {
		fmt.Fprintln(out, "administrator privileges required")
		return 2
	}
	if args[0] == "close" {
		if err := closeInstalledWindows(*install, *previous); err != nil {
			fmt.Fprintln(out, err)
			return 1
		}
		return 0
	}
	folder := windows.FOLDERID_LocalAppData
	if machine {
		folder = windows.FOLDERID_ProgramData
	}
	base, e := windows.KnownFolderPath(folder, 0)
	if e != nil {
		fmt.Fprintln(out, e)
		return 1
	}
	appRoot := filepath.Join(base, "HypoMux")
	for _, d := range []string{appRoot, filepath.Join(appRoot, "SetupTransaction")} {
		if e = secureDirectory(d, machine, machine && d == appRoot); e != nil {
			fmt.Fprintln(out, e)
			return 1
		}
	}
	root := filepath.Join(appRoot, "SetupTransaction")
	mutexName := `Local\HypoMux-Setup-Transaction`
	if machine {
		mutexName = `Global\HypoMux-Setup-Transaction`
	}
	name, _ := windows.UTF16PtrFromString(mutexName)
	// Win32 mutex ownership belongs to an OS thread, not a Go goroutine.
	// Keep that thread alive and pinned until ReleaseMutex has executed.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutex, e := windows.CreateMutex(nil, false, name)
	if e != nil && !errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		fmt.Fprintln(out, e)
		return 1
	}
	defer windows.CloseHandle(mutex)
	result, e := windows.WaitForSingleObject(mutex, 0)
	if e != nil || (result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED) {
		fmt.Fprintln(out, "another setup transaction is active")
		return 1
	}
	defer windows.ReleaseMutex(mutex)
	platform := windowsPlatform{machine: machine, coreBin: filepath.Join(appRoot, "Core", "bin")}
	t := Transaction{Root: root, MarkerPath: filepath.Join(appRoot, maintenance.SetupMarker), Platform: platform}
	switch args[0] {
	case "recover":
		e = t.Recover()
	case "check-space":
		var expected map[string]uint64
		var items []Item
		if e = t.Recover(); e == nil {
			expected, e = parsePayloadSizes(*sizes)
		}
		if e == nil {
			items, e = installationTargets(*install, *payload, platform)
		}
		if e == nil {
			e = checkInstallSpace(root, items, platform, expected, *uninstaller)
		}
	case "begin":
		var items []Item
		if e = verifyPayloadIntegrity(*payload, *digests, machine); e == nil {
			items, e = makePlan(*install, *payload, platform)
		}
		// Extraction and WebView setup may have changed the available space.
		// Use actual file sizes here, never the estimates from check-space.
		if e == nil {
			e = checkInstallSpace(root, items, platform, nil, *uninstaller)
		}
		if e == nil {
			e = t.Begin(items)
		}
	case "network-recovery":
		e = t.armRecovery()
	case "apply":
		e = t.Apply()
	case "commit":
		t.BeforeCommit = t.migrateAutostart
		e = t.Commit()
	case "cancel-prepared":
		e = t.cancelPrepared()
	case "rollback":
		e = t.Rollback()
	case "cleanup-previous":
		var j *Journal
		j, e = t.load()
		if e == nil && j.Phase != "committed" {
			e = errors.New("cleanup requires a committed installation")
		}
		if e == nil {
			e = cleanupPrevious(*previous, *install, platform)
		}
	}
	if e != nil {
		t.log(args[0] + " FAILED: " + e.Error())
		fmt.Fprintf(out, "%s failed: %v\nRecovery and report: %s\n", args[0], e, root)
		if errors.Is(e, errSpaceCheck) {
			return 78
		}
		return 1
	}
	fmt.Fprintf(out, "%s complete. Report: %s\n", args[0], filepath.Join(root, "setup.log"))
	return 0
}

// Cleanup is post-commit and exact-file-only. Validate the whole old layout
// before deleting anything; aliases and links must never reach the new Core.
func cleanupPrevious(previous, current string, p windowsPlatform) error {
	if err := noLinks(previous); err != nil {
		return err
	}
	if err := noLinks(current); err != nil {
		return err
	}
	oldInfo, err := os.Stat(previous)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	newInfo, err := os.Stat(current)
	if err != nil {
		return err
	}
	if os.SameFile(oldInfo, newInfo) {
		return nil
	}
	bin := filepath.Join(previous, "bin")
	if oldBin, e := os.Stat(bin); e == nil {
		if coreBin, e := os.Stat(p.coreBin); e == nil && os.SameFile(oldBin, coreBin) {
			return errors.New("refusing to clean protected Core as an old desktop")
		}
	}
	marker := filepath.Join(bin, "hypomux-engine.exe")
	if _, err = os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	names := []string{"hypomux.exe", "hypomux-ui.exe", "hypomux-cli.exe", "uninstall.exe", filepath.Join("bin", "hypomux-engine.exe"), filepath.Join("bin", "sing-box.exe"), filepath.Join("bin", "wintun.dll"), filepath.Join("bin", "libcronet.dll")}
	for _, name := range names {
		path := filepath.Join(previous, name)
		if err = p.ValidateTarget(path); err != nil {
			return err
		}
		if old, e := os.Stat(path); e == nil {
			if now, e := os.Stat(filepath.Join(current, name)); e == nil && os.SameFile(old, now) {
				return errors.New("old file aliases current installation")
			}
		}
	}
	for _, name := range names {
		path := filepath.Join(previous, name)
		if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err = p.PrepareTarget(path); err != nil {
			return err
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	_ = os.Remove(bin)
	_ = os.Remove(previous) // Empty directories only.
	return nil
}
func makePlan(install, payload string, p windowsPlatform) ([]Item, error) {
	items, err := installationTargets(install, payload, p)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Source != "" {
			info, err := os.Lstat(item.Source)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return nil, fmt.Errorf("required payload missing or empty: %s", item.Source)
			}
		}
	}
	return items, nil
}

// Use the same destinations for the pre-extraction budget and the transaction.
func installationTargets(install, payload string, p windowsPlatform) ([]Item, error) {
	if e := noLinks(install); e != nil {
		return nil, e
	}
	if e := noLinks(payload); e != nil {
		return nil, e
	}
	install = filepath.Clean(install)
	if filepath.Dir(install) == install {
		return nil, errors.New("cannot install in drive root")
	}
	items := []Item{{filepath.Join(install, "hypomux.exe"), filepath.Join(payload, "hypomux.exe")}, {filepath.Join(install, "uninstall.exe"), ""}}
	// Clients belong beside the Agent. Only Core runtime assets may also
	// be copied into the protected service directory.
	for _, name := range clientPayload {
		source := filepath.Join(payload, name)
		items = append(items, Item{filepath.Join(install, name), source})
	}
	// libcronet.dll is no longer shipped: only sing-box's naive outbound loads it,
	// and HypoMux never configures one. Uninstall and old-layout cleanup still
	// remove copies left by earlier versions.
	for _, name := range corePayload {
		source := filepath.Join(payload, name)
		items = append(items, Item{filepath.Join(install, "bin", name), source})
		if p.machine {
			if strings.EqualFold(filepath.Join(install, "bin"), p.coreBin) {
				return nil, errors.New("desktop cannot use the protected Core directory")
			}
			items = append(items, Item{filepath.Join(p.coreBin, name), source})
		}
	}
	folders := []*windows.KNOWNFOLDERID{windows.FOLDERID_Desktop, windows.FOLDERID_Programs}
	if p.machine {
		folders = []*windows.KNOWNFOLDERID{windows.FOLDERID_PublicDesktop, windows.FOLDERID_CommonPrograms}
	}
	for _, id := range folders {
		dir, e := windows.KnownFolderPath(id, 0)
		if e != nil {
			return nil, e
		}
		items = append(items, Item{filepath.Join(dir, "HypoMux.lnk"), ""})
	}
	return items, nil
}
