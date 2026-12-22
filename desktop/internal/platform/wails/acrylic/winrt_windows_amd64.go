//go:build windows && amd64

// Package acrylic renders a window backdrop below WebView2. It uses the
// Windows SDK ABI directly so the desktop build stays CGO-free.
package acrylic

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase      = windows.NewLazySystemDLL("combase.dll")
	activate     = combase.NewProc("RoActivateInstance")
	getFactory   = combase.NewProc("RoGetActivationFactory")
	createString = combase.NewProc("WindowsCreateString")
	deleteString = combase.NewProc("WindowsDeleteString")
	createQueue  = windows.NewLazySystemDLL("CoreMessaging.dll").NewProc("CreateDispatcherQueueController")
)

func guid(id string) windows.GUID {
	g, err := windows.GUIDFromString("{" + id + "}")
	if err != nil {
		panic(err)
	} // SDK constants only
	return g
}

func hresult(op string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s failed (HRESULT 0x%08X)", op, uint32(hr))
	}
	return nil
}

type object struct{ vtable *[32]uintptr }

func (o *object) ptr() uintptr { return uintptr(unsafe.Pointer(o)) }
func (o *object) release() {
	if o != nil {
		syscall.SyscallN(o.vtable[2], o.ptr())
	}
}

// A scope owns the temporary COM references for one operation. The visual
// tree retains its own references to brushes, sources, and attached visuals.
type scope struct {
	refs    []*object
	strings []uintptr
	err     error
}

func (s *scope) close() {
	for i := len(s.refs) - 1; i >= 0; i-- {
		s.refs[i].release()
	}
	for _, str := range s.strings {
		deleteString.Call(str)
	}
}

func (s *scope) hstring(value string) uintptr {
	if s.err != nil {
		return 0
	}
	u, err := windows.UTF16FromString(value)
	if err != nil {
		s.err = err
		return 0
	}
	var str uintptr
	hr, _, _ := createString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&str)))
	s.err = hresult("WindowsCreateString", hr)
	if s.err == nil {
		s.strings = append(s.strings, str)
	}
	return str
}

func (s *scope) keep(name string, obj *object, hr uintptr) *object {
	s.err = hresult(name, hr)
	if s.err == nil {
		if obj == nil {
			s.err = fmt.Errorf("%s returned no object", name)
			return nil
		}
		s.refs = append(s.refs, obj)
	}
	return obj
}

func (s *scope) factory(name, iid string) *object {
	str := s.hstring(name)
	if s.err != nil {
		return nil
	}
	var obj *object
	id := guid(iid)
	hr, _, _ := getFactory.Call(str, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&obj)))
	return s.keep(name, obj, hr)
}

//go:uintptrescapes
func (s *scope) get(obj *object, slot int, name string, args ...uintptr) *object {
	if s.err != nil {
		return nil
	}
	var out *object
	// The output pointer is appended to a variadic argument slice before
	// SyscallN. Keep the cell stable even during a reentrant COM callback.
	var pin runtime.Pinner
	pin.Pin(&out)
	defer pin.Unpin()
	params := append([]uintptr{obj.ptr()}, args...)
	hr, _, _ := syscall.SyscallN(obj.vtable[slot], append(params, uintptr(unsafe.Pointer(&out)))...)
	return s.keep(name, out, hr)
}

func (s *scope) query(obj *object, iid string) *object {
	id := guid(iid)
	return s.get(obj, 0, "QueryInterface "+iid, uintptr(unsafe.Pointer(&id)))
}

func (s *scope) set(obj *object, slot int, name string, args ...uintptr) {
	if s.err != nil {
		return
	}
	hr, _, _ := syscall.SyscallN(obj.vtable[slot], append([]uintptr{obj.ptr()}, args...)...)
	s.err = hresult(name, hr)
}
