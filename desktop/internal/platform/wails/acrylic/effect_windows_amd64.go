//go:build windows && amd64

package acrylic

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows.Graphics.Effects.Interop.h: a read-only GaussianBlur description
// for ICompositor.CreateEffectFactory. This avoids a Win2D redistributable.
var (
	unknownID     = guid("00000000-0000-0000-C000-000000000046")
	inspectableID = guid("AF86E2E0-B12D-4C6A-9C5A-D7AA65101E90")
	graphicsID    = guid("CB51C0CE-8FE6-4636-B202-861FAA07D8F3")
	sourceID      = guid("2D8F9DDC-4339-4EB9-9216-F9DEB75658A2")
	interopID     = guid("2FC57384-A068-44D7-A331-30982FCF7177")
	gaussianID    = guid("1FEB6D69-2FE6-4AC9-8C58-1D7F93E7A6A5")
	liveEffects   sync.Map
)

type effectInterface struct {
	table  *uintptr
	effect *blurEffect
}

type blurEffect struct {
	graphics, interop effectInterface
	refs              atomic.Int32
	pin               runtime.Pinner
	properties        [3]*object
	source            *object
}

func (s *scope) blur(source *object, radius int) *blurEffect {
	values := s.factory("Windows.Foundation.PropertyValue", "629BDBC8-D932-4FF4-96B9-8D96C5C1E858")
	e := &blurEffect{source: source}
	// D2D1_GAUSSIANBLUR_PROP: standard deviation, balanced optimization,
	// hard border. The last one keeps the edges opaque at large radii.
	e.properties[0] = s.get(values, 14, "CreateSingle", uintptr(math.Float32bits(float32(radius))))
	e.properties[1] = s.get(values, 11, "CreateUInt32", 1)
	e.properties[2] = s.get(values, 11, "CreateUInt32", 1)
	if s.err != nil {
		return nil
	}
	e.graphics = effectInterface{&graphicsTable[0], e}
	e.interop = effectInterface{&interopTable[0], e}
	e.refs.Store(1)
	e.pin.Pin(e)
	liveEffects.Store(e, struct{}{})
	source.addRef()
	for _, p := range e.properties {
		p.addRef()
	}
	return e
}

func (o *object) addRef() { syscall.SyscallN(o.vtable[1], o.ptr()) }

func queryEffect(this *effectInterface, id *windows.GUID, out **effectInterface) uintptr {
	switch *id {
	case unknownID, inspectableID, graphicsID, sourceID:
		*out = &this.effect.graphics
	case interopID:
		*out = &this.effect.interop
	default:
		*out = nil
		return 0x80004002 // E_NOINTERFACE
	}
	this.effect.refs.Add(1)
	return 0
}

func releaseEffect(this *effectInterface) uintptr {
	e := this.effect
	n := e.refs.Add(-1)
	if n == 0 {
		e.source.release()
		for _, p := range e.properties {
			p.release()
		}
		e.pin.Unpin()
		liveEffects.Delete(e)
	}
	return uintptr(n)
}

var (
	query         = windows.NewCallback(queryEffect)
	addRef        = windows.NewCallback(func(this *effectInterface) uintptr { return uintptr(this.effect.refs.Add(1)) })
	release       = windows.NewCallback(releaseEffect)
	graphicsTable = [...]uintptr{
		query, addRef, release,
		windows.NewCallback(func(_ uintptr, count *uint32, ids *uintptr) uintptr { *count = 0; *ids = 0; return 0 }),
		windows.NewCallback(func(_ uintptr, name *uintptr) uintptr { *name = 0; return 0 }),
		windows.NewCallback(func(_ uintptr, trust *int32) uintptr { *trust = 0; return 0 }),
		windows.NewCallback(func(_ uintptr, name *uintptr) uintptr { *name = 0; return 0 }),
		windows.NewCallback(func(_, _ uintptr) uintptr { return 0x80004001 }),
	}
	interopTable = [...]uintptr{
		query, addRef, release,
		windows.NewCallback(func(_ uintptr, id *windows.GUID) uintptr { *id = gaussianID; return 0 }),
		windows.NewCallback(func(_, _, _, _ uintptr) uintptr { return 0x80070057 }), // no named animation properties
		windows.NewCallback(func(_ uintptr, count *uint32) uintptr { *count = 3; return 0 }),
		windows.NewCallback(func(this *effectInterface, index uint32, out **object) uintptr {
			if index >= 3 {
				*out = nil
				return 0x8000000B
			}
			*out = this.effect.properties[index]
			(*out).addRef()
			return 0
		}),
		windows.NewCallback(func(this *effectInterface, index uint32, out **object) uintptr {
			if index != 0 {
				*out = nil
				return 0x8000000B
			}
			*out = this.effect.source
			(*out).addRef()
			return 0
		}),
		windows.NewCallback(func(_ uintptr, count *uint32) uintptr { *count = 1; return 0 }),
	}
)
