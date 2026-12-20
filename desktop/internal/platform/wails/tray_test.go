package wails

import (
	"errors"
	"testing"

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
