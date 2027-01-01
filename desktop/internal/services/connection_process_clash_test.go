package services

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func BenchmarkMatchClashConnections(b *testing.B) {
	for _, tc := range []struct {
		name  string
		count int
		step  time.Duration
		fake  bool
	}{
		{"small", 16, time.Second, false},
		{"spread", 512, time.Second, false},
		{"burst", 512, time.Millisecond, false},
		{"fakeIP", 256, time.Millisecond, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			core := make([]connectionTelemetry, tc.count)
			clash := make([]clashConnection, tc.count)
			for i := range core {
				start := time.Unix(1700000000, 0).Add(time.Duration(i) * tc.step)
				host := fmt.Sprintf("cdn-%d.example.com", i%32)
				target := host
				if tc.fake {
					target = fmt.Sprintf("192.0.2.%d", i%254+1)
				}
				core[i] = connectionTelemetry{ID: uint64(i), Protocol: "socks5", Target: target + ":443", StartedAt: start}
				clash[len(clash)-1-i] = clashConnection{
					Metadata: clashConnectionMetadata{
						Network: "tcp", Host: host, DestinationIP: "198.18.0.1", DestinationPort: "443",
						ProcessPath: "C:\\Apps\\browser.exe",
					},
					Start: start,
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if got := matchClashConnections(core, clash); len(got) != len(core) {
					b.Fatalf("matched %d of %d connections", len(got), len(core))
				}
			}
		})
	}
}

func TestClashConnectionMatchOrder(t *testing.T) {
	start := time.Unix(1700000000, 0)
	core := []connectionTelemetry{
		{ID: 1, Target: "203.0.113.9:443", StartedAt: start},
		{ID: 2, Target: "a.example:443", StartedAt: start.Add(8 * time.Second)},
		{ID: 3, Target: "198.18.0.1:443", StartedAt: start},
		{ID: 4, Target: "198.18.0.1:443", StartedAt: start},
	}
	clash := []clashConnection{
		{Metadata: clashConnectionMetadata{Host: "A.EXAMPLE", DestinationIP: "203.0.113.9", DestinationPort: "443"}, Start: start},
		{Metadata: clashConnectionMetadata{Host: "b.example", DestinationIP: "203.0.113.9", DestinationPort: "443"}, Start: start.Add(8 * time.Second)},
		{Metadata: clashConnectionMetadata{Host: "first.example", DestinationPort: "443"}, Start: start.Add(2 * time.Second)},
		{Metadata: clashConnectionMetadata{Host: "second.example", DestinationPort: "443"}, Start: start.Add(-2 * time.Second)},
	}
	want := map[uint64]clashConnectionDetails{
		1: {Domain: "b.example"}, 2: {Domain: "a.example"},
		3: {Domain: "first.example"}, 4: {Domain: "second.example"},
	}
	if got := matchClashConnections(core, clash); !maps.Equal(got, want) {
		t.Fatalf("match priority or tie order changed: got %#v, want %#v", got, want)
	}
}

func TestClashConnectionFiltersAndByteTies(t *testing.T) {
	start := time.Unix(1700000000, 0)
	core := []connectionTelemetry{{ID: 1, Protocol: "SOCKS UDP", Target: "example.com:443", StartedAt: start, BytesDown: 22}}
	clash := []clashConnection{
		{Metadata: clashConnectionMetadata{Host: "example.com", Network: "tcp", DestinationPort: "443"}, Start: start},
		{Metadata: clashConnectionMetadata{Host: "example.com", Network: "udp", DestinationPort: "53"}, Start: start},
		{Metadata: clashConnectionMetadata{Host: "example.com", DestinationPort: "443"}, Start: start.Add(-8*time.Second - 1)},
		{Metadata: clashConnectionMetadata{Host: "example.com", DestinationPort: "443"}, Start: start.Add(8*time.Second + 1)},
		{Metadata: clashConnectionMetadata{Host: "other.example", DestinationPort: "443"}, Start: start.Add(2*time.Second + 1)},
		{Metadata: clashConnectionMetadata{DestinationPort: "443"}, Start: start},
	}
	if got := matchClashConnections(core, clash); got == nil || len(got) != 0 {
		t.Fatalf("expected empty result for incompatible candidates, got %#v", got)
	}
	clash = append(clash,
		clashConnection{Metadata: clashConnectionMetadata{Host: "a.example", DestinationPort: "443"}, Start: start, Download: 17},
		clashConnection{Metadata: clashConnectionMetadata{Host: "b.example", DestinationPort: "443", Network: " UDP "}, Start: start, Download: 23},
	)
	if got := matchClashConnections(core, clash); got[1].Domain != "b.example" {
		t.Fatalf("closest byte count should break a tie, got %#v", got)
	}
}

