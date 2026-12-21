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
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

type Bridge struct {
	mu      sync.RWMutex
	app     agentclient.Application
	desktop platform.DesktopHost
}

func New(app agentclient.Application, desktop platform.DesktopHost) *Bridge {
	return &Bridge{app: app, desktop: desktop}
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
		return string(op.Result), nil
	}
	if method == "routing.import" {
		path, err := b.desktop.OpenJSONFile("导入 HypoMux 分流规则")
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
	switch method {
	case "routing.export", "diagnostics.export":
		var content string
		if err = json.Unmarshal(payload, &content); err != nil {
			return "", err
		}
		path, err := b.save(method, content)
		if err != nil {
			return "", err
		}
		payload, err = json.Marshal(path)
	case "diagnostics.directory":
		var path string
		if err = json.Unmarshal(payload, &path); err != nil {
			return "", err
		}
		if err = b.desktop.OpenDirectory(path); err != nil {
			return "", err
		}
		payload = json.RawMessage("null")
	}
	return string(payload), err
}

func (b *Bridge) save(method, content string) (string, error) {
	var path, ext string
	var err error
	if method == "routing.export" {
		ext = ".json"
		path, err = b.desktop.SaveJSONFile("导出 HypoMux 分流规则", "hypomux-rules.json")
	} else {
		ext = ".log"
		path, err = b.desktop.SaveTextFile("导出 HypoMux 诊断日志", "hypomux-support.log")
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

// Watch detects an explicit background quit separately from an unexpected
// disconnection. Only reads are retried. Never replay a mutation on reconnect.
func Watch(ctx context.Context, b *Bridge, quit func()) {
	for ctx.Err() == nil {
		app := b.current()
		wait, cancel := context.WithTimeout(ctx, 20*time.Second)
		r, _ := control.NewRequest("agent.wait")
		result, err := app.Invoke(wait, r)
		cancel()
		var remote *control.Error
		if string(result) == "true" || (errors.As(err, &remote) && remote.Code == "closing") {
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
		next, _, err := agentclient.Connect(try, app.Client)
		done()
		if err == nil {
			b.mu.Lock()
			b.app = next
			b.mu.Unlock()
		}
	}
}

// CloseWindow sends an explicit quit only for the corresponding preference.
// If the Agent is unreachable the window can still close locally.
func CloseWindow(b *Bridge) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	app := b.current()
	r, _ := control.NewRequest("config.get")
	raw, err := app.Invoke(ctx, r)
	var config struct {
		CloseToTray *bool `json:"close_to_tray"`
	}
	if err != nil || json.Unmarshal(raw, &config) != nil || config.CloseToTray == nil || *config.CloseToTray {
		return
	}
	q, _ := control.NewRequest("agent.quit")
	_, _ = app.Invoke(ctx, q)
}
