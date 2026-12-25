package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
)

func isTunnelReset(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.Errno(10054)) // WSAECONNRESET
}

func TestTunnelEndSignals(t *testing.T) {
	for _, route := range []string{"SOCKS5", "CONNECT"} {
		for _, end := range []string{"fin", "reset", "client-reset", "stop"} {
			t.Run(route+"/"+end, func(t *testing.T) {
				s, err := New(Config{ListenHost: "127.0.0.1", Adapters: []Adapter{{Name: "loop", SourceIP: "127.0.0.1"}}})
				if err != nil {
					t.Fatal(err)
				}
				ep, err := s.Start()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { stopServer(t, s) })
				l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				deadline := time.Now().Add(3 * time.Second)
				_ = l.SetDeadline(deadline)
				target := l.Addr().String()
				var client net.Conn
				if route == "SOCKS5" {
					client = dialSOCKSIPv4(t, ep.SOCKS, target, 1)
				} else {
					client, err = net.DialTimeout("tcp4", ep.HTTP, time.Second)
					if err != nil {
						t.Fatal(err)
					}
				}
				defer client.Close()
				_ = client.SetDeadline(deadline)
				reader := bufio.NewReader(client)
				if route == "CONNECT" {
					if _, err = fmt.Fprintf(client, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
						t.Fatal(err)
					}
					if h, err := readHTTPHeader(reader); err != nil || !bytes.HasPrefix(h, []byte("HTTP/1.1 200 ")) {
						t.Fatal(string(h), err)
					}
				}
				peer, err := l.AcceptTCP()
				if err != nil {
					t.Fatal(err)
				}
				defer peer.Close()
				_ = peer.SetDeadline(deadline)
				const prefix = "received before close"
				if _, err = io.WriteString(peer, prefix); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, len(prefix))
				if _, err = io.ReadFull(reader, buf); err != nil || string(buf) != prefix {
					t.Fatal(string(buf), err)
				}
				switch end {
				case "client-reset":
					if err := client.(*net.TCPConn).SetLinger(0); err != nil {
						t.Fatal(err)
					}
					_ = client.Close()
					// Leave the origin open. A half-close alone would hang the relay.
				case "stop":
					stopServer(t, s)
				default:
					if end == "reset" {
						if err := peer.SetLinger(0); err != nil {
							t.Fatal(err)
						}
					}
					_ = peer.Close()
					_, err = reader.ReadByte()
					if end == "reset" && !isTunnelReset(err) || end == "fin" && !errors.Is(err, io.EOF) {
						t.Fatalf("upstream %s reached client as %v", end, err)
					}
					if end == "fin" {
						_ = client.Close()
					}
				}
				for s.registry.Snapshot(false).Total.Connections != 0 && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if got := s.registry.Snapshot(false).Total; got.Connections != 0 || got.BytesDown != uint64(len(prefix)) || got.BytesUp != 0 {
					t.Fatalf("relay counters %+v", got)
				}
			})
		}
	}
}

// Model the final payload and a reset arriving in the same read, so the
// origin's own SO_LINGER cannot discard the test data before it reaches us.
type tunnelFinalRead struct {
	net.Conn
	payload []byte
}

func (c *tunnelFinalRead) Read(p []byte) (int, error) {
	return copy(p, c.payload), syscall.ECONNRESET
}

func TestTunnelFinalBytesBeforeReset(t *testing.T) {
	app, client := tcpConnectionPair(t)
	upstream, peer := net.Pipe()
	defer app.Close()
	defer client.Close()
	defer upstream.Close()
	defer peer.Close()
	_ = app.SetDeadline(time.Now().Add(2 * time.Second))
	server, err := New(Config{Adapters: []Adapter{{Name: "loop", SourceIP: "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	session := server.registry.Begin("socks5", "", client)
	body := []byte("HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\ntail")
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.relay(client, client, &tunnelFinalRead{upstream, body}, session)
	}()
	got, err := io.ReadAll(app)
	if !isTunnelReset(err) || !bytes.Equal(got, body) {
		t.Fatalf("got %q, %v", got, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked upload after reset")
	}
	if session.bytesDown.Load() != uint64(len(body)) {
		t.Fatal("double counted final bytes")
	}
}

func TestTunnelLocalErrorsDoNotForceReset(t *testing.T) {
	for _, failure := range []*tunnelFailure{{context.Canceled, true}, {net.ErrClosed, true}, {syscall.ECONNRESET, false}} {
		app, client := tcpConnectionPair(t)
		_ = app.SetDeadline(time.Now().Add(time.Second))
		closeFailedTunnel(context.Background(), client, failure)
		_, err := io.ReadAll(app)
		app.Close()
		if err != nil {
			t.Fatalf("local failure %v forced reset: %v", failure, err)
		}
	}
}
