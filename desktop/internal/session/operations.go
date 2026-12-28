// Package session owns accepted network commands. A network operation survives
// the client that requested it. Repetition is safe within a running Agent.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type Operation = control.Operation

type Action func(context.Context) (any, error)
type task struct {
	op     Operation
	key    string
	owner  control.Role
	cancel context.CancelFunc
	done   chan struct{}
}

type Manager struct {
	mu      sync.Mutex
	tasks   map[string]*task
	history []string
	active  *task
	closed  bool
	changed func()
}

func New(changed func()) *Manager {
	return &Manager{tasks: make(map[string]*task), changed: changed}
}

func (m *Manager) notify() {
	if m.changed != nil {
		m.changed()
	}
}

func fingerprint(r control.Request) string {
	// Only the small, normalized network commands are recorded. Secrets, raw
	// diagnostic files and installer paths must never be part of these tasks.
	b, _ := json.Marshal(r.Params)
	return r.Method + " " + string(b)
}

func (m *Manager) Lookup(owner control.Role, r control.Request) (Operation, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return lookup(m.tasks[r.ID], owner, r)
}

func lookup(t *task, owner control.Role, r control.Request) (Operation, bool, error) {
	if t == nil {
		return Operation{}, false, nil
	}
	if t.owner != owner || t.key != fingerprint(r) {
		return Operation{}, true, control.Failure("conflict", "操作标识已被用于其他请求")
	}
	return t.op, true, nil
}

// Submit linearizes the requested intent before starting the goroutine.
// Stop cancels a pending start and waits for its compensation. It cannot
// overtake that cleanup and then let a delayed start revive the session.
func (m *Manager) Submit(owner control.Role, r control.Request, action Action) (Operation, error) {
	m.mu.Lock()
	if op, ok, err := lookup(m.tasks[r.ID], owner, r); ok {
		m.mu.Unlock()
		return op, err
	}
	if m.closed {
		m.mu.Unlock()
		return Operation{}, control.Failure("closing", "后台正在退出")
	}
	var prior <-chan struct{}
	if active := m.active; active != nil {
		if r.Method != "network.stop" || active.op.Method == "network.stop" {
			m.mu.Unlock()
			return Operation{}, control.Failure("busy", "另一项网络操作正在执行")
		}
		active.cancel()
		prior = active.done
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{
		op:  Operation{ID: r.ID, Method: r.Method, State: "running", Started: time.Now().UTC()},
		key: fingerprint(r), owner: owner, cancel: cancel, done: make(chan struct{}),
	}
	m.tasks[r.ID] = t
	m.active = t
	op := t.op
	m.mu.Unlock()
	m.notify()
	go func() {
		if prior != nil {
			<-prior
		}
		var v any
		err := ctx.Err()
		if err == nil {
			v, err = action(ctx)
		}
		var result json.RawMessage
		if err == nil {
			result, err = json.Marshal(v)
		}
		m.mu.Lock()
		ended := time.Now().UTC()
		t.op.Finished = &ended
		switch {
		case ctx.Err() != nil || errors.Is(err, context.Canceled):
			t.op.State = "canceled"
			t.op.Error = control.Failure("canceled", "操作已取消")
		case err != nil:
			t.op.State = "failed"
			if !errors.As(err, &t.op.Error) {
				t.op.Error = control.Failure("execution", err.Error())
			}
		default:
			t.op.State = "succeeded"
			t.op.Result = result
		}
		if m.active == t {
			m.active = nil
		}
		m.history = append(m.history, t.op.ID)
		if len(m.history) > 128 {
			delete(m.tasks, m.history[0])
			m.history = m.history[1:]
		}
		cancel()
		close(t.done)
		m.mu.Unlock()
		m.notify()
	}()
	return op, nil
}

func (m *Manager) Current() Operation {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return m.active.op
	}
	if len(m.history) > 0 {
		return m.tasks[m.history[len(m.history)-1]].op
	}
	return Operation{}
}

// LatestID returns only an ID owned by the caller's role. The existing Get
// path remains responsible for validating access to the receipt and waiting.
func (m *Manager) LatestID(owner control.Role) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil && m.active.owner == owner {
		return m.active.op.ID
	}
	for i := len(m.history) - 1; i >= 0; i-- {
		id := m.history[i]
		if m.tasks[id].owner == owner {
			return id
		}
	}
	return ""
}

func (m *Manager) Get(ctx context.Context, owner control.Role, id string, wait bool) (Operation, error) {
	m.mu.Lock()
	t := m.tasks[id]
	if t == nil || (t.owner != owner && owner != control.Desktop && owner != control.Launcher) {
		m.mu.Unlock()
		return Operation{}, control.Failure("unknown", "找不到原操作，请重新核对当前网络状态")
	}
	if wait && t.op.Finished == nil {
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return Operation{}, ctx.Err()
		case <-t.done:
		}
		m.mu.Lock()
	}
	op := t.op
	m.mu.Unlock()
	return op, nil
}

// Close cancels outstanding work except Stop. Cleanup keeps its own deadline.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	active := m.active
	if active != nil && active.op.Method != "network.stop" {
		active.cancel()
	}
	m.mu.Unlock()
	if active == nil {
		return nil
	}
	select {
	case <-active.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResumeAfterFailedExit does not recreate a canceled start or discard the
// operation history. If cleanup is still running its normal exclusion holds.
func (m *Manager) ResumeAfterFailedExit() {
	m.mu.Lock()
	m.closed = false
	m.mu.Unlock()
}
