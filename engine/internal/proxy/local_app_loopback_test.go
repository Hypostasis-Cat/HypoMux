package proxy

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	xproxy "golang.org/x/net/proxy"
)

func TestLocalAppLoopbackPacing(t *testing.T) {
	address, stop := startEchoServer(t)
	defer stop()
	srv, err := New(Config{SparseNICChannels: true, Adapters: []Adapter{{Name: "loopback", SourceIP: "127.0.0.1"}},
		Channels: []Channel{{Name: ChannelAggregation, AdapterNames: []string{"loopback"}}},
		Local:    LocalPolicy{Limits: map[string]AppLimit{"app-0": {Download: 128}}}})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, srv)
	dialer, err := xproxy.SOCKS5("tcp", ep.Channels[ChannelAggregation], &xproxy.Auth{User: "app-0", Password: "local-rate"}, &net.Dialer{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	c, err := dialer.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	payload := bytes.Repeat([]byte{7}, 64<<10)
	start := time.Now()
	if _, err = c.Write(payload); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(payload))
	if _, err := io.ReadFull(c, out); err != nil || !bytes.Equal(out, payload) {
		t.Fatal("invalid echo", err)
	}
	if time.Since(start) < 400*time.Millisecond {
		t.Fatal("application tag did not limit the real relay")
	}
	srv.performance.mu.Lock()
	defer srv.performance.mu.Unlock()
	for _, link := range srv.performance.links {
		if link.bytes.Load() != 0 {
			t.Fatal("limited payload trained link speed")
		}
	}
}
