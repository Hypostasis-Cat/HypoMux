//go:build windows

package startup

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A signed-in administrator can own a desktop. A Windows service must
// never become the interactive Agent or touch a service profile's proxy.
func checkDesktopUser(token windows.Token) error {
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		return fmt.Errorf("无法核对 Windows 登录会话：%w", err)
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("无法核对 Windows 账户：%w", err)
	}
	if !desktopUser(session, user.User.Sid) {
		return errors.New("请在已登录的 Windows 桌面中启动 HypoMux")
	}
	return nil
}

func desktopUser(session uint32, sid *windows.SID) bool {
	return session != 0 && sid != nil &&
		!sid.IsWellKnown(windows.WinLocalSystemSid) &&
		!sid.IsWellKnown(windows.WinLocalServiceSid) &&
		!sid.IsWellKnown(windows.WinNetworkServiceSid)
}

// CheckProxyRecovery covers entry points that run before Agent startup.
// It never relaunches, edits startup tasks or switches to another user.
func CheckProxyRecovery() error {
	token := windows.GetCurrentProcessToken()
	elevated, err := TokenElevation(token)
	if err != nil {
		return err
	}
	if !elevated {
		return nil
	}
	if err := checkDesktopUser(token); err != nil {
		return err
	}
	if same, _ := desktopAccountMatches(token); !same {
		return errors.New("无法确认当前账户是桌面登录用户，已保留系统代理设置")
	}
	return nil
}

// Querying the shell owner requires less access than duplicating its token.
// When a shell has not started yet (or has been replaced), use the account
// reported by Windows for this exact login session. Never trust USERNAME.
func desktopAccountMatches(token windows.Token) (same, known bool) {
	shell, same, _, err := queryShellToken(token, windows.TOKEN_QUERY)
	if err == nil {
		shell.Close()
		return same, true
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return false, false
	}
	owner, err := querySessionOwner()
	if err != nil || owner == nil {
		return false, false
	}
	return owner.Equals(user.User.Sid), true
}

var querySessionInformation = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

func sessionOwnerSID() (*windows.SID, error) {
	const (
		wtsUserName   = 5
		wtsDomainName = 7
	)
	if err := querySessionInformation.Find(); err != nil {
		return nil, err
	}
	name, err := sessionText(wtsUserName)
	if err != nil {
		return nil, err
	}
	domain, err := sessionText(wtsDomainName)
	if err != nil {
		return nil, err
	}
	sid, _, kind, err := windows.LookupSID("", domain+`\`+name)
	if err != nil {
		return nil, err
	}
	if kind != windows.SidTypeUser {
		return nil, errors.New("session owner is not a user account")
	}
	return sid, nil
}

func sessionText(class uintptr) (string, error) {
	const currentSession = 0xffffffff
	var buf *uint16
	var size uint32
	ok, _, err := querySessionInformation.Call(0, currentSession, class,
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return "", err
	}
	if buf == nil {
		return "", errors.New("missing session information")
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	if size < 2 || size%2 != 0 || size > 65536 {
		return "", errors.New("invalid session information length")
	}
	value := windows.UTF16ToString(unsafe.Slice(buf, size/2))
	if value == "" || strings.Contains(value, `\`) {
		return "", errors.New("invalid session account component")
	}
	return value, nil
}
