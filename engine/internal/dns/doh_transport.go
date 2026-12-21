package dns

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

const maxDoHTransports = 64

type dohPoolKey struct {
	binding  string
	endpoint Endpoint
}

type dohPoolEntry struct {
	transport *dohTransport
	used      uint64
}

// net/http can continue a dial after its original request is canceled, so a
// concurrent request may reuse it. Share the setup lifetime among requests
// waiting for headers on this binding only. Cancel abandoned TCP/TLS work as
// soon as the last waiter leaves, without closing established streams.
type dohTransport struct {
	*http.Transport
	root    context.Context
	mu      sync.Mutex
	waiters int
	setup   context.Context
	cancel  context.CancelFunc
}

func (t *dohTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	if t.waiters == 0 {
		t.setup, t.cancel = context.WithCancel(t.root)
	}
	t.waiters++
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.waiters--
		if t.waiters == 0 {
			t.cancel()
			t.setup, t.cancel = nil, nil
		}
		t.mu.Unlock()
	}()
	return t.Transport.RoundTrip(req)
}

func (t *dohTransport) setupContext() context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.setup
}

// Each transport has exactly one source binding and one configured endpoint.
// Never inherit HTTP_PROXY/HTTPS_PROXY or the system's default DNS/dialer.
func (r *Resolver) newDoHTransport(binding Binding, endpoint Endpoint) *dohTransport {
	binding.DNSServers = append([]string(nil), binding.DNSServers...)
	transport := &dohTransport{root: r.root, Transport: &http.Transport{
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, ServerName: endpoint.Host},
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           2,
		MaxIdleConnsPerHost:    2,
		MaxConnsPerHost:        8,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 16 * 1024,
		DisableCompression:     true,
	}}
	transport.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		setup := transport.setupContext()
		if setup == nil {
			return nil, context.Canceled
		}
		if err := setup.Err(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, r.config.QueryTimeout)
		stop := context.AfterFunc(setup, cancel)
		defer stop()
		defer cancel()
		if !supportsEndpoint(binding, endpoint.IP) {
			return nil, fmt.Errorf("DoH endpoint has no matching source address")
		}
		connection, err := r.dial(ctx, endpointNetwork("tcp", endpoint.IP), net.JoinHostPort(endpoint.IP, endpoint.port()), binding)
		if err != nil {
			return nil, err
		}
		secured := tls.Client(connection, transport.TLSClientConfig.Clone())
		if err := secured.HandshakeContext(ctx); err != nil {
			connection.Close()
			return nil, err
		}
		return secured, nil
	}
	return transport
}

func (r *Resolver) doHTransport(binding Binding, endpoint Endpoint) (*dohTransport, error) {
	r.dohMu.Lock()
	defer r.dohMu.Unlock()
	if err := r.root.Err(); err != nil {
		return nil, err
	}
	if r.dohClosed {
		return nil, context.Canceled
	}
	key := dohPoolKey{binding: bindingKey(binding), endpoint: endpoint}
	r.dohSequence++
	if entry := r.dohTransports[key]; entry != nil {
		entry.used = r.dohSequence
		return entry.transport, nil
	}
	if r.dohTransports == nil {
		r.dohTransports = make(map[dohPoolKey]*dohPoolEntry)
	}
	if len(r.dohTransports) >= maxDoHTransports {
		var oldest dohPoolKey
		var sequence uint64
		for candidate, entry := range r.dohTransports {
			if sequence == 0 || entry.used < sequence {
				oldest, sequence = candidate, entry.used
			}
		}
		r.dohTransports[oldest].transport.CloseIdleConnections()
		delete(r.dohTransports, oldest)
	}
	transport := r.newDoHTransport(binding, endpoint)
	r.dohTransports[key] = &dohPoolEntry{transport: transport, used: r.dohSequence}
	return transport, nil
}

func (r *Resolver) closeDoHTransports() {
	r.dohMu.Lock()
	defer r.dohMu.Unlock()
	r.dohClosed = true
	for _, entry := range r.dohTransports {
		entry.transport.CloseIdleConnections()
	}
	r.dohTransports = nil
	for _, relay := range r.dohRelays {
		_ = relay.Close()
	}
	r.dohRelays = nil
}
