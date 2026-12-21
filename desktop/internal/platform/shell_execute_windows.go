//go:build windows

package platform

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

// ShellExecuteInfo is the Unicode SHELLEXECUTEINFOW layout. The caller owns
// the returned process handle when SEE_MASK_NOCLOSEPROCESS was requested.
type ShellExecuteInfo struct {
	Size        uint32
	Mask        uint32
	Window      windows.Handle
	Verb        *uint16
	File        *uint16
	Parameters  *uint16
	Directory   *uint16
	Show        int32
	Instance    windows.Handle
	IDList      uintptr
	Class       *uint16
	ClassKey    windows.Handle
	HotKey      uint32
	IconMonitor windows.Handle
	Process     windows.Handle
}

func (info *ShellExecuteInfo) Execute() error {
	info.Size = uint32(unsafe.Sizeof(*info))
	result, _, err := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(info)))
	if result == 0 {
		return err
	}
	return nil
}
