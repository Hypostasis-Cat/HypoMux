package flow

import (
	"errors"
	"sync/atomic"
)

var ErrQuota = errors.New("node byte budget exhausted")

// Budget limits logical payload in both directions over the lifetime of
// the node. It counts bytes once, not once per retry. A failed TCP write
// keeps its reservation so concurrent users cannot overspend.
type Budget struct {
	limit     uint64
	meterOnly bool
	used      atomic.Uint64
}

func NewBudget(limit uint64) *Budget { return &Budget{limit: limit} }

// NewMeter records usage without imposing a cumulative quota.
func NewMeter() *Budget           { return &Budget{meterOnly: true} }
func (b *Budget) Used() uint64    { return b.used.Load() }
func (b *Budget) Exhausted() bool { return b != nil && !b.meterOnly && b.used.Load() >= b.limit }

// Take reserves n bytes of application payload from the shared allowance.
func (b *Budget) Take(n uint64) bool {
	if b == nil {
		return true
	}
	if b.meterOnly {
		b.used.Add(n)
		return true
	}
	for {
		old := b.used.Load()
		if n > b.limit-old {
			return false
		}
		if b.used.CompareAndSwap(old, old+n) {
			return true
		}
	}
}
