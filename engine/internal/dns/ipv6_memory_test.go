package dns

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the same TLS, provider race and connection pools when the OS
// cannot route ::1. These cases supplement, never replace, the socket tests.
type memoryListener struct {
	conn chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *memoryListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv6loopback} }
func (l *memoryListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memoryListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}
func (l *memoryListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conn <- server:
		return client, nil
	case <-l.done:
	case <-ctx.Done():
	}
	client.Close()
	server.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, net.ErrClosed
}

type tlsDial func(ctx context.Context, network string) (net.Conn, error)

func startTestTLS(t *testing.T, server *httptest.Server, network string, inMemory bool) tlsDial {
	t.Helper()
	_ = server.Listener.Close()
	source := net.IPv6loopback
	if network == "tcp4" {
		source = net.IPv4(127, 0, 0, 1)
	}
	var dial func(context.Context) (net.Conn, error)
	if inMemory {
		l := &memoryListener{conn: make(chan net.Conn), done: make(chan struct{})}
		server.Listener = l
		dial = l.dial
	} else {
		l, err := net.ListenTCP(network, &net.TCPAddr{IP: source})
		if err != nil {
			t.Fatal(err)
		}
		server.Listener = l
		dial = func(ctx context.Context) (net.Conn, error) {
			d := net.Dialer{LocalAddr: &net.TCPAddr{IP: source}}
			return d.DialContext(ctx, network, l.Addr().String())
		}
	}
	server.StartTLS()
	return func(ctx context.Context, requested string) (net.Conn, error) {
		if network != requested {
			return nil, fmt.Errorf("requested %s on %s test transport", requested, network)
		}
		return dial(ctx)
	}
}

func TestIPv6DoHTLSAndCacheIsolationInMemory(t *testing.T) {
	checkIPv6DoHTLSAndCache(t, true)
}
func TestDNSPodDualStackCancellationInMemory(t *testing.T) {
	checkDNSPodDualStack(t, true)
}

func TestIPv6DNSFramingAndFallbackInMemory(t *testing.T) {
	for _, truncate := range []bool{false, true} {
		t.Run(fmt.Sprintf("truncated=%t", truncate), func(t *testing.T) {
			var udp, tcp atomic.Int32
			var servers sync.WaitGroup
			defer servers.Wait()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			r, err := New(ctx, Config{Policy: PolicyOff, QueryTimeout: time.Second}, func(ctx context.Context, network, address string, binding Binding) (net.Conn, error) {
				if binding.SourceIP != "" || binding.SourceIPv6 != "::1" || address != "[::1]:53" {
					return nil, fmt.Errorf("unexpected DNS binding %s %+v", address, binding)
				}
				switch network {
				case "udp6":
					udp.Add(1)
				case "tcp6":
					tcp.Add(1)
				default:
					return nil, fmt.Errorf("unexpected network %s", network)
				}
				client, peer := net.Pipe()
				servers.Go(func() {
					defer peer.Close()
					_ = peer.SetDeadline(time.Now().Add(time.Second))
					var query []byte
					if network == "tcp6" {
						var size uint16
						if err := binary.Read(peer, binary.BigEndian, &size); err != nil {
							t.Error(err)
							return
						}
						query = make([]byte, size)
						if _, err := io.ReadFull(peer, query); err != nil {
							t.Error(err)
							return
						}
					} else {
						packet := make([]byte, 4096)
						n, err := peer.Read(packet)
						if err != nil {
							t.Error(err)
							return
						}
						query = packet[:n]
					}
					answer, err := answerForQueryRaw(query, dnsTypeAAAA, "2001:db8::44", 60)
					if err != nil {
						t.Error(err)
						return
					}
					if network == "tcp6" {
						if err := binary.Write(peer, binary.BigEndian, uint16(len(answer))); err != nil {
							t.Error(err)
							return
						}
					} else if truncate {
						answer = query
						answer[2] |= 0x82 // QR and TC
					}
					if _, err := peer.Write(answer); err != nil {
						t.Error(err)
					}
				})
				return client, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			q := Query{Domain: "ipv6.example", RecordType: RecordAAAA, Binding: Binding{Name: "v6", SourceIPv6: "::1", DNSServers: []string{"::1"}}}
			got, err := r.Resolve(ctx, q)
			want, wantTCP := "udp", int32(0)
			if truncate {
				want, wantTCP = "tcp", 1
			}
			if err != nil || got.Address != "2001:db8::44" || got.Transport != want || got.Server != "[::1]:53" {
				t.Fatalf("lookup=%+v error=%v", got, err)
			}
			hit, err := r.Resolve(ctx, q)
			if err != nil || !hit.Cached || udp.Load() != 1 || tcp.Load() != wantTCP {
				t.Fatalf("cache=%+v error=%v udp=%d tcp=%d", hit, err, udp.Load(), tcp.Load())
			}
		})
	}
}
