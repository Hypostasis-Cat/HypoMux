//go:build windows && amd64

package acrylic

import (
	"errors"
	"syscall"
	"unsafe"
)

// Layer is owned by the Wails UI thread. The desktop target is below the
// WebView2 child, so Windows only blurs the background, never the UI pixels.
type Layer struct {
	queue, compositor, target, sprite, hostBrush *object
}

func (l *Layer) initialize(hwnd uintptr) error {
	if hwnd == 0 {
		return errors.New("window not ready")
	}
	var s scope
	defer s.close()
	// The Wails thread already pumps Win32 messages. Reuse its dispatcher
	// when one exists, or create a current-thread dispatcher without a new STA.
	if l.queue == nil {
		factory := s.factory("Windows.System.DispatcherQueue", "A96D83D7-9371-4517-9245-D0824AC12C74")
		if s.err != nil {
			return s.err
		}
		var queue *object
		hr, _, _ := syscall.SyscallN(factory.vtable[6], factory.ptr(), uintptr(unsafe.Pointer(&queue)))
		if err := hresult("GetForCurrentThread", hr); err != nil {
			return err
		}
		if queue == nil {
			opts := [3]uint32{12, 2, 0}
			hr, _, _ = createQueue.Call(uintptr(unsafe.Pointer(&opts)), uintptr(unsafe.Pointer(&queue)))
			if err := hresult("CreateDispatcherQueueController", hr); err != nil {
				return err
			}
		}
		l.queue = queue
	}

	name := s.hstring("Windows.UI.Composition.Compositor")
	if s.err != nil {
		return s.err
	}
	var instance *object
	hr, _, _ := activate.Call(name, uintptr(unsafe.Pointer(&instance)))
	s.keep("RoActivateInstance", instance, hr)
	compositor := s.query(instance, "B403CA50-7F8C-4E83-985F-CC45060036D8") // ICompositor
	desktop := s.query(instance, "29E691FA-4567-4DCA-B319-D0F207EB6807")    // ICompositorDesktopInterop
	window := s.get(desktop, 3, "CreateDesktopWindowTarget", hwnd, 0)
	target := s.query(window, "A1BEA8BA-D726-4663-8129-6B5E7927FFA6") // ICompositionTarget

	v3 := s.query(instance, "C9DD8EF0-6EB1-4E3C-A658-675D9C64D4AB") // ICompositor3
	host := s.get(v3, 6, "CreateHostBackdropBrush")
	brush := s.query(host, "AB0D7608-30C0-40E9-B568-B60A6BD1FB46") // ICompositionBrush
	sprite := s.get(compositor, 22, "CreateSpriteVisual")
	visual2 := s.query(sprite, "3052B611-56C3-4C3E-8BF3-F6E1AD473F06")
	// The x64 ABI packs Vector2{1,1} into a single 64-bit parameter.
	// Relative sizing follows client bounds even during live resize / DPI changes.
	s.set(visual2, 11, "put_RelativeSizeAdjustment", 0x3f8000003f800000)
	if s.err != nil {
		return s.err
	}
	for _, obj := range []*object{compositor, target, sprite, brush} {
		obj.addRef()
	}
	l.compositor, l.target, l.sprite, l.hostBrush = compositor, target, sprite, brush
	return nil
}

func (l *Layer) Show(hwnd uintptr, radius int) error {
	if l.target == nil {
		if err := l.initialize(hwnd); err != nil {
			return err
		}
	}
	var s scope
	defer s.close()
	const compositionBrush = "AB0D7608-30C0-40E9-B568-B60A6BD1FB46"
	paramFactory := s.factory("Windows.UI.Composition.CompositionEffectSourceParameter", "B3D9F276-ABA3-4724-ACF3-D0397464DB1C")
	name := s.hstring("Backdrop")
	param := s.get(paramFactory, 6, "CreateEffectSourceParameter", name)
	source := s.get(param, 0, "IGraphicsEffectSource", uintptr(unsafe.Pointer(&sourceID)))
	effect := s.blur(source, radius)
	if s.err != nil {
		return s.err
	}
	defer releaseEffect(&effect.graphics)
	factory := s.get(l.compositor, 11, "CreateEffectFactory", uintptr(unsafe.Pointer(&effect.graphics)))
	brush := s.get(factory, 6, "CreateBrush")
	s.set(brush, 7, "SetSourceParameter", name, l.hostBrush.ptr())
	base := s.query(brush, compositionBrush)
	s.set(l.sprite, 7, "put_Brush", base.ptr())
	visual := s.query(l.sprite, "117E202D-A859-4C89-873B-C2AA566788E3")
	s.set(l.target, 7, "put_Root", visual.ptr())
	return s.err
}

func (l *Layer) Hide() {
	if l.target == nil {
		return
	}
	var s scope
	s.set(l.target, 7, "put_Root", 0)
	s.set(l.sprite, 7, "put_Brush", 0)
}

func (l *Layer) Close() {
	l.Hide()
	l.sprite.release()
	l.hostBrush.release()
	l.target.release()
	l.compositor.release()
	l.queue.release()
	*l = Layer{}
}
