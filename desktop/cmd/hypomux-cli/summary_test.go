package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestSkillExportIsSelfContainedAndOffline(t *testing.T) {
	want, err := os.ReadFile("skills/hypomux/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	var out, logs bytes.Buffer
	if code := runWithBackend(t.Context(), []string{"skill"}, &out, &logs, backend{}); code != 0 || logs.Len() != 0 || !bytes.Equal(out.Bytes(), want) {
		t.Fatal("plain skill export differed from the source", code, logs.String())
	}
	var res struct{ Data skillData }
	if err := json.Unmarshal([]byte(invokeJSON(t, backend{}, "skill", 0)), &res); err != nil ||
		res.Data.Name != "hypomux" || res.Data.Markdown != string(want) {
		t.Fatal("invalid JSON skill export", err)
	}
}

func TestSummaryDiscoveryAndBounds(t *testing.T) {
	o, err := parse([]string{"traffic", "summary"})
	if err != nil || !o.perAdapter || o.count != 6 || o.duration != 15*time.Second || o.needsApproval() {
		t.Fatal(o, err)
	}
	for _, args := range []string{"traffic summary --per-adapter", "traffic summary --wait", "traffic summary --count=0", "traffic summary --duration=0s", "skill --agent", "skill --dry-run"} {
		if _, err := parse(strings.Fields(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	for _, entry := range commandCatalog().Commands {
		if entry.Command == "traffic summary" && (entry.Approval != "none" || len(entry.Options) != 2 ||
			entry.Options[0].Default != "6" || entry.Options[1].Default != "15s") {
			t.Fatal(entry)
		}
	}
	old := testBackend(testApplication("old", func(control.Request) (any, *control.Error) {
		t.Error("attempted a call to an unsupported method")
		return nil, control.Failure("invalid", "unexpected call")
	}), "hello", "status")
	if got := invokeJSON(t, old, "traffic summary", 2); !strings.Contains(got, `"code":"version"`) {
		t.Fatal(got)
	}
	if got := invokeJSON(t, old, "capabilities", 0); strings.Contains(got, "traffic summary") {
		t.Fatal(got)
	}
}

func summaryBackend(t *testing.T, samples ...control.TrafficSnapshot) backend {
	t.Helper()
	var calls atomic.Int32
	app := testApplication("agent", func(r control.Request) (any, *control.Error) {
		i := int(calls.Add(1)) - 1
		if i >= len(samples) || r.Method != "traffic.wait" {
			t.Errorf("unexpected call %d: %v", i, r)
			return nil, control.Failure("invalid", "unexpected call")
		}
		return samples[i], nil
	})
	return testBackend(app, "traffic", "traffic.wait")
}

func summarySample(sequence uint64, second int, rates ...float64) control.TrafficSnapshot {
	s := control.TrafficSnapshot{AutomationStatus: control.AutomationStatus(watchSample(sequence)), Adapters: []linkData{}}
	s.SessionID = "session"
	s.SampledAt = time.Unix(int64(second), 0).UTC()
	for i, rate := range rates {
		s.Adapters = append(s.Adapters, linkData{ID: "link-" + string(rune('a'+i)), Kind: "wifi", Weight: 1,
			SampledAt: s.SampledAt, SampleValid: new(rate >= 0), Download: max(rate, 0)})
		s.Download += max(rate, 0)
	}
	return s
}

func TestSummaryCountsOnlyObservedActivity(t *testing.T) {
	first := summarySample(1, 10, 0, -1, -1)
	second := summarySample(3, 11, 12, 0, -1)
	second.Adapters[0].Upload, second.Upload = 7, 7
	third := summarySample(4, 12, 2, 3, -1)
	third.Adapters[0], third.Adapters[1] = third.Adapters[1], third.Adapters[0]
	third.Adapters[2].Download = 999 // an invalid sample may retain an old rate
	got := invokeJSON(t, summaryBackend(t, first, first, second, third, summarySample(5, 12, 30, 40)), "traffic summary --count 4", 0)
	var res struct {
		AgentID string
		Skipped string `json:"skippedSequences"`
		Data    trafficSummary
	}
	if err := json.Unmarshal([]byte(got), &res); err != nil {
		t.Fatal(err)
	}
	s := res.Data
	if res.AgentID != "agent" || res.Skipped != "1" || s.Snapshots != 4 || s.Valid != 3 || s.Downloading != 2 ||
		s.MultiLinkValid != 2 || s.MultiDownload != 1 || s.PeakDown == nil || *s.PeakDown != 12 || s.Uploading != 1 || s.PeakUp == nil || *s.PeakUp != 7 ||
		!s.First.Equal(first.SampledAt) || !s.Last.Equal(third.SampledAt) || len(s.Adapters) != 3 {
		t.Fatal(got)
	}
	a, b, c := s.Adapters[0], s.Adapters[1], s.Adapters[2]
	if a.ID != "link-a" || a.Valid != 3 || a.Downloading != 2 || a.Uploading != 1 || b.Valid != 2 || b.Downloading != 1 ||
		b.PeakDown == nil || *b.PeakDown != 3 || b.PeakUp == nil || *b.PeakUp != 0 || c.Valid != 0 || c.PeakDown != nil || c.PeakUp != nil {
		t.Fatal(got)
	}
	if text := s.text(); !strings.Contains(text, "link-c") || !strings.Contains(text, "暂无有效采样") {
		t.Fatal(text)
	}
}

func TestSummaryDoesNotCombineIncompatibleObservations(t *testing.T) {
	first := summarySample(1, 1, 10)
	for _, change := range []func(*control.TrafficSnapshot){
		func(s *control.TrafficSnapshot) { s.SessionID = "other" },
		func(s *control.TrafficSnapshot) { s.Strategy = "round-robin" },
		func(s *control.TrafficSnapshot) { s.Mode = "tun" },
		func(s *control.TrafficSnapshot) { s.Stale = true },
		func(s *control.TrafficSnapshot) { s.CleanupPending = true },
		func(s *control.TrafficSnapshot) { s.Phase = "stopped" },
	} {
		next := summarySample(2, 2, 20)
		change(&next)
		got := invokeJSON(t, summaryBackend(t, first, next), "traffic summary --count 2", 5)
		if !strings.Contains(got, `"code":"stale"`) || strings.Contains(got, "peak_download_bps") {
			t.Fatal(got)
		}
	}
}

func TestSummaryCountsSharedRateWindowOnce(t *testing.T) {
	first := summarySample(1, 1, 15, 10)
	first.RateSampledAt = first.SampledAt
	reused := summarySample(2, 1, 15, 10)
	reused.RateSampledAt = first.RateSampledAt
	reused.SampledAt = first.SampledAt.Add(100 * time.Millisecond)
	for i := range reused.Adapters {
		reused.Adapters[i].SampledAt = reused.SampledAt
	}
	next := summarySample(3, 2, 15, 10)
	next.RateSampledAt = next.SampledAt
	got := invokeJSON(t, summaryBackend(t, first, reused, next), "traffic summary --count 3", 0)
	var result struct{ Data trafficSummary }
	if err := json.Unmarshal([]byte(got), &result); err != nil {
		t.Fatal(err)
	}
	s := result.Data
	if s.Snapshots != 3 || s.Valid != 2 || s.MultiLinkValid != 2 || s.MultiDownload != 2 ||
		len(s.Adapters) != 2 || s.Adapters[0].Downloading != 2 || s.Adapters[1].Downloading != 2 {
		t.Fatal(got)
	}
}

func TestSummaryDoesNotReportSuccessAfterLosingAgent(t *testing.T) {
	var calls atomic.Int32
	app := testApplication("first", func(control.Request) (any, *control.Error) {
		if calls.Add(1) == 1 {
			return summarySample(1, 1, 50), nil
		}
		return nil, control.Failure("closing", "agent closing")
	})
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		if calls.Load() == 0 {
			return testBackend(app, "traffic", "traffic.wait").connect(ctx)
		}
		return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
	}}
	got := invokeJSON(t, b, "traffic summary --duration 500ms", 3)
	if !strings.Contains(got, `"code":"offline"`) || strings.Contains(got, "peak_download_bps") {
		t.Fatal(got)
	}
}

func TestSummaryRejectsReplacementAgentEvenWithMatchingSession(t *testing.T) {
	var calls atomic.Int32
	first := testApplication("old", func(control.Request) (any, *control.Error) {
		if calls.Add(1) == 1 {
			return summarySample(5, 1, 50), nil
		}
		return nil, control.Failure("stale", "instance changed")
	})
	next := testApplication("new", func(control.Request) (any, *control.Error) {
		return summarySample(1, 2, 100), nil
	})
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		if calls.Load() == 0 {
			return testBackend(first, "traffic", "traffic.wait").connect(ctx)
		}
		return testBackend(next, "traffic", "traffic.wait").connect(ctx)
	}}
	got := invokeJSON(t, b, "traffic summary --count 2", 5)
	if !strings.Contains(got, `"code":"stale"`) || strings.Contains(got, "peak_download_bps") {
		t.Fatal(got)
	}
}

func TestSummaryReturnsOneResultWhenInactiveOrTimeLimited(t *testing.T) {
	stale := summarySample(1, 1, 120)
	stale.Stale = true
	got := invokeJSON(t, summaryBackend(t, stale), "traffic summary", 0)
	if !strings.Contains(got, `"stale":true`) || !strings.Contains(got, `"valid_samples":0`) || strings.Contains(got, "peak_download_bps") {
		t.Fatal(got)
	}
	app := testApplication("agent", func(r control.Request) (any, *control.Error) {
		if r.Method != "traffic" {
			t.Error("unexpected method", r.Method)
		}
		return summarySample(1, 1, 0), nil
	})
	got = invokeJSON(t, testBackend(app, "traffic"), "traffic summary --duration 300ms", 0)
	if !strings.Contains(got, `"snapshots":1`) || !strings.Contains(got, `"peak_download_bps":0`) || !strings.Contains(got, `"multi_link_valid_samples":0`) {
		t.Fatal(got)
	}
}
