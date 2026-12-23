package services

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// The bundled sing-box streams one second's byte deltas per line. This
// includes TUN routes that don't cross a Core listener. Never add the two
// measurements together or poll the full connection list for a speed sample.
type tunTraffic struct {
	cancel context.CancelFunc
	latest atomic.Pointer[tunReading]
}

type tunReading struct {
	at   time.Time
	rate observe.Rate
}

const tunTrafficTimeout = 3 * time.Second

func (t *tunTraffic) current(now time.Time) *observe.Rate {
	if t == nil {
		return nil
	}
	r := t.latest.Load()
	if r == nil || now.Sub(r.at) >= tunTrafficTimeout {
		return nil
	}
	return &r.rate
}

// One optional stream per committed session. A missing, slow or restarting
// controller must not block the Agent's sampler or invalidate Core telemetry.
func startTUNTraffic(config clashAPIConfig) *tunTraffic {
	addr, err := netip.ParseAddrPort(config.Endpoint)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 || strings.TrimSpace(config.Secret) == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &tunTraffic{cancel: cancel}
	go func() {
		for ctx.Err() == nil {
			t.stream(ctx, config)
			t.latest.Store(nil)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
	return t
}

var tunTrafficClient = &http.Client{
	// Keep the session credential on this loopback endpoint, even if the
	// environment has an HTTP proxy or the controller returns a redirect.
	Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (t *tunTraffic) stream(parent context.Context, config clashAPIConfig) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+config.Endpoint+"/traffic", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+config.Secret)
	timeout := time.AfterFunc(tunTrafficTimeout, cancel)
	defer timeout.Stop()
	resp, err := tunTrafficClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 1024), 1024)
	for lines.Scan() {
		var delta struct {
			Down *uint64 `json:"down"`
			Up   *uint64 `json:"up"`
		}
		if json.Unmarshal(lines.Bytes(), &delta) != nil || delta.Down == nil || delta.Up == nil || ctx.Err() != nil {
			return
		}
		timeout.Reset(tunTrafficTimeout)
		t.latest.Store(&tunReading{at: time.Now(), rate: observe.Rate{
			Download: float64(*delta.Down), Upload: float64(*delta.Up),
		}})
	}
}
