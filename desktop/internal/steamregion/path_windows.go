package steamregion

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func installDir() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	root, _, err := k.GetStringValue("SteamPath")
	if err != nil || len(root) < 3 || root[1] != ':' || (root[2] != '\\' && root[2] != '/') {
		return ""
	}
	drive, err := windows.UTF16PtrFromString(root[:2] + `\`)
	if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return ""
	}
	return root
}
