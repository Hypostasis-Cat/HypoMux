package main

import (
	"context"
	"errors"
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agent"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/controlapi"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/tray"
)

var errRetryProfile = errors.New("retry profile load")

// A retry goes through ordinary election and validation with silent login
// disabled. Neither seeing nor dismissing the dialog can start a session.
func runProfileRepair(parent, exit context.Context, listener net.Listener, a *agent.Agent, quit <-chan struct{}, interactive bool) error {
	ctx, cancel := context.WithCancel(parent)
	server := controlapi.Server{Listener: listener, Handler: a, Identify: controlapi.Identify}
	ended := make(chan error, 2)
	english := platform.DefaultLanguage() == "en"
	go func() { ended <- server.Serve(ctx) }()
	go func() {
		ended <- tray.Run(ctx, tray.Actions{
			Current: func() tray.Status { return tray.Status{Phase: "repair", English: english} },
			Show:    a.ShowRepair, Command: func(bool) { a.ShowRepair() },
			Quit: cancel, EndSession: cancel,
		})
	}()
	remaining := 2
	defer func() {
		cancel()
		_ = a.Close()
		for range remaining {
			<-ended
		}
	}()
	if interactive {
		a.ShowRepair()
	}
	var dialog chan bool
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-exit.Done():
			return nil
		case <-quit:
			return nil
		case err := <-ended:
			remaining--
			return err
		case <-a.RepairRequests():
			if dialog == nil {
				dialog = make(chan bool, 1)
				go func(result chan<- bool) {
					result <- platform.PromptProfileRepair(a.Settings.StartupErrorPath(), a.Settings.StartupError())
				}(dialog)
			}
		case retry := <-dialog:
			dialog = nil
			if retry && ctx.Err() == nil && exit.Err() == nil {
				return errRetryProfile
			}
		}
	}
}
