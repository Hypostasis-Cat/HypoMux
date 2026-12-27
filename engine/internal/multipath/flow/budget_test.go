package flow

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestGlobalQuotaConcurrent(t *testing.T) {
	b := NewBudget(1024)
	var accepted atomic.Uint64
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for b.Take(1) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if b.Used() != 1024 || accepted.Load() != 1024 || !b.Exhausted() || b.Take(1) {
		t.Fatal("quota exceeded")
	}
	if NewBudget(0).Take(1) {
		t.Fatal("zero quota accepted")
	}
	var unlimited *Budget
	if !unlimited.Take(1) || unlimited.Exhausted() {
		t.Fatal("optional limit")
	}
	meter := NewMeter()
	if !meter.Take(4<<30) || !meter.Take(1) || meter.Used() != (4<<30)+1 || meter.Exhausted() {
		t.Fatal("meter capped payload")
	}
}
