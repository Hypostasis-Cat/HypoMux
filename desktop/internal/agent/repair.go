package agent

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// Keep the user's exclusive lease and the authenticated pipe while the file
// is being repaired. Never initialize services from the fallback defaults.
func newRepairAgent(host Host, settings *config.Store) *Agent {
	a := &Agent{
		host: host, Settings: settings, router: NewRouter(), repairRequests: make(chan struct{}, 1),
		state: observe.New(observe.EngineSnapshot{Phase: "repair", Reason: settings.StartupError().Error()}),
	}
	a.router.register("agent.ping", get(func() bool { return true }), control.Launcher, control.Desktop)
	a.router.register("agent.show", get(func() bool { a.ShowRepair(); return true }), control.Launcher, control.Desktop)
	a.router.register("agent.quit", get(func() bool { host.Quit(); return true }), control.Launcher, control.Desktop)
	a.router.register("state.get", get(func() observe.EngineSnapshot { return a.State().Snapshot }))
	a.router.register("config.path", get(settings.StartupErrorPath))
	return a
}

func (a *Agent) RepairRequired() bool            { return a.repairRequests != nil }
func (a *Agent) RepairRequests() <-chan struct{} { return a.repairRequests }
func (a *Agent) ShowRepair() {
	select {
	case a.repairRequests <- struct{}{}:
	default:
	}
}
