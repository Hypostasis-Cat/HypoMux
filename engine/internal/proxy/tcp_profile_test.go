package proxy

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// Use in-memory peers to measure per-connection work independently of DNS,
// dialing and socket I/O. Run a single sub-benchmark with -benchtime=1x for
// cold buffer allocations, or let the benchmark loop reuse the relay pool.
type relayBenchmarkConn struct {
	net.Conn
	input *strings.Reader
}

func (c relayBenchmarkConn) Read(p []byte) (int, error)     { return c.input.Read(p) }
func (relayBenchmarkConn) Write(p []byte) (int, error)      { return len(p), nil }
func (relayBenchmarkConn) Close() error                     { return nil }
func (relayBenchmarkConn) RemoteAddr() net.Addr             { return nil }
func (relayBenchmarkConn) SetReadDeadline(time.Time) error  { return nil }
func (relayBenchmarkConn) SetWriteDeadline(time.Time) error { return nil }

func BenchmarkClientRelay(b *testing.B) {
	for _, tc := range []struct{ name, protocol, request, reply string }{
		{"HTTP", "http", "GET http://example.test/ HTTP/1.1\r\nHost: example.test\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"},
		{"CONNECT", "http", "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test\r\n\r\ndata", "ok"},
		{"SOCKS", "socks5", "\x05\x01\x00\x05\x01\x00\x01\x7f\x00\x00\x01\x00\x50data", "ok"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s := &Server{ctx: b.Context(), config: Config{ConnectTimeout: time.Second}, registry: newRegistry(nil)}
			s.dialTCP = func(context.Context, *net.Dialer, string) (net.Conn, error) {
				return relayBenchmarkConn{input: strings.NewReader(tc.reply)}, nil
			}
			b.ReportAllocs()
			for b.Loop() {
				client := relayBenchmarkConn{input: strings.NewReader(tc.request)}
				session := s.registry.BeginAddress(tc.protocol, ChannelDirect, "", client)
				s.wg.Add(1)
				s.handleClient(tc.protocol, client, session)
				if session.bytesUp.Load() == 0 || session.bytesDown.Load() == 0 {
					b.Fatal("relay did not transfer data in both directions")
				}
			}
		})
	}
}

