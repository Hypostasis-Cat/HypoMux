// Package systemproxy owns the user proxy transaction and recovery journal.
package systemproxy

import (
	"crypto/rand"
	"errors"
	"sync"
)

const GuardArgument = "--watch-proxy-owner"

// A Guard protects a single claim, even across helper replacement. Only the
// owning Agent may disarm it, after Windows settings have been restored.
type Guard struct {
	owner   string
	done    chan struct{}
	dismiss func()
	once    sync.Once
}

func Arm() (*Guard, error)              { return arm(rand.Text()) }
func (g *Guard) Rearm() (*Guard, error) { return arm(g.owner) }
func (g *Guard) Done() <-chan struct{}  { return g.done }
func (g *Guard) Dismiss()               { g.once.Do(g.dismiss) }

func (g *Guard) Check() error {
	select {
	case <-g.done:
		return errors.New("系统代理恢复助手意外退出")
	default:
		return nil
	}
}

func (g *Guard) TakeOver(httpPort, socksPort int) error {
	if err := g.Check(); err != nil {
		return err
	}
	if err := enableSystemProxy(g.owner, httpPort, socksPort); err != nil {
		return err
	}
	return g.Check()
}

// Restore only the claim made under this guard. Keep protection armed on
// failure, so manual retry and Agent loss can still recover the journal.
func (g *Guard) Restore() (string, error) {
	notice, err := restoreForOwner(g.owner)
	if err == nil {
		g.Dismiss()
	}
	return notice, err
}