func TestFetchClashConnectionDetails(t *testing.T) {
	started := time.Now().UTC().Truncate(time.Millisecond)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/connections" || request.Header.Get("Authorization") != "Bearer test-secret" {
			http.Error(writer, "unauthorized", http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(writer, `{"connections":[{"metadata":{"host":"example.com","destinationIP":"203.0.113.9","destinationPort":443,"processPath":"C:\\Apps\\browser.exe"},"start":%q}]}`, started.Format(time.RFC3339Nano))
	}))
	defer server.Close()

	flows := fetchClashConnections(
		context.Background(),
		clashAPIConfig{Endpoint: strings.TrimPrefix(server.URL, "http://"), Secret: "test-secret"},
	)
	got := matchClashConnections([]connectionTelemetry{{ID: 10, Target: "203.0.113.9:443", StartedAt: started}}, flows)
	if got[10].Process != "browser.exe" || got[10].Domain != "example.com" {
		t.Fatalf("connection details = %#v", got)
	}
}

func TestMatchClashConnectionsUsesTargetAndStartTime(t *testing.T) {
	started := time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	core := []connectionTelemetry{
		{ID: 7, Target: "example.com:443", StartedAt: started.Add(30 * time.Millisecond)},
		{ID: 8, Target: "203.0.113.9:443", StartedAt: started.Add(2 * time.Second)},
	}
	clash := []clashConnection{
		{Metadata: clashConnectionMetadata{Host: "example.com", DestinationPort: "443", ProcessPath: `C:\Program Files\Browser\browser.exe`}, Start: started},
		{Metadata: clashConnectionMetadata{DestinationIP: "203.0.113.9", DestinationPort: "443", Process: "game.exe"}, Start: started.Add(2 * time.Second)},
	}
	got := matchClashConnections(core, clash)
	if got[7].Process != "browser.exe" || got[7].Domain != "example.com" || got[8].Process != "game.exe" {
		t.Fatalf("matched connection details = %#v", got)
	}
}

func TestMatchClashConnectionsDoesNotReuseOneFlow(t *testing.T) {
	started := time.Now().UTC()
	core := []connectionTelemetry{
		{ID: 1, Target: "example.com:443", StartedAt: started},
		{ID: 2, Target: "example.com:443", StartedAt: started.Add(time.Second)},
	}
	clash := []clashConnection{{
		Metadata: clashConnectionMetadata{Host: "example.com", DestinationPort: "443", Process: "browser.exe"},
		Start:    started,
	}}
	got := matchClashConnections(core, clash)
	if got[1].Process != "browser.exe" {
		t.Fatalf("first connection details = %#v", got)
	}
	if _, exists := got[2]; exists {
		t.Fatalf("one Clash flow was reused: %#v", got)
	}
}

func TestMatchClashConnectionsKeepsDomainWithoutProcess(t *testing.T) {
	started := time.Now().UTC()
	got := matchClashConnections(
		[]connectionTelemetry{{ID: 4, Target: "203.0.113.9:443", StartedAt: started}},
		[]clashConnection{{
			Metadata: clashConnectionMetadata{
				Host: "WWW.Example.COM.", DestinationIP: "203.0.113.9", DestinationPort: "443",
			},
			Start: started,
		}},
	)
	if got[4].Process != "" || got[4].Domain != "www.example.com" {
		t.Fatalf("domain-only connection details = %#v", got)
	}
}

func TestMatchClashConnectionsRestoresDomainWhenFakeIPDiffersFromCoreTarget(t *testing.T) {
	started := time.Now().UTC()
	got := matchClashConnections(
		[]connectionTelemetry{
			{ID: 20, Target: "150.171.110.133:443", StartedAt: started.Add(35 * time.Millisecond), BytesUp: 1900, BytesDown: 24400},
			{ID: 21, Target: "203.0.113.50:443", StartedAt: started.Add(340 * time.Millisecond), BytesUp: 700, BytesDown: 1200},
		},
		[]clashConnection{
			{
				Metadata: clashConnectionMetadata{Network: "tcp", Host: "api.bilibili.com", DestinationIP: "198.18.0.10", DestinationPort: "443", Process: "browser.exe"},
				Start:    started, Upload: 1900, Download: 24400,
			},
			{
				Metadata: clashConnectionMetadata{Network: "tcp", Host: "other.example", DestinationIP: "198.18.0.11", DestinationPort: "443"},
				Start:    started.Add(300 * time.Millisecond), Upload: 700, Download: 1200,
			},
		},
	)
	if got[20].Domain != "api.bilibili.com" || got[20].Process != "browser.exe" {
		t.Fatalf("bilibili connection details = %#v", got)
	}
	if got[21].Domain != "other.example" {
		t.Fatalf("second connection details = %#v", got)
	}
}

func TestMatchClashConnectionsDoesNotGuessAcrossWideStartGap(t *testing.T) {
	started := time.Now().UTC()
	got := matchClashConnections(
		[]connectionTelemetry{{ID: 30, Target: "150.171.110.133:443", StartedAt: started.Add(3 * time.Second)}},
		[]clashConnection{{
			Metadata: clashConnectionMetadata{Host: "api.bilibili.com", DestinationIP: "198.18.0.10", DestinationPort: "443"},
			Start:    started,
		}},
	)
	if _, exists := got[30]; exists {
		t.Fatalf("unrelated connection was guessed: %#v", got)
	}
}
