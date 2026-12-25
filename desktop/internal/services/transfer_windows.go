//go:build windows

package services

import (
	"golang.org/x/sys/windows"
	"os"
)

func privatePartial(f *os.File) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1
}
func transferDirectory() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}
func publishDownload(part, output string) error {
	// Keep Windows' Internet zone marker, even for extensionless downloads.
	if err := os.WriteFile(part+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600); err != nil {
		return err
	}
	src, err := windows.UTF16PtrFromString(part)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(output)
	if err != nil {
		return err
	}
	// MoveFile without REPLACE_EXISTING is atomic and never overwrites a user's file.
	return windows.MoveFile(src, dst)
}
