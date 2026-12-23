package wails

import (
	"errors"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type trayTestWindow struct {
	application.Window
	hidden, focused bool
	shows           int
}

func testDesktopHost(w application.Window) *DesktopHost {
	return &DesktopHost{window: w, onMain: func(fn func()) { fn() }}
}

func (w *trayTestWindow) Hide() application.Window { w.hidden = true; return w }
func (w *trayTestWindow) Show() application.Window { w.shows++; return w }
func (w *trayTestWindow) Focus()                   { w.focused = true }
func (w *trayTestWindow) GetScreen() (*application.Screen, error) {
	return nil, errors.New("no screen in tests")
}

func TestClientShowFocusesMainWindow(t *testing.T) {
	w := &trayTestWindow{}
	host := testDesktopHost(w)
	host.Show()
	if !w.focused || w.shows != 1 {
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

func TestActivationDuringClose(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		activate, agentQuit, quitOnClose bool
		wantShows                        int
	}{
		{name: "repeated activation", activate: true, wantShows: 1},
		{name: "startup fallback only"},
		{name: "tray exit overrides activation", activate: true, agentQuit: true},
		{name: "stop and quit overrides activation", activate: true, quitOnClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &trayTestWindow{}
			host := testDesktopHost(w)
			host.closing = true
			events := &testCloseEvents{t: t, emitted: make(chan struct{})}
			done := make(chan struct{})
			var calls, quits int
			go func() {
				defer close(done)
				host.finishClose(events, func() bool {
					calls++
					return tc.quitOnClose
				}, func() { quits++ })
			}()
			<-events.emitted
			host.ShowStartup()
			if tc.activate {
				for range 10 {
					host.Show()
				}
			}
			if tc.agentQuit {
				host.Quit()
			}
			host.requestQuit(func() bool { t.Error("close preference triggered twice"); return false })
			if w.shows != 0 || w.focused || w.hidden {
				t.Fatal("a second close or show reached the window before persistence")
			}
			events.onAck(nil)
			<-done
			wantCalls := 1
			if tc.agentQuit {
				wantCalls = 0
			}
			if calls != wantCalls {
				t.Fatalf("close preference called %d times", calls)
			}
			if tc.wantShows == 1 {
				host.ShowStartup()
				if w.shows != 1 || !w.focused || quits != 0 || host.closing || host.reopen {
					t.Fatal("activation was lost, repeated or left the window closing")
				}
				// The activation belongs to just this close, not a later one.
				host.closing = true
				next := &testCloseEvents{t: t, canceled: true, emitted: make(chan struct{})}
				host.finishClose(next, func() bool { return false }, func() { quits++ })
			}
			host.Show()
			if quits != 1 || w.shows != tc.wantShows {
				t.Fatalf("quits=%d shows=%d", quits, w.shows)
			}
		})
	}
}

func TestActivationWhileHiddenWaitingForClosePreference(t *testing.T) {
	w := &trayTestWindow{}
	host := testDesktopHost(w)
	host.closing = true
	events := &testCloseEvents{t: t, canceled: true, emitted: make(chan struct{})}
	reading, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		host.finishClose(events, func() bool {
			close(reading)
			<-resume
			return false
		}, func() { t.Error("quit despite an activation during config.get") })
	}()
	<-reading
	host.Show()
	if !w.hidden || w.shows != 0 {
		t.Error("expected the window to remain hidden until the preference was known")
	}
	close(resume)
	<-done
	if w.shows != 1 || !w.focused || host.closing || host.quitting.Load() {
		t.Fatal("the hidden window did not return to normal operation")
	}
}
