//go:build windows

package services

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// One process-wide callback, never a Go pointer in Windows callback context.
// The callback only wakes the monitor; enumeration and recovery run outside
// the OS notification thread. The polling path remains available on failure.
var bindingSinks sync.Map
var nextBindingSink atomic.Uintptr
var bindingCallback = windows.NewCallback(func(id, row, kind uintptr) uintptr {
	if v, ok := bindingSinks.Load(id); ok {
		select {
		case v.(chan struct{}) <- struct{}{}:
		default:
		}
	}
	return 0
})

func subscribeBindingChanges() (<-chan struct{}, func()) {
	events := make(chan struct{}, 1)
	id := nextBindingSink.Add(1)
	bindingSinks.Store(id, events)
	var handles []uintptr
	cancel := iphlpapiDLL.NewProc("CancelMibChangeNotify2")
	if cancel.Find() == nil {
		for _, name := range []string{"NotifyIpInterfaceChange", "NotifyUnicastIpAddressChange"} {
			proc := iphlpapiDLL.NewProc(name)
			if proc.Find() != nil {
				continue
			}
			var handle uintptr
			if result, _, _ := proc.Call(windows.AF_UNSPEC, bindingCallback, id, 0, uintptr(unsafe.Pointer(&handle))); result == 0 {
				handles = append(handles, handle)
			}
		}
	}
	return events, func() {
		bindingSinks.Delete(id)
		for _, handle := range handles {
			cancel.Call(handle)
		}
	}
}
