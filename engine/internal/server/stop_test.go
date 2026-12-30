package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
)

func TestStopRetriesBeforeAllowingRestartOrShutdown(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, testTunMetadata())
	controller := &fakeTunController{stopErr: errors.New("synthetic cleanup failure")}
	s.core = s.newController(controller)
	startTUNPoolForLifecycleTest(t, s)
	activateTestTun(t, s)
	defer s.stopProxy("deferred")
	for attempt := range 2 {
		response := s.stopProxy("stop")
		if response.Error == nil || response.Error.Code != "stop_failed" || !s.status().CleanupPending ||
			s.status().Engine.State != engineRuntime.StateFailed {
			t.Fatalf("stop %d lost failure: %+v, %+v", attempt+1, response, s.status().Engine)
		}
	}
	response := s.startProxy(protocol.Request{ID: "restart", Params: []byte(`{"adapters":[{"name":"a","source_ip":"127.0.0.1"}]}`)})
	if response.Error == nil || response.Error.Code != "invalid_state" {
		t.Fatalf("restart while cleanup pending: %+v", response)
	}
	response, shutdown := s.handle(context.Background(), []byte(`{"protocol":1,"method":"host.shutdown","id":"exit"}`))
	if shutdown || response.Error == nil || response.Error.Code != "stop_failed" {
		t.Fatalf("shutdown acknowledged incomplete cleanup: %+v", response)
	}
	controller.stopErr = nil
	if response = s.stopProxy("retry"); response.Error != nil || s.status().CleanupPending || s.status().Engine.State != engineRuntime.StateStopped {
		t.Fatalf("successful retry: %+v, %+v", response, s.status().Engine)
	}
	_ = s.stopProxy("again")
	if controller.stopCalls != 4 {
		t.Fatalf("stop calls: %d", controller.stopCalls)
	}
	startTUNPoolForLifecycleTest(t, s)
	activateTestTun(t, s)
}

func TestStopOnHostDisconnectReportsCleanupFailure(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, testTunMetadata())
	cause := errors.New("synthetic disconnect cleanup failure")
	controller := &fakeTunController{stopErr: cause}
	s.core = s.newController(controller)
	startTUNPoolForLifecycleTest(t, s)
	activateTestTun(t, s)
	err := s.Run(context.Background())
	controller.stopErr = nil
	defer s.stopProxy("deferred")
	if !errors.Is(err, cause) || s.status().Engine.State != engineRuntime.StateFailed {
		t.Fatalf("disconnect lost cleanup error: %+v, %v", s.status().Engine, err)
	}
}

func TestFailedActivationDoesNotAbandonRollbackOrAllowMaintenance(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, testTunMetadata())
	s.inspectWFP = func(bool) (platform.WFPStatus, error) {
		t.Fatal("WFP operation reached the platform while rollback was pending")
		return platform.WFPStatus{}, nil
	}
	controller := &fakeTunController{activateErr: errors.New("startup failed"), stopErr: errors.New("rollback failed")}
	s.core = s.newController(controller)
	startTUNPoolForLifecycleTest(t, s)
	defer s.stopProxy("deferred")
	s.identity.Elevated = true
	path, digest := managedTunFile(t, "sing-box.json", false)
	response, _ := s.handle(context.Background(), fmt.Appendf(nil, `{"protocol":1,"method":"tun.activate","params":{"config_path":%q,"config_sha256":%q},"id":"activate"}`, path, digest))
	if response.Error == nil || response.Error.Code != "tun_failed" || s.core.Idle() || s.core.Proxy() != nil {
		t.Fatalf("rollback lost resources or retained the pool: %+v", response)
	}
	for _, method := range []string{"mtu.set", "wfp.inspect"} {
		response, _ = s.handle(context.Background(), []byte(`{"protocol":1,"method":"`+method+`","params":{"repair":true},"id":"maintenance"}`))
		if response.Error == nil || response.Error.Code != "engine_running" {
			t.Fatalf("%s during cleanup: %+v", method, response)
		}
	}
	controller.stopErr = nil
	if response = s.stopProxy("retry"); response.Error != nil || !s.core.Idle() {
		t.Fatalf("retry: %+v", response)
	}
}

func TestDuplicateTunActivationLeavesExistingPoolIntact(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, testTunMetadata())
	controller := &fakeTunController{}
	s.core = s.newController(controller)
	startTUNPoolForLifecycleTest(t, s)
	defer s.stopProxy("stop")
	activateTestTun(t, s)
	before := s.core.Snapshot()
	response, _ := s.handle(context.Background(), []byte(`{"protocol":1,"method":"tun.activate","params":{"config_path":"test"},"id":"duplicate"}`))
	if response.Error == nil || response.Error.Code != "invalid_state" || controller.stopCalls != 0 || len(controller.activateConfigs) != 1 || s.core.Snapshot() != before {
		t.Fatalf("duplicate activation changed the live pool: %+v", response)
	}
}
