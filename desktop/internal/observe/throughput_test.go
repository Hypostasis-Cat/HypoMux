package observe

import (
	"testing"
	"time"
)

func TestThroughputSharedSamplingWindow(t *testing.T) {
	start := time.Unix(1000, 0)
	sample := func(ms, down int64) EngineSnapshot {
		v := EngineSnapshot{StartedAt: start, SampledAt: start.Add(time.Duration(ms) * time.Millisecond)}
		v.Adapters = []AdapterRuntime{{ID: "Ethernet", BytesDown: down, BytesUp: down / 2}}
		return v
	}
	var meter Throughput
	for _, step := range []struct {
		ms, down int64
		want     float64
	}{
		{0, 10000, 0}, // Existing session traffic is not a speed sample.
		{800, 18000, 10000},
		{801, 18000, 10000}, // Another reader must not replace the baseline.
		{802, 20000, 10000}, // A relay buffer burst must not become a spike.
		{800, 18000, 10000}, // Duplicate response.
		{400, 14000, 10000}, // Out-of-order response.
		{1600, 26000, 10000},
		{2400, 26000, 0},     // Idle traffic returns to zero in the next window.
		{3400, 36000, 10000}, // Use actual elapsed time, not the poll interval.
	} {
		view := sample(step.ms, step.down)
		meter.Update(&view, step.down, step.down/2)
		if !view.RateSampledAt.Equal(meter.at) {
			t.Fatalf("rate time at %d ms: got %v, want %v", step.ms, view.RateSampledAt, meter.at)
		}
		if view.RateValid != (step.ms != 0) || view.Adapters[0].RateValid != view.RateValid {
			t.Fatalf("invalid baseline/idle flag at %d ms", step.ms)
		}
		if view.DownloadBPS != step.want || view.UploadBPS != step.want/2 ||
			view.Adapters[0].DownloadBPS != step.want || view.Adapters[0].UploadBPS != step.want/2 {
			t.Fatalf("at %d ms: %+v, want %v/%v", step.ms, view, step.want, step.want/2)
		}
	}
}

func TestThroughputResetsBaseline(t *testing.T) {
	start := time.Unix(1000, 0)
	for _, reason := range []string{"restart", "counter reset", "long gap", "adapter reset"} {
		t.Run(reason, func(t *testing.T) {
			var meter Throughput
			baseline := EngineSnapshot{StartedAt: start, SampledAt: start.Add(time.Second),
				Adapters: []AdapterRuntime{{ID: "Ethernet", BytesDown: 1000, BytesUp: 500}}}
			meter.Update(&baseline, 1000, 500)
			next := EngineSnapshot{StartedAt: start, SampledAt: start.Add(2 * time.Second)}
			down, up := int64(2000), int64(1000)
			next.Adapters = []AdapterRuntime{{ID: "Ethernet", BytesDown: 2000, BytesUp: 1000}}
			switch reason {
			case "restart":
				next.StartedAt = start.Add(1500 * time.Millisecond)
			case "counter reset":
				down, up = 100, 50
			case "long gap":
				next.SampledAt = start.Add(time.Minute)
			case "adapter reset":
				next.Adapters[0].BytesDown, next.Adapters[0].BytesUp = 100, 50
			}
			meter.Update(&next, down, up)
			if reason != "adapter reset" && (next.DownloadBPS != 0 || next.UploadBPS != 0) {
				t.Fatalf("invalid interval produced rates: %+v", next)
			}
			if next.Adapters[0].RateValid || next.Adapters[0].DownloadBPS != 0 || next.Adapters[0].UploadBPS != 0 {
				t.Fatalf("invalid adapter interval produced rates: %+v", next.Adapters)
			}
			next.SampledAt = next.SampledAt.Add(time.Second)
			down += 4000
			up += 2000
			next.Adapters[0].BytesDown += 4000
			next.Adapters[0].BytesUp += 2000
			meter.Update(&next, down, up)
			if next.DownloadBPS != 4000 || next.UploadBPS != 2000 || next.Adapters[0].DownloadBPS != 4000 || next.Adapters[0].UploadBPS != 2000 {
				t.Fatalf("measurement did not recover: %+v", next)
			}
		})
	}
}

func TestAdapterReplacementStartsANewRateWindow(t *testing.T) {
	var meter Throughput
	view := EngineSnapshot{StartedAt: time.Unix(1000, 0), SampledAt: time.Unix(1001, 0),
		Adapters: []AdapterRuntime{{ID: "first", BytesDown: 50}}}
	meter.Update(&view, 50, 0)
	view.SampledAt = view.SampledAt.Add(time.Second)
	view.Adapters[0] = AdapterRuntime{ID: "replacement", BytesDown: 5000}
	meter.Update(&view, 5000, 0)
	if view.DownloadBPS != 4950 || !view.RateValid || view.Adapters[0].RateValid || view.Adapters[0].DownloadBPS != 0 {
		t.Fatalf("new interface inherited another rate: %+v", view)
	}
}
