package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// Native literal TCP has no DNS or family race. Limit the whole request
// to two sockets, and only overlap handshakes on two unrestricted links.
type literalRetry struct {
	at      time.Time
	other   bindingKey
	overlap bool
	target  string
}

// Remember at most the last unsuccessful deadline split. Do not repeatedly
// cut off a viable slow connection when its alternative also failed.
type literalMiss struct {
	first, peer bindingKey
	target      string
	until       time.Time
}

func (s *scheduler) rememberMiss(miss *literalMiss) {
	s.mu.Lock()
	defer s.mu.Unlock()
	miss.until = time.Now().Add(30 * time.Second)
	s.retryMiss = miss
}

func (s *scheduler) unrestricted(a Adapter) bool {
	l := s.links[a.Name]
	return l == nil || l.rule.Role == "always" && l.rule.Daily == 0 && l.rule.Monthly == 0
}

func (s *scheduler) literalPlan(ctx context.Context, first Adapter, excluded map[string]struct{}, network, target string) literalRetry {
	deadline, ok := ctx.Deadline()
	if !ok || !adapterSupportsNetwork(first, network) {
		return literalRetry{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.explicit || len(s.adapters) != 2 {
		return literalRetry{}
	}
	if key := performanceKey(first); performanceKey(s.adapters[0]) != key && performanceKey(s.adapters[1]) != key {
		return literalRetry{}
	}
	remaining := time.Until(deadline)
	if remaining < 100*time.Millisecond {
		return literalRetry{}
	}
	peers := s.candidatesLocked(excluded, "")
	if len(peers) != 1 {
		return literalRetry{}
	}
	peer := peers[0]
	if !adapterSupportsNetwork(peer, network) {
		return literalRetry{}
	}
	h := s.health
	h.mu.Lock()
	now := h.now()
	ready := h.peerReadyLocked(peer, network, now)
	state := h.adapters[first.Name]
	weakened := state.timeoutFailures >= 2 && now.Sub(state.firstTimeoutAt) < 30*time.Second
	h.mu.Unlock()
	if !ready {
		return literalRetry{}
	}

	if s.strategy == StrategyElastic && s.unrestricted(first) && s.unrestricted(peer) {
		// A late peer winning repeatedly can shorten the wait without
		// turning cancellations into failures or changing the first choice.
		delay := s.handshakes.delay(target, first, peer, now)
		if weakened {
			delay = min(delay, connectionAttemptDelay)
		}
		return literalRetry{at: time.Now().Add(min(delay, remaining/2)), other: performanceKey(peer), overlap: true, target: target}
	}
	// Backups, on-demand and metered paths can only start after failure.
	// Keep most of the original budget for an unproven slow primary.
	if miss := s.retryMiss; miss != nil {
		if time.Now().After(miss.until) {
			s.retryMiss = nil
		} else if miss.first == performanceKey(first) && miss.peer == performanceKey(peer) && miss.target == target {
			return literalRetry{}
		}
	}
	reserve := min(remaining/6, 2*connectionAttemptDelay)
	if weakened {
		reserve = min(remaining/4, 4*connectionAttemptDelay)
	}
	return literalRetry{at: deadline.Add(-reserve), other: performanceKey(peer)}
}

// Recheck the live channel, policy and binding before spending a reservation.
// Do not let a pool update turn a delayed handshake into an unrequested dial.
func (s *scheduler) elasticPeer(first Adapter, key bindingKey, network string) (Adapter, *performanceLease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.strategy != StrategyElastic || len(s.adapters) != 2 {
		return Adapter{}, nil, false
	}
	pool := s.candidatesLocked(nil, "")
	if len(pool) != 2 {
		return Adapter{}, nil, false
	}
	a, b := pool[0], pool[1]
	if performanceKey(b) == performanceKey(first) {
		a, b = b, a
	}
	if performanceKey(a) != performanceKey(first) || performanceKey(b) != key || !s.unrestricted(a) || !s.unrestricted(b) || !s.health.familyAvailable(b, network) {
		return Adapter{}, nil, false
	}
	return s.acquireLocked(s.performance, []Adapter{b})
}

type literalAttempt struct {
	adapter Adapter
	lease   *performanceLease
	result  targetDialResult
}

var errPeerConnected = errors.New("alternate TCP handshake completed first")

// The primary is synchronous on the common path. Only a slow dial starts
// another goroutine. Cancellation and joining happen before the winner is
// attached, so no losing reservation or late socket can outlive the call.
func (s *Server) dialElasticPair(ctx context.Context, first Adapter, lease *performanceLease, ip net.IP, port string, tune bool, plan literalRetry, started time.Time) (net.Conn, Adapter, *performanceLease, bool, error) {
	run, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	dial := func(adapter Adapter, cause error) targetDialResult {
		r := s.dialTarget(run, adapter, ip, port, tune)
		if err := run.Err(); err != nil {
			// A late socket error after cancellation is not a link failure.
			r.err = err
		} else if r.err == nil && r.connection != nil {
			stop(cause)
		}
		return r
	}
	var peer literalAttempt
	var peerElapsed time.Duration
	done := make(chan struct{})
	timer := time.AfterFunc(time.Until(plan.at), func() {
		defer close(done)
		if run.Err() != nil {
			return
		}
		a, l, ok := s.scheduler.elasticPeer(first, plan.other, networkForIP("tcp", ip))
		if !ok {
			return
		}
		begin := time.Now()
		peer = literalAttempt{a, l, dial(a, errPeerConnected)}
		peerElapsed = time.Since(begin)
	})
	main := dial(first, nil)
	if !timer.Stop() {
		<-done
	}
	if peer.adapter.Name == "" {
		conn, err := main.finish(ctx, first, s.scheduler, tune)
		return conn, first, lease, false, err
	}
	// A dialer can still return a socket after cancellation. The first
	// successful handshake owns the request even if both return success.
	if main.err == nil && peer.result.err == nil {
		if context.Cause(run) == errPeerConnected {
			main.err = context.Canceled
		} else {
			peer.result.err = context.Canceled
		}
	}
	conn, err := main.finish(ctx, first, s.scheduler, tune)
	other, otherErr := peer.result.finish(ctx, peer.adapter, s.scheduler, tune)
	if ctx.Err() == nil {
		s.scheduler.recordHandshakeFailure(first, err, otherErr == nil, ip, started)
		s.scheduler.recordHandshakeFailure(peer.adapter, otherErr, err == nil, ip, started)
		if err == nil && isConnectTimeout(otherErr) {
			s.scheduler.targetResult(plan.target, first, peer.adapter, started)
		} else if otherErr == nil && isConnectTimeout(err) {
			s.scheduler.targetResult(plan.target, peer.adapter, first, started)
		} else if otherErr == nil && errors.Is(err, context.Canceled) && context.Cause(run) == errPeerConnected {
			s.scheduler.recordPeerWin(plan.target, first, peer.adapter, started, peerElapsed)
		}
	}
	if err == nil {
		peer.lease.finish()
		return conn, first, lease, true, nil
	}
	lease.finish()
	if otherErr == nil {
		return other, peer.adapter, peer.lease, true, nil
	}
	peer.lease.finish()
	return nil, Adapter{}, nil, true, errors.Join(fmt.Errorf("%s connect: %w", first.Name, err), fmt.Errorf("%s connect: %w", peer.adapter.Name, otherErr))
}

// Keep the sequential dialer's health rules when both sockets were tried.
func (s *scheduler) recordHandshakeFailure(a Adapter, err error, peerSucceeded bool, ip net.IP, started time.Time) {
	if isLocalConnectFailure(err) && (a.SourceIP == "" || a.SourceIPv6 == "") {
		s.MarkFailure(a.Name)
	} else if peerSucceeded && isConnectTimeout(err) {
		s.health.recordTimeoutSince(a.Name, timeoutTargetKey("", ip), started, s.performance.activity(a))
	}
}
