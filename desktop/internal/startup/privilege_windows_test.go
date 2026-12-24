//go:build windows

package startup

import (
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// Exercise the elevated branch without elevating the test process, touching
// scheduled tasks, or relaunching a desktop on the developer's machine.
func simulateSingleToken(t *testing.T) {
	t.Helper()
	shell, owner, linked := queryShellToken, querySessionOwner, queryLinkedToken
	cleanup, launch, explorer := removeLegacyAutostartTask, launchWithInteractiveShellToken, launchWithExplorerParent
	t.Cleanup(func() {
		queryShellToken, querySessionOwner, queryLinkedToken = shell, owner, linked
		removeLegacyAutostartTask, launchWithInteractiveShellToken, launchWithExplorerParent = cleanup, launch, explorer
	})
	removeLegacyAutostartTask = func() error { return nil }
	queryLinkedToken = func(windows.Token) (windows.Token, error) { return 0, windows.ERROR_NO_SUCH_LOGON_SESSION }
	queryShellToken = func(windows.Token, uint32) (windows.Token, bool, uint32, error) {
		return 0, false, 0, windows.ERROR_ACCESS_DENIED
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	querySessionOwner = func() (*windows.SID, error) { return user.User.Sid, nil }
	launchWithInteractiveShellToken = func(windows.Token, string, []string) error {
		t.Fatal("unexpected launch attempt")
		return nil
	}
	launchWithExplorerParent = func(uint32, windows.Token, string, []string) error {
		t.Fatal("unexpected Explorer launch")
		return nil
	}
}

func TestSingleTokenAdminContinuesWithVerifiedProxyOwner(t *testing.T) {
	simulateSingleToken(t)
	token := windows.GetCurrentProcessToken()
	for _, args := range [][]string{nil, {"--silent"}, {"--background"}} {
		got := prepareElevatedDesktopLaunch(token, args)
		if !got.Elevated || got.Relaunched || got.Blocked != nil || !got.ProxyCompatible {
			t.Fatalf("%v did not continue in the current process: %+v", args, got)
		}
		if !slices.Equal(got.WindowArguments(), []string{"--from-agent", standardUIRelaunchArgument}) {
			t.Fatal("UI does not inherit the completed launch decision")
		}
	}
	removeLegacyAutostartTask = func() error { t.Fatal("repeated startup cleanup"); return nil }
	queryLinkedToken = func(windows.Token) (windows.Token, error) { t.Fatal("repeated relaunch"); return 0, nil }
	ui := prepareElevatedDesktopLaunch(token, DesktopLaunchSecurity{Elevated: true}.WindowArguments())
	if ui.Relaunched || ui.Blocked != nil || !ui.Elevated {
		t.Fatal(ui)
	}
}

func TestUnknownOrDifferentDesktopStillStartsWithoutProxyAccess(t *testing.T) {
	simulateSingleToken(t)
	for _, query := range []func() (*windows.SID, error){
		func() (*windows.SID, error) { return nil, windows.ERROR_ACCESS_DENIED },
		func() (*windows.SID, error) { return windows.CreateWellKnownSid(windows.WinWorldSid) },
	} {
		querySessionOwner = query
		got := prepareElevatedDesktopLaunch(windows.GetCurrentProcessToken(), nil)
		if !got.Elevated || got.Relaunched || got.Blocked != nil || got.ProxyCompatible {
			t.Fatalf("unverified owner: %+v", got)
		}
	}
}

func TestStandardDesktopIsPreferredAndLaunchFailureIsNonfatal(t *testing.T) {
	simulateSingleToken(t)
	token := windows.GetCurrentProcessToken()
	if token.IsElevated() {
		t.Skip("requires a real standard token as the simulated linked token")
	}
	if got := prepareDesktopLaunch(token, []string{standardUIRelaunchArgument}); got != (DesktopLaunchSecurity{}) {
		t.Fatalf("a marker changed ordinary privileges: %+v", got)
	}
	queryLinkedToken = func(windows.Token) (windows.Token, error) { return windows.OpenCurrentProcessToken() }
	for _, fail := range []bool{false, true} {
		calls := 0
		launchWithInteractiveShellToken = func(_ windows.Token, exe string, args []string) error {
			calls++
			if exe == "" || !slices.Equal(args, []string{"--silent", standardUIRelaunchArgument}) {
				t.Fatalf("lost startup arguments: %v", args)
			}
			if fail {
				return windows.ERROR_ACCESS_DENIED
			}
			return nil
		}
		got := prepareElevatedDesktopLaunch(token, []string{"--silent"})
		if calls != 1 || got.Relaunched == fail || got.Blocked != nil || !got.Elevated || !got.ProxyCompatible {
			t.Fatalf("relaunch failed=%t: %+v, attempts=%d", fail, got, calls)
		}
	}
}

func TestDesktopRejectsServiceIdentitiesAndUnknownElevation(t *testing.T) {
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinLocalServiceSid, windows.WinNetworkServiceSid} {
		sid, err := windows.CreateWellKnownSid(kind)
		if err != nil || desktopUser(1, sid) {
			t.Fatalf("service SID %v: %v", kind, err)
		}
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || desktopUser(0, user.User.Sid) || !desktopUser(1, user.User.Sid) {
		t.Fatalf("unexpected session gate: %v", err)
	}
	if got := prepareDesktopLaunch(0, nil); got.Blocked == nil || got.Elevated || got.Relaunched {
		t.Fatalf("unverified process became administrator: %+v", got)
	}
}

func TestInteractiveSessionOwnerWithoutExplorer(t *testing.T) {
	if os.Getenv("HYPOMUX_TEST_DESKTOP_SESSION") != "1" {
		t.Skip("requires a signed-in interactive desktop")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := sessionOwnerSID()
	if err != nil || !owner.Equals(user.User.Sid) {
		t.Fatalf("could not verify this session without Explorer: %v", err)
	}
	if same, known := desktopAccountMatches(windows.GetCurrentProcessToken()); !known || !same {
		t.Fatal("wrong desktop account")
	}
}