// Hide Discard's ReaderFrom just as accountingWriter does in a real tunnel.
// This isolates buffer management from dialing and network variability.
func BenchmarkTCPRelay(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{{"Small", 1024}, {"Bulk", 8 << 20}} {
		b.Run(tc.name, func(b *testing.B) {
			payload := make([]byte, tc.size)
			src := bytes.NewReader(payload)
			dst := struct{ io.Writer }{io.Discard}
			b.SetBytes(int64(tc.size))
			b.ReportAllocs()
			for b.Loop() {
				src.Reset(payload)
				if err := copyTCPRelay(dst, src); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestTCPTuningPolicy(t *testing.T) {
	tests := []struct {
		name        string
		environment string
		config      Config
		channel     string
		wantTune    bool
		wantProfile string
	}{
		{
			name: "single adapter remains baseline",
			config: Config{Adapters: []Adapter{
				{Name: "one", SourceIP: "127.0.0.1"},
			}},
			wantProfile: "baseline",
		},
		{
			name: "ordinary multi-adapter proxy uses aggregation profile",
			config: Config{Adapters: []Adapter{
				{Name: "one", SourceIP: "127.0.0.1"},
				{Name: "two", SourceIP: "127.0.0.2"},
			}},
			wantTune:    true,
			wantProfile: "aggregation-1m",
		},
		{
			name:        "dedicated TUN channel remains baseline",
			config:      twoAdapterChannelConfig(),
			channel:     ChannelEthernet,
			wantProfile: "aggregation-1m",
		},
		{
			name:        "TUN aggregation channel is tuned",
			config:      twoAdapterChannelConfig(),
			channel:     ChannelAggregation,
			wantTune:    true,
			wantProfile: "aggregation-1m",
		},
		{
			name:        "off restores baseline",
			environment: "off",
			config:      twoAdapterChannelConfig(),
			channel:     ChannelAggregation,
			wantProfile: "baseline",
		},
		{
			name:        "force tunes direct diagnostics",
			environment: "force",
			config:      twoAdapterChannelConfig(),
			channel:     ChannelDirect,
			wantTune:    true,
			wantProfile: "forced-1m",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HYPOMUX_TCP_TUNING", test.environment)
			server, err := New(test.config)
			if err != nil {
				t.Fatal(err)
			}
			if got := server.shouldTuneTCP(test.channel); got != test.wantTune {
				t.Fatalf("shouldTuneTCP(%q) = %v, want %v", test.channel, got, test.wantTune)
			}
			if got := server.tcpProfileName(); got != test.wantProfile {
				t.Fatalf("tcpProfileName() = %q, want %q", got, test.wantProfile)
			}
			if got := server.Snapshot(false).TCPProfile; got != test.wantProfile {
				t.Fatalf("telemetry profile = %q, want %q", got, test.wantProfile)
			}
		})
	}
}

type relayReadFunc func([]byte) (int, error)

func (read relayReadFunc) Read(p []byte) (int, error) { return read(p) }

func TestTCPRelayGrowsOnlyForBulkTraffic(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		reads := 0
		var received bytes.Buffer
		src := relayReadFunc(func(p []byte) (int, error) {
			reads++
			want := tcpRelayInitialSize
			if bulk && reads > 4 {
				want = tcpRelayBufferSize
			}
			if len(p) != want {
				t.Fatalf("bulk=%v read %d got buffer size %d, want %d", bulk, reads, len(p), want)
			}
			if reads == 6 {
				return copy(p, "last"), io.EOF
			}
			if !bulk {
				p = p[:1024]
			}
			clear(p)
			return len(p), nil
		})
		if err := copyTCPRelay(&received, src); err != nil {
			t.Fatal(err)
		}
		want := 5*1024 + 4
		if bulk {
			want = 4*tcpRelayInitialSize + tcpRelayBufferSize + 4
		}
		if received.Len() != want || !bytes.HasSuffix(received.Bytes(), []byte("last")) {
			t.Fatalf("bulk=%v copied %d bytes, want %d including final read", bulk, received.Len(), want)
		}
	}
}

func TestTCPRelayPropagatesErrorsAfterWritingFinalBytes(t *testing.T) {
	src := relayReadFunc(func(p []byte) (int, error) {
		return copy(p, "partial"), io.ErrUnexpectedEOF
	})
	var dst bytes.Buffer
	if err := copyTCPRelay(&dst, src); err != io.ErrUnexpectedEOF || dst.String() != "partial" {
		t.Fatalf("received %q, error %v", dst.String(), err)
	}
	if err := copyTCPRelay(steamFailingWriter{short: true}, src); err != io.ErrShortWrite {
		t.Fatalf("short write error = %v", err)
	}
	if err := copyTCPRelay(steamFailingWriter{}, src); err == nil || err.Error() != "client closed" {
		t.Fatalf("write error = %v", err)
	}
}

func TestTCPRelayControlsBufferEvenForWriterTo(t *testing.T) {
	source := &writerToReader{Reader: bytes.NewBufferString("payload")}
	var destination bytes.Buffer
	if err := copyTCPRelay(struct{ io.Writer }{&destination}, source); err != nil {
		t.Fatal(err)
	}
	if source.writeToCalled {
		t.Fatal("underlying WriterTo bypassed the relay buffer")
	}
	if destination.String() != "payload" {
		t.Fatalf("copied payload = %q", destination.String())
	}
}

func TestTuneTCPConnectionIsBestEffortForNonTCPConnections(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	tuneTCPConnection(client)
}

func TestRelayPreservesLargePayloadsAndHalfClose(t *testing.T) {
	clientApplication, proxyClient := tcpConnectionPair(t)
	proxyUpstream, upstreamApplication := tcpConnectionPair(t)
	defer clientApplication.Close()
	defer proxyClient.Close()
	defer proxyUpstream.Close()
	defer upstreamApplication.Close()
	for _, connection := range []*net.TCPConn{clientApplication, proxyClient, proxyUpstream, upstreamApplication} {
		_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	}

	server, err := New(Config{Adapters: []Adapter{{Name: "loopback", SourceIP: "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	session := server.registry.Begin("test", "", proxyClient)
	server.registry.Attach(session, proxyUpstream, "loopback", server.config.Adapters[0])
	done := make(chan struct{})
	trackedUpstream := &writerToTCPConn{TCPConn: proxyUpstream}
	go func() {
		server.relay(bufio.NewReaderSize(proxyClient, 64*1024), proxyClient, trackedUpstream, session)
		close(done)
	}()

	upload := bytes.Repeat([]byte("upstream-payload-"), 256*1024)
	uploadError := make(chan error, 1)
	go func() {
		_, err := clientApplication.Write(upload)
		if err == nil {
			err = clientApplication.CloseWrite()
		}
		uploadError <- err
	}()
	receivedUpload, err := io.ReadAll(upstreamApplication)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-uploadError; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(receivedUpload, upload) {
		t.Fatalf("upload size = %d, want %d", len(receivedUpload), len(upload))
	}

	download := bytes.Repeat([]byte("downstream-payload-"), 192*1024)
	downloadError := make(chan error, 1)
	go func() {
		_, err := upstreamApplication.Write(download)
		if err == nil {
			err = upstreamApplication.CloseWrite()
		}
		downloadError <- err
	}()
	receivedDownload, err := io.ReadAll(clientApplication)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-downloadError; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(receivedDownload, download) {
		t.Fatalf("download size = %d, want %d", len(receivedDownload), len(download))
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay did not finish after both half-closes")
	}
	if session.bytesUp.Load() != uint64(len(upload)) || session.bytesDown.Load() != uint64(len(download)) {
		t.Fatalf("relay accounting up=%d down=%d", session.bytesUp.Load(), session.bytesDown.Load())
	}
	if trackedUpstream.writeToCalled {
		t.Fatal("download bypassed the pooled relay buffer through TCP WriteTo")
	}
}

type writerToTCPConn struct {
	*net.TCPConn
	writeToCalled bool
}

func (c *writerToTCPConn) WriteTo(w io.Writer) (int64, error) {
	c.writeToCalled = true
	return c.TCPConn.WriteTo(w)
}

type writerToReader struct {
	io.Reader
	writeToCalled bool
}

func (r *writerToReader) WriteTo(writer io.Writer) (int64, error) {
	r.writeToCalled = true
	return io.Copy(writer, r.Reader)
}

func twoAdapterChannelConfig() Config {
	return Config{
		Adapters: []Adapter{
			{Name: "wired", SourceIP: "127.0.0.1"},
			{Name: "wireless", SourceIP: "127.0.0.2"},
		},
		Channels: []Channel{
			{Name: ChannelEthernet, AdapterNames: []string{"wired"}},
			{Name: ChannelWiFi, AdapterNames: []string{"wireless"}},
			{Name: ChannelAggregation, AdapterNames: []string{"wired", "wireless"}},
			{Name: ChannelDirect},
		},
	}
}

func tcpConnectionPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan *net.TCPConn, 1)
	acceptError := make(chan error, 1)
	go func() {
		connection, err := listener.AcceptTCP()
		if err != nil {
			acceptError <- err
			return
		}
		accepted <- connection
	}()
	client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case server := <-accepted:
		return client, server
	case err := <-acceptError:
		client.Close()
		t.Fatal(err)
	}
	return nil, nil
}
