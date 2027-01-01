package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
)

type canceledPicker struct{ platform.DesktopHost }

func (canceledPicker) OpenJSONFile(string) (string, error) { return "", nil }

func TestDialogLanguageTracksOnlyCurrentSettings(t *testing.T) {
	b := New(agentclient.Application{AgentID: "current"}, canceledPicker{})
	b.rememberLanguage("current", []byte(`{"language":"en"}`))
	b.rememberLanguage("previous", []byte(`{"language":"zh"}`))
	b.rememberLanguage("current", []byte(`{"language":"invalid"}`))
	if got := b.dialogLanguage(); got != "en" {
		t.Fatalf("lost English preference: %s", got)
	}
	b.rememberLanguage("current", []byte(`{"language":"zh"}`))
	if got := b.dialogLanguage(); got != "zh" {
		t.Fatalf("dialog did not switch to Chinese: %s", got)
	}
}

func TestCancelImportDoesNotContactAgentOrReturnReplacement(t *testing.T) {
	bridge := New(agentclient.Application{}, canceledPicker{})
	reply, err := bridge.Invoke("routing.import", "[]")
	if err != nil || reply != "null" {
		t.Fatalf("canceled import returned %q, %v", reply, err)
	}
}

func TestDiscardRepliesFromReplacedBridge(t *testing.T) {
	bridge := New(agentclient.Application{AgentID: "original"}, canceledPicker{})
	bridge.app.Client = agentclient.Client{Dial: func(context.Context) (net.Conn, error) {
		server, conn := net.Pipe()
		go func() {
			defer server.Close()
			var req control.Request
			if err := control.ReadMessage(server, &req); err != nil {
				t.Error(err)
				return
			}
			bridge.mu.Lock()
			bridge.app.AgentID = "replacement"
			bridge.mu.Unlock()
			_ = control.WriteMessage(server, control.Response{
				ID: req.ID, Version: control.Version, AgentID: req.AgentID, Result: json.RawMessage(`{"mode":"tun"}`),
			})
		}()
		return conn, nil
	}}
	got, err := bridge.Invoke("config.get", "[]")
	var remote *control.Error
	if got != "" || !errors.As(err, &remote) || remote.Code != "stale" {
		t.Fatal("accepted settings from a previous Agent", got, err)
	}
}

func TestOnlyInstallerTransfersUseLongerDeadlines(t *testing.T) {
	for _, method := range []string{"update.download", "update.redownload"} {
		if got := invokeTimeout(method); got <= 4*15*time.Minute {
			t.Fatalf("%s expires before the Agent's mirror attempts: %s", method, got)
		}
	}
	for _, method := range []string{"update.progress", "update.install", "update.check", "config.patch", "state.get"} {
		if invokeTimeout(method) != 200*time.Second {
			t.Fatal("changed deadline for", method)
		}
	}
}

func TestCloseWindowReportsExplicitExitEvenIfReplyIsLost(t *testing.T) {
	for _, tc := range []struct {
		config    string
		wantQuits int
	}{
		{`{"close_to_tray":true}`, 0},
		{`{}`, 0},
		{`{"close_to_tray":false}`, 1},
	} {
		t.Run(tc.config, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var quits int
				client := agentclient.Client{Dial: func(context.Context) (net.Conn, error) {
					server, conn := net.Pipe()
					go func() {
						defer server.Close()
						var req control.Request
						if err := control.ReadMessage(server, &req); err != nil {
							t.Error(err)
							return
						}
						switch req.Method {
						case "config.get":
							err := control.WriteMessage(server, control.Response{
								ID: req.ID, Version: control.Version, AgentID: "current", Result: json.RawMessage(tc.config),
							})
							if err != nil {
								t.Error(err)
							}
						case "agent.quit":
							quits++ // The Agent can exit before sending its reply.
						default:
							t.Error("unexpected request", req.Method)
						}
					}()
					return conn, nil
				}}
				requested := CloseWindow(New(agentclient.Application{Client: client, AgentID: "current"}, nil))
				synctest.Wait()
				if requested != (tc.wantQuits == 1) || quits != tc.wantQuits {
					t.Fatalf("requested=%v, agent.quit calls=%d", requested, quits)
				}
			})
		})
	}
}

