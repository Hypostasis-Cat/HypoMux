// Package agent is the composition root for the user's long-lived session.
// No endpoint is exported by reflection. Each command has an explicit
// signature and audience independent of the API exposed by Core.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/update"
)

type call func(context.Context, control.Peer, control.Request) (any, error)

// Long polls get separate budgets so a slow UI cannot displace CLI observers
// or consume the transport slots needed to submit a Stop.
func boundedWait(limit int, run call) call {
	return make(waitBudget, limit).wrap(run)
}

type waitBudget chan struct{}

func (slots waitBudget) wrap(run call) call {
	return func(ctx context.Context, peer control.Peer, req control.Request) (any, error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			return run(ctx, peer, req)
		default:
			return nil, control.Failure("busy", "等待请求已达上限，请稍后重试")
		}
	}
}

type route struct {
	run   call
	roles []control.Role
}

type Router struct {
	id              string
	routes          map[string]route
	cliRestrictions func() config.CLIRestrictions
}

func cliDisabled(policy config.CLIRestrictions, method string) bool {
	switch method {
	case "network.start", "network.stop":
		return policy.DisableCLINetwork
	case "network.configure", "scheduling.set":
		return policy.DisableCLIConfigure
	case "diagnostics.probe":
		return policy.DisableCLIProbe
	case "nat.probe":
		return policy.DisableCLINAT
	case "sharing.start", "sharing.stop":
		return policy.DisableCLIHotspot
	}
	return false
}

func NewRouter() *Router {
	r := &Router{id: control.NewID(), routes: make(map[string]route)}
	r.register("hello", func(_ context.Context, p control.Peer, req control.Request) (any, error) {
		if err := params(req); err != nil {
			return nil, err
		}
		hello := control.Hello{AgentID: r.id, Role: p.Role, MaxFrame: control.MaxFrame}
		var policy config.CLIRestrictions
		if p.Role == control.CLI && r.cliRestrictions != nil {
			policy = r.cliRestrictions()
		}
		for method, route := range r.routes {
			if slices.Contains(route.roles, p.Role) {
				if cliDisabled(policy, method) {
					hello.DisabledMethods = append(hello.DisabledMethods, method)
					continue
				}
				hello.Methods = append(hello.Methods, method)
			}
		}
		slices.Sort(hello.DisabledMethods)
		hello.SessionStop = p.Role == control.CLI && slices.Contains(hello.Methods, "network.stop")
		slices.Sort(hello.Methods)
		return hello, nil
	}, control.Desktop, control.CLI, control.MCP, control.Launcher)
	return r
}

func (r *Router) register(method string, fn call, roles ...control.Role) {
	if _, ok := r.routes[method]; ok {
		panic("duplicate control method: " + method)
	}
	if len(roles) == 0 {
		roles = []control.Role{control.Desktop}
	}
	r.routes[method] = route{fn, roles}
}

func (r *Router) Handle(ctx context.Context, p control.Peer, req control.Request) (out control.Response) {
	out = control.Response{Version: control.Version, ID: req.ID, AgentID: r.id}
	if err := req.Validate(); err != nil {
		out.Error = err
		return
	}
	route, ok := r.routes[req.Method]
	if !ok || !slices.Contains(route.roles, p.Role) {
		out.Error = control.Failure("forbidden", "该客户端无权限使用此操作")
		return
	}
	if p.Role == control.CLI && r.cliRestrictions != nil && cliDisabled(r.cliRestrictions(), req.Method) {
		out.Error = control.Failure("forbidden", "桌面端的本地自动化设置已禁用此功能")
		return
	}
	if req.Method != "hello" && (req.AgentID != "" && req.AgentID != r.id) {
		out.Error = control.Failure("stale", "后台已重新启动，请重新核对当前状态")
		return
	}
	if ctx.Err() != nil {
		out.Error = control.Failure("canceled", "调用已取消")
		return
	}
	result, err := route.run(ctx, p, req)
	if err != nil {
		if !errors.As(err, &out.Error) {
			code := "execution"
			switch {
			case errors.Is(err, config.ErrRoutingChanged), errors.Is(err, config.ErrPlanChanged), errors.Is(err, config.ErrProfileChanged), errors.Is(err, update.ErrStale):
				code = "stale"
			case errors.Is(err, update.ErrBusy):
				code = "busy"
			case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
				code = "canceled"
			}
			out.Error = control.Failure(code, err.Error())
		}
		return
	}
	out.Result, err = json.Marshal(result)
	if err != nil {
		out.Error = control.Failure("encoding", "无法编码后台响应")
	}
	return
}

func params(req control.Request, values ...any) error {
	if len(req.Params) != len(values) {
		return control.Failure("invalid", fmt.Sprintf("参数数量错误，预期 %d 项", len(values)))
	}
	for i, dst := range values {
		raw := req.Params[i]
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return control.Failure("invalid", fmt.Sprintf("第 %d 项参数不能为空", i+1))
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return control.Failure("invalid", fmt.Sprintf("第 %d 项参数无效", i+1))
		}
	}
	return nil
}

func get[T any](fn func() T) call { return zero(func() (T, error) { return fn(), nil }) }
func zero[T any](fn func() (T, error)) call {
	return func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		return fn()
	}
}

func one[A, T any](fn func(A) (T, error)) call {
	return func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		var a A
		if err := params(r, &a); err != nil {
			return nil, err
		}
		return fn(a)
	}
}
func two[A, B, T any](fn func(A, B) (T, error)) call {
	return func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		var a A
		var b B
		if err := params(r, &a, &b); err != nil {
			return nil, err
		}
		return fn(a, b)
	}
}
func three[A, B, C, T any](fn func(A, B, C) (T, error)) call {
	return func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		var a A
		var b B
		var c C
		if err := params(r, &a, &b, &c); err != nil {
			return nil, err
		}
		return fn(a, b, c)
	}
}
func four[A, B, C, D, T any](fn func(A, B, C, D) (T, error)) call {
	return func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		var a A
		var b B
		var c C
		var d D
		if err := params(r, &a, &b, &c, &d); err != nil {
			return nil, err
		}
		return fn(a, b, c, d)
	}
}
