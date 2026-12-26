package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
)

type trial struct {
	Round       int      `json:"round"`
	Direction   string   `json:"direction"`
	Group       string   `json:"group"`
	Kbps        int64    `json:"path_kbps"`
	PayloadKbps int64    `json:"path_payload_kbps"`
	RTTMS       float64  `json:"rtt_ms"`
	Warmup      float64  `json:"warmup_s"`
	Measure     float64  `json:"measure_s"`
	Drops       []uint64 `json:"emulated_drops"`
	mpbench.Result
}

type summary struct {
	Direction  string  `json:"direction"`
	Rounds     int     `json:"rounds"`
	Wins       int     `json:"wins"`
	AMbps      float64 `json:"a_median_mbps"`
	BMbps      float64 `json:"b_median_mbps"`
	ABMbps     float64 `json:"ab_median_mbps"`
	Speedup    float64 `json:"median_paired_ratio"`
	Efficiency float64 `json:"median_efficiency"`
	MinShare   float64 `json:"minimum_path_share"`
	Standard   bool    `json:"standard_profile"`
	Drops      uint64  `json:"emulated_drops_total"`
	Passed     bool    `json:"performance_gate"`
}

func median(v []float64) float64 {
	sorted := slices.Sorted(slices.Values(v))
	return (sorted[len(v)/2] + sorted[(len(v)-1)/2]) / 2
}

func summarize(dir string, rounds [][3]float64, share float64, standard bool, drops uint64) summary {
	s := summary{Direction: dir, Rounds: len(rounds), MinShare: share, Standard: standard, Drops: drops}
	if len(rounds) == 0 {
		return s
	}
	var a, b, ab, ratio, efficiency []float64
	for _, v := range rounds {
		if v[0] <= 0 || v[1] <= 0 || v[2] <= 0 {
			return s
		}
		a = append(a, v[0])
		b = append(b, v[1])
		ab = append(ab, v[2])
		if v[2] > max(v[0], v[1]) {
			s.Wins++
		}
		ratio = append(ratio, v[2]/max(v[0], v[1]))
		efficiency = append(efficiency, v[2]/(v[0]+v[1]))
	}
	s.AMbps, s.BMbps, s.ABMbps = median(a), median(b), median(ab)
	s.Speedup, s.Efficiency = median(ratio), median(efficiency)
	s.Passed = s.Standard && s.Drops == 0 && s.Rounds >= 5 && s.Wins*5 >= s.Rounds*4 && s.Speedup >= 1.5 && s.Efficiency >= 0.75 && s.MinShare >= 0.25
	return s
}

func matrix(parent context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("mpbench matrix", flag.ContinueOnError)
	rounds := fs.Int("rounds", 5, "paired rounds per direction, 1..20")
	warm := fs.Duration("warmup", 5*time.Second, "receiver warmup")
	sample := fs.Duration("measure", 30*time.Second, "receiver measurement interval")
	kbps := fs.Int64("kbps", 20000, "UDP wire budget for each path in kbit/s")
	pace := fs.Int64("payload-percent", 92, "per-path sender cap in percent of wire rate, 0 for unpaced")
	rtt := fs.Duration("rtt", 30*time.Millisecond, "added RTT for each path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *rounds < 1 || *rounds > 20 || *warm < 0 || *warm > time.Minute ||
		*sample < time.Second || *sample > 3*time.Minute || *pace < 0 || (*pace > 0 && *pace < 25) || *pace > 100 || *kbps < 512 || *kbps > 100000 || *rtt < 0 || *rtt > 500*time.Millisecond {
		return errors.New("invalid matrix limits")
	}
	standard := *warm >= 5*time.Second && *sample >= 30*time.Second && *kbps == 20000 && *rtt == 30*time.Millisecond && *pace == 92
	payload := *kbps * *pace / 100
	sizing := payload
	if sizing == 0 {
		sizing = *kbps
	}
	perPath := uint64((*warm + *sample + time.Second).Seconds() * float64(sizing*125))
	if err := (mpbench.Request{Up: 2 * perPath}).Validate(); err != nil {
		return errors.New("matrix transfer exceeds byte limit")
	}
	enc := json.NewEncoder(out)
	for _, dir := range []string{"up", "down"} {
		minShare := 1.0
		var drops uint64
		values := make([][3]float64, *rounds)
		for round := range *rounds {
			order := [3]int{0, 1, 2}
			if round%2 != 0 {
				order = [3]int{2, 1, 0}
			}
			for _, i := range order {
				count := 1
				if i == 2 {
					count = 2
				}
				// Leave space for QUIC overhead on every path. The independent UDP
				// shapers are still the hard limit, including retransmissions. Without
				// pacing, deliberately overfilling a short queue tests tail loss.
				size := perPath * uint64(count)
				req := mpbench.Request{Warmup: *warm, Measure: *sample}
				if dir == "up" {
					req.Up = size
				} else {
					req.Down = size
				}
				cfg := mpbench.LocalConfig{}
				for j := range count {
					cfg.Client.Rate[j], cfg.Node.Rate[j] = payload*125, payload*125
					cfg.Links = append(cfg.Links, &mpbench.Link{RTT: *rtt, UpKbps: *kbps, DownKbps: *kbps})
				}
				ctx, cancel := context.WithTimeout(parent, 3*(*warm+*sample)+25*time.Second)
				r, err := mpbench.Local(ctx, cfg, req)
				cancel()
				if err != nil {
					return fmt.Errorf("%s round %d group %d: %w", dir, round+1, i, err)
				}
				t := trial{Round: round + 1, Direction: dir, Group: []string{"A", "B", "AB"}[i], Kbps: *kbps, PayloadKbps: payload,
					RTTMS: float64(*rtt) / 1e6, Warmup: warm.Seconds(), Measure: sample.Seconds(), Result: r}
				for _, l := range cfg.Links {
					n := l.Drops.Load()
					drops += n
					t.Drops = append(t.Drops, n)
				}
				if err = enc.Encode(t); err != nil {
					return err
				}
				if dir == "up" {
					values[round][i] = r.Upload.Mbps
				} else {
					values[round][i] = r.Download.Mbps
				}
				if count == 2 {
					for _, p := range r.Flow.Paths {
						unique, total := p.Delivered, r.Flow.Sent
						if dir == "down" {
							unique, total = p.Received, r.Flow.Received
						}
						minShare = min(minShare, float64(unique)/float64(total))
					}
				}
			}
		}
		if err := enc.Encode(summarize(dir, values, minShare, standard, drops)); err != nil {
			return err
		}
	}
	return nil
}
