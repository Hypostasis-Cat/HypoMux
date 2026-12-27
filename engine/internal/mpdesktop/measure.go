package mpdesktop

import (
	"context"
	"errors"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type pathResult struct {
	Bytes uint64  `json:"bytes"`
	RTTMS float64 `json:"rtt_ms"`
}

type result struct {
	Direction string              `json:"direction"`
	Mbps      float64             `json:"mbps"`
	Bytes     uint64              `json:"bytes"`
	MaxGapMS  float64             `json:"max_gap_ms"`
	Paths     []pathResult        `json:"paths"`
	Adaptive  *flow.AdaptiveStats `json:"adaptive,omitempty"`
}

func measure(ctx context.Context, q request, exit remoteclient.Exit) (*result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Use the sender in both directions. A remote benchmark does not
	// observe the server's scheduler and only tests the client's upload.
	options := flow.Options{Selection: q.scheduler, Chunk: 4096}
	for i := range options.Rate {
		options.Rate[i] = 160000
	}
	var m *mpbench.Measurement
	var sender *flow.Stats
	direction := "download"
	if q.mode == "paired" {
		direction = "upload"
		options.BondingMode = exit.Options.BondingMode
		exit.Options = options
		r, err := mpbench.Run(ctx, exit, mpbench.Request{Up: 1 << 20}, nil)
		if err != nil {
			return nil, err
		}
		m, sender = r.Upload, &r.Flow
	} else {
		if q.mode == "shared" {
			options.ReadLimit = flow.NewLimit(1120)
		}
		cfg := mpbench.LocalConfig{
			Links: []*mpbench.Link{{RTT: 16 * time.Millisecond}, {RTT: 22 * time.Millisecond}},
			Node:  options, Client: flow.Options{Selection: q.scheduler, Chunk: 4096},
		}
		r, err := mpbench.Local(ctx, cfg, mpbench.Request{Down: 1536 << 10})
		if err != nil {
			return nil, err
		}
		m, sender = r.Download, r.Relay
	}
	return summarize(direction, m, sender)
}

func summarize(direction string, m *mpbench.Measurement, sender *flow.Stats) (*result, error) {
	// Both desktop requests measure the entire transfer, with no warm-up
	// or fixed window. A paired target supplies the upload clock. Do not
	// label a partial sample or impossible read gap as whole-file goodput.
	if m == nil || m.Bytes == 0 || m.Measured != m.Bytes || m.Seconds <= 0 ||
		m.MaxGapMS < 0 || m.MaxGapMS > m.Seconds*1000+1e-6 ||
		sender == nil || len(sender.Paths) == 0 {
		return nil, errors.New("missing verified sender result")
	}
	out := &result{Direction: direction, Mbps: m.Mbps, Bytes: m.Bytes, MaxGapMS: m.MaxGapMS, Adaptive: sender.Adaptive}
	for _, p := range sender.Paths {
		// Delivered includes the synthetic transfer header or receipt.
		out.Paths = append(out.Paths, pathResult{Bytes: p.Delivered, RTTMS: float64(p.RTTMicros) / 1000})
	}
	return out, nil
}
