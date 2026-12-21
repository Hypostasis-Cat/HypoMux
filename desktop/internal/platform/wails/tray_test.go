package wails

import (
	"errors"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type trayTestWindow struct {
	application.Window
	hidden, shown, focused bool
}

func (w *trayTestWindow) Hide() application.Window { w.hidden = true; return w }
func (w *trayTestWindow) Show() application.Window { w.shown = true; return w }
func (w *trayTestWindow) Focus()                   { w.focused = true }
func (w *trayTestWindow) GetScreen() (*application.Screen, error) {
	return nil, errors.New("no screen in tests")
}

func TestClientShowFocusesMainWindow(t *testing.T) {
	w := &trayTestWindow{}
	host := &DesktopHost{window: w}
	host.Show()
	if !w.focused || !w.shown {
		t.Fatal("show did not reveal the window")
	}
}

type testCloseEvents struct {
	t        *testing.T
	onAck    func(*application.CustomEvent)
	emitted  chan struct{}
	canceled bool
}

func (e *testCloseEvents) On(name string, fn func(*application.CustomEvent)) func() {
	if name != "hypomux:appearance-flushed" || e.onAck != nil {
		e.t.Errorf("unexpected listener: %s", name)
	}
	e.onAck = fn
	return func() { e.onAck = nil }
}

func (e *testCloseEvents) Emit(name string, _ ...any) bool {
	if name != "hypomux:flush-appearance" || e.onAck == nil {
		e.t.Errorf("flush sent before subscribing: %s", name)
	}
	close(e.emitted)
	return e.canceled
}

func TestNativeCloseWaitsForAppearanceAndReleasesListener(t *testing.T) {
	events := &testCloseEvents{t: t, emitted: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		waitForAppearanceFlush(events, 3*time.Second)
		close(done)
	}()
	select {
	case <-events.emitted:
	case <-time.After(time.Second):
		t.Fatal("flush not sent")
	}
	select {
	case <-done:
		t.Fatal("quit before the frontend acknowledged persistence")
	default:
	}
	ack := events.onAck
	ack(nil)
	ack(nil)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not release after acknowledgement")
	}
	if events.onAck != nil {
		t.Fatal("closing retained its event listener")
	}
}

func TestNativeClosePermitsAnUnresponsiveOrCanceledFrontend(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		events := &testCloseEvents{t: t, emitted: make(chan struct{}), canceled: canceled}
		done := make(chan struct{})
		go func() {
			waitForAppearanceFlush(events, 30*time.Millisecond)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("unresponsive window prevented shutdown")
		}
		if events.onAck != nil {
			t.Fatal("timed-out flush retained its event listener")
		}
	}
}

func TestClosingWindowCannotReopenOrRequestExitTwice(t *testing.T) {
	w := &trayTestWindow{}
	host := &DesktopHost{window: w}
	host.closing.Store(true)
	host.ShowStartup()
	host.Show()
	host.Quit()
	host.requestQuit(func() { t.Error("close preference triggered twice") })
	if w.shown || w.focused || w.hidden {
		t.Fatal("a second close or show reached the window")
	}
}
