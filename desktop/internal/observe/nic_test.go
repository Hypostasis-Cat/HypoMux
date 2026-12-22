package observe

import (
	"testing"
	"time"
)

func TestNICRatesDoNotChangeAggregation(t *testing.T) {
	var meter Throughput
	store := New(EngineSnapshot{})
	start := time.Unix(1000, 0)
	sample := func(offset time.Duration, n uint64) EngineSnapshot {
		view := EngineSnapshot{Phase: "running", StartedAt: start, SampledAt: start.Add(offset), SessionBytes: 1024,
			Adapters: []AdapterRuntime{{ID: "wifi", Connections: 2}}}
		meter.Update(&view, 1024, 0)
		view.NIC = meter.UpdateNIC(view.SampledAt, map[string]NICCounters{
			"wifi": {LUID: 1, Received: (1 << 40) + n, Sent: n / 2},
			"lan":  {LUID: 2, Received: n * 3, Sent: n},
		})
		store.Publish(view)
		return view
	}
	if got := sample(0, 0); got.NIC.Total != nil || len(got.NIC.Links) != 0 {
		t.Fatal("lifetime counters were displayed as traffic")
	}
	sample(time.Millisecond, 4<<20)
	v := sample(2*time.Second, 24<<20)
	if v.DownloadBPS != 0 || v.UploadBPS != 0 || v.SessionBytes != 1024 || v.Adapters[0].DownloadBPS != 0 ||
		v.NIC.Total == nil || *v.NIC.Total != (Rate{Download: 48 << 20, Upload: 18 << 20}) ||
		v.NIC.Links["wifi"] != (Rate{Download: 12 << 20, Upload: 6 << 20}) {
		t.Fatalf("unexpected rates: %+v %+v", v, v.NIC)
	}
	if idle := sample(3*time.Second, 24<<20); idle.NIC.Total == nil || *idle.NIC.Total != (Rate{}) {
		t.Fatal("idle link was reported as missing")
	}
	history := store.Read().History
	if history[2].Download != 0 || history[2].NIC.Total.Download != 48<<20 || history[2].NIC.Links["lan"].Download != 36<<20 {
		t.Fatal("a later reading rewrote history or mixed the two series")
	}
	meter.Reset()
	if got := sample(4*time.Second, 28<<20); got.NIC.Total != nil {
		t.Fatal("new session inherited counters")
	}
}

func TestNICRatesRequireCompleteSelectedPool(t *testing.T) {
	var meter Throughput
	read := func(second int64, other map[string]NICCounters) *NICRates {
		other["lan"] = NICCounters{LUID: 1, Received: uint64(second) * 100}
		return meter.UpdateNIC(time.Unix(second, 0), other)
	}
	read(1, map[string]NICCounters{})
	for i, wifi := range []NICCounters{
		{LUID: 2, Received: 900}, // Newly selected.
		{LUID: 2, Received: 200}, // Counter reset.
		{LUID: 3, Received: 500}, // Device reconnected.
		{},                       // Read failure.
		{LUID: 3, Received: 600}, // New baseline.
	} {
		got := read(int64(i+2), map[string]NICCounters{"wifi": wifi})
		if got.Total != nil || len(got.Links) != 1 || got.Links["lan"].Download != 100 {
			t.Fatalf("partial reading %d: %+v", i, got)
		}
	}
	if got := read(7, map[string]NICCounters{"wifi": {LUID: 3, Received: 640}}); got.Total == nil || got.Total.Download != 140 {
		t.Fatalf("did not recover: %+v", got)
	}
	if got := read(8, map[string]NICCounters{}); got.Total == nil || got.Total.Download != 100 || len(got.Links) != 1 {
		t.Fatalf("deselected link still counted: %+v", got)
	}
	if got := read(38, map[string]NICCounters{}); got.Total != nil {
		t.Fatal("long gap was reported as current speed")
	}
}
