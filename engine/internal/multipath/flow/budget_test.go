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
			for b.take(1) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if b.Used() != 1024 || accepted.Load() != 1024 || !b.Exhausted() || b.take(1) {
		t.Fatal("quota exceeded")
	}
	if NewBudget(0).take(1) {
		t.Fatal("zero quota accepted")
	}
	var unlimited *Budget
	if !unlimited.take(1) || unlimited.Exhausted() {
		t.Fatal("optional limit")
	}
}
