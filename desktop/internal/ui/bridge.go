// Package ui contains the non-privileged WebView boundary. It imports no
// network or Core implementation. Even rule backups travel as content.
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

type Bridge struct {
	mu       sync.RWMutex
	app      agentclient.Application
	desktop  platform.DesktopHost
	language string
}

func New(app agentclient.Application, desktop platform.DesktopHost) *Bridge {
	return &Bridge{app: app, desktop: desktop, language: platform.DefaultLanguage()}
}

func (b *Bridge) dialogLanguage() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.language
}

// Reuse the preference already returned to the UI. Opening or cancelling a
// local file picker must not require a separate call to the Agent.
func (b *Bridge) rememberLanguage(agentID string, payload []byte) {
	var settings struct {
		Language string `json:"language"`
	}
	if json.Unmarshal(payload, &settings) != nil || (settings.Language != "en" && settings.Language != "zh") {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.app.AgentID == agentID {
		b.language = settings.Language
	}
}

func (b *Bridge) current() agentclient.Application {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.app
}

// Only transfers outlive the standard command deadline. Allow the Agent's
// bounded mirror attempts (up to four at 15 minutes each) plus verification.
// The underlying Agent job remains independent of this connection.
func invokeTimeout(method string) time.Duration {
	switch method {
	case "update.download", "update.redownload":
		return 65 * time.Minute
	default:
		return 200 * time.Second
	}
}

func (b *Bridge) Invoke(method string, raw string) (string, error) {
	if len(raw) > control.MaxMessage {
		return "", control.ErrTooLarge
	}
	var args []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), invokeTimeout(method))
	defer cancel()
	app := b.current()
	request := control.Request{ID: control.NewID(), Version: control.Version, Method: method, Params: args}
	if method == "network.start" || method == "network.stop" {
		op, err := app.Run(ctx, request, true)
		if err != nil {
			return "", err
		}
		if app.AgentID != b.current().AgentID {
			return "", control.Failure("stale", "后台已更换，请重新核对运行状态")
		}
		return string(op.Result), nil
	}
	if method == "routing.import" {
		path, err := b.desktop.OpenJSONFile(b.dialogLanguage())
		if err != nil {
			return "", err
		}
		if path == "" {
			// Cancellation is distinct from importing an empty rule set.
			return "null", nil
		}
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		content, err := io.ReadAll(io.LimitReader(file, control.MaxMessage+1))
		_ = file.Close()
		if err != nil {
			return "", err
		}
		if len(content) > control.MaxMessage {
			return "", control.ErrTooLarge
		}
		request, err = control.NewRequest("routing.import", string(content))
		if err != nil {
			return "", err
		}
	}
	payload, err := app.Invoke(ctx, request)
	if err != nil {
		return "", err
	}
	// A response can be valid for the request's pinned instance but obsolete
	// for the UI if Watch reconnected while the old connection was draining.
	if app.AgentID != b.current().AgentID {
		return "", control.Failure("stale", "后台已更换，请重新核对运行状态")
	}
	switch method {
	case "config.get", "config.patch", "config.import", "config.rollback":
		b.rememberLanguage(app.AgentID, payload)
	case "routing.export", "diagnostics.export":
		var content string
		if err = json.Unmarshal(payload, &content); err != nil {
			return "", err
		}
		path, err := b.save(method, content)
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(path)
		return string(encoded), err
	case "diagnostics.directory":
		var path string
		if err = json.Unmarshal(payload, &path); err != nil {
			return "", err
		}
		if err = b.desktop.OpenDirectory(path); err != nil {
			return "", err
		}
		return "null", nil
	}
	return string(payload), nil
}

func (b *Bridge) save(method, content string) (string, error) {
	var path, ext string
	var err error
	if method == "routing.export" {
		ext = ".json"
		path, err = b.desktop.SaveJSONFile(b.dialogLanguage(), "hypomux-rules.json")
	} else {
		ext = ".log"
		path, err = b.desktop.SaveTextFile(b.dialogLanguage(), "hypomux-support.log")
	}
	if err != nil || path == "" {
		return "", err
	}
	if filepath.Ext(path) == "" {
		path += ext
	}
	if err = storage.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("导出失败：%w", err)
	}
	return path, nil
}

// ShowRepairIfNeeded handles the native repair-only Agent before a new
// WebView is created or an existing bridge is rebound. Keep the request
// pinned to this handshake in case a healthy Agent replaces it meanwhile.
func ShowRepairIfNeeded(parent context.Context, app agentclient.Application, hello control.Hello) (bool, error) {
	if hello.Role != control.Desktop || !slices.Contains(hello.Methods, "agent.show") || slices.Contains(hello.Methods, "config.get") {
		return false, nil
	}
	if app.AgentID == "" || app.AgentID != hello.AgentID {
		return true, control.Failure("stale", "后台已更换，请重新连接")
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	request, _ := control.NewRequest("agent.show")
	_, err := app.Invoke(ctx, request)
	return true, err
}

// Watch detects an explicit background quit separately from an unexpected
// disconnection. Never replay a network or configuration change on reconnect.
func Watch(ctx context.Context, b *Bridge, quit func()) {
	for ctx.Err() == nil {
		app := b.current()
		wait, cancel := context.WithTimeout(ctx, 20*time.Second)
		r, _ := control.NewRequest("agent.wait")
		result, err := app.Invoke(wait, r)
		cancel()
		var remote *control.Error
		if (err == nil && string(result) == "true") || (errors.As(err, &remote) && remote.Code == "closing") {
			quit()
			return
		}
		if err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		try, done := context.WithTimeout(ctx, 3*time.Second)
		next, hello, err := agentclient.Connect(try, app.Client)
		done()
		if err != nil {
			continue
		}
		if repair, err := ShowRepairIfNeeded(ctx, next, hello); repair {
			if err != nil {
				// Keep the old UI until a fresh handshake succeeds.
				continue
			}
			quit()
			return
		}
		b.mu.Lock()
		b.app = next
		b.mu.Unlock()
	}
}

// CloseWindow returns whether the preference requested a full Agent quit.
// An unanswered quit must still take precedence over a queued window reopen.
func CloseWindow(b *Bridge) (quitRequested bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	app := b.current()
	r, _ := control.NewRequest("config.get")
	raw, err := app.Invoke(ctx, r)
	var config struct {
		CloseToTray *bool `json:"close_to_tray"`
	}
	if err != nil || json.Unmarshal(raw, &config) != nil || config.CloseToTray == nil || *config.CloseToTray {
		return false
	}
	q, _ := control.NewRequest("agent.quit")
	_, _ = app.Invoke(ctx, q)
	return true
}
