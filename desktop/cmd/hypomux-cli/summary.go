package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Rates are point observations, not evenly spaced intervals. Counting positive
// samples and reporting peaks avoids inferring byte totals or time shares.
type rateActivity struct {
	Valid       int      `json:"valid_samples"`
	Downloading int      `json:"download_samples"`
	Uploading   int      `json:"upload_samples"`
	PeakDown    *float64 `json:"peak_download_bps,omitempty"`
	PeakUp      *float64 `json:"peak_upload_bps,omitempty"`
}

func (r *rateActivity) add(down, up float64) {
	r.Valid++
	if down > 0 {
		r.Downloading++
	}
	if up > 0 {
		r.Uploading++
	}
	if r.PeakDown == nil || down > *r.PeakDown {
		r.PeakDown = new(down)
	}
	if r.PeakUp == nil || up > *r.PeakUp {
		r.PeakUp = new(up)
	}
}

type linkActivity struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	rateActivity
}

type trafficSummary struct {
	Phase          string         `json:"phase"`
	Mode           string         `json:"mode"`
	Strategy       string         `json:"strategy"`
	Stale          bool           `json:"stale"`
	CleanupPending bool           `json:"cleanup_pending,omitempty"`
	Snapshots      int            `json:"snapshots"`
	First          time.Time      `json:"first_sampled_at"`
	Last           time.Time      `json:"last_sampled_at"`
	MultiLinkValid int            `json:"multi_link_valid_samples"`
	MultiDownload  int            `json:"multi_download_samples"`
	Adapters       []linkActivity `json:"adapters"`
	rateActivity
}

func summarizeTraffic(parent context.Context, b backend, o options) output {
	ctx, cancel := context.WithTimeout(parent, o.duration)
	defer cancel()
	var sessionID string
	var lastRate time.Time
	var result output
	totals := trafficSummary{Adapters: []linkActivity{}}
	index := make(map[string]int)
	err := readTraffic(ctx, b, o, func(res output) bool {
		s := res.Data.(trafficData)
		rateAt := s.RateSampledAt
		if rateAt.IsZero() { // Earlier Agents only identify the snapshot.
			rateAt = s.SampledAt
		}
		active := (s.Phase == "running" || s.Phase == "degraded") && !s.Stale && !s.CleanupPending
		if totals.Snapshots == 0 {
			result.AgentID, sessionID = res.AgentID, s.SessionID
			totals.Mode, totals.Strategy, totals.First = s.Mode, s.Strategy, s.SampledAt
		} else if !active || result.AgentID != res.AgentID || sessionID != s.SessionID ||
			totals.Mode != s.Mode || totals.Strategy != s.Strategy || s.SampledAt.Before(totals.Last) || rateAt.Before(lastRate) {
			result = failed(errors.New("采集期间后台、聚合会话、策略或采样状态发生变化，请重新采集"), "stale")
			return false
		}
		result.Skipped += res.Skipped
		result.Reconnected = result.Reconnected || res.Reconnected
		totals.Phase, totals.Stale, totals.CleanupPending = s.Phase, s.Stale, s.CleanupPending
		totals.Snapshots++
		totals.Last = s.SampledAt
		// State notifications and closely spaced reads can share a measurement.
		if rateAt.Equal(lastRate) {
			return true
		}
		lastRate = rateAt
		if active && *s.SampleValid {
			totals.add(s.Download, s.Upload)
		}
		validLinks, downloading := 0, 0
		for _, row := range s.Adapters {
			i, ok := index[row.ID]
			if !ok {
				i = len(totals.Adapters)
				index[row.ID] = i
				totals.Adapters = append(totals.Adapters, linkActivity{ID: row.ID, Kind: row.Kind})
			} else if totals.Adapters[i].Kind == "unknown" {
				totals.Adapters[i].Kind = row.Kind
			}
			if active && *row.SampleValid {
				validLinks++
				totals.Adapters[i].add(row.Download, row.Upload)
				if row.Download > 0 {
					downloading++
				}
			}
		}
		if validLinks > 1 {
			totals.MultiLinkValid++
		}
		if downloading > 1 {
			totals.MultiDownload++
		}
		return active
	})
	if err != nil {
		return connectionFailure(err)
	}
	if result.Error != nil {
		return result
	}
	if parent.Err() != nil {
		return connectionFailure(parent.Err())
	}
	if totals.Snapshots == 0 {
		return failed(context.DeadlineExceeded, "timeout")
	}
	result.Status, result.Data = "ok", totals
	return result
}

func (r rateActivity) text() string {
	if r.Valid == 0 {
		return "暂无有效采样"
	}
	return fmt.Sprintf("有效 %d 次 · 有下载 %d 次 · 有上传 %d 次 · 峰值 %s", r.Valid, r.Downloading, r.Uploading, rates(*r.PeakDown, *r.PeakUp, nil))
}

func (s trafficSummary) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s · %s · %d 条状态 · %s 至 %s\n", s.Phase, s.Mode, s.Strategy, s.Snapshots, s.First.Local().Format(time.TimeOnly), s.Last.Local().Format(time.TimeOnly))
	if s.Stale || s.CleanupPending {
		b.WriteString("采样已过期或网络尚未清理，请先核对 status。\n")
	}
	fmt.Fprintf(&b, "合计  %s\n", s.rateActivity.text())
	for _, a := range s.Adapters {
		fmt.Fprintf(&b, "  %s  %s  %s\n", a.ID, a.Kind, a.text())
	}
	if s.MultiLinkValid == 0 {
		b.WriteString("没有两张网卡在同一次采样中提供有效速率，无法判断是否同时下载。\n")
	} else {
		fmt.Fprintf(&b, "至少两张网卡有有效速率的 %d 次采样中，%d 次观察到多卡同时下载。\n", s.MultiLinkValid, s.MultiDownload)
	}
	return b.String()
}