func TestRepairDialogRequiresMatchingDesktopHandshake(t *testing.T) {
	app := agentclient.Application{AgentID: "repair"}
	hello := control.Hello{AgentID: "repair", Role: control.Desktop, Methods: []string{"hello", "config.get", "agent.show"}}
	if repair, err := ShowRepairIfNeeded(t.Context(), app, hello); repair || err != nil {
		t.Fatal("ordinary desktop was redirected to repair", err)
	}
	hello.Methods = []string{"hello", "agent.show"}
	hello.Role = control.Launcher
	if repair, err := ShowRepairIfNeeded(t.Context(), app, hello); repair || err != nil {
		t.Fatal("launcher capabilities misidentified as a repair desktop", err)
	}
	hello.Role = control.Desktop
	for _, id := range []string{"", "another"} {
		app.AgentID = id
		var remote *control.Error
		repair, err := ShowRepairIfNeeded(t.Context(), app, hello)
		if !repair || !errors.As(err, &remote) || remote.Code != "stale" {
			t.Fatal("unbound or mismatched repair request", id, err)
		}
	}
}

func TestWatchHandsOffToNativeRepairOnlyOnConfirmedInstance(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		name := "repair"
		if replaced {
			name = "replaced before show acknowledgement"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				var shows, handshakes, quits int
				client := agentclient.Client{Dial: func(call context.Context) (net.Conn, error) {
					deadline, bounded := call.Deadline()
					remaining := time.Until(deadline)
					server, conn := net.Pipe()
					go func() {
						defer server.Close()
						var req control.Request
						if err := control.ReadMessage(server, &req); err != nil {
							t.Error(err)
							return
						}
						reply := control.Response{ID: req.ID, Version: control.Version, AgentID: "repair", Result: json.RawMessage("true")}
						switch req.Method {
						case "agent.wait":
							if req.AgentID == "old" {
								return // unexpected disconnect
							}
							if !replaced || req.AgentID != "healthy" {
								t.Error("wait on wrong instance", req.AgentID)
							}
							reply.AgentID = "healthy"
						case "hello":
							handshakes++
							methods := []string{"hello", "agent.show", "config.path", "state.get"}
							if replaced && handshakes > 1 {
								reply.AgentID = "healthy"
								methods = []string{"hello", "agent.wait", "config.get"}
							}
							reply.Result, _ = json.Marshal(control.Hello{
								AgentID: reply.AgentID, Role: control.Desktop, Methods: methods, MaxFrame: control.MaxFrame,
							})
						case "agent.show":
							shows++
							if req.AgentID != "repair" || !bounded || remaining <= 0 || remaining > 2*time.Second {
								t.Error("repair dialog not bound to a short-lived repair session", req.AgentID, remaining)
							}
							if replaced {
								reply.AgentID = "healthy"
							}
						default:
							t.Error("unexpected request on repair handoff", req.Method)
						}
						if err := control.WriteMessage(server, reply); err != nil {
							t.Error(err)
						}
					}()
					return conn, nil
				}}
				bridge := New(agentclient.Application{AgentID: "old", Client: client}, nil)
				Watch(ctx, bridge, func() { quits++ })
				synctest.Wait()
				wantAgent, wantHandshakes := "old", 1
				if replaced {
					wantAgent, wantHandshakes = "healthy", 2
				}
				if ctx.Err() != nil || quits != 1 || shows != 1 || handshakes != wantHandshakes || bridge.current().AgentID != wantAgent {
					t.Fatal(ctx.Err(), quits, shows, handshakes, bridge.current().AgentID)
				}
			})
		})
	}
}
