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
	limit uint64
	used  atomic.Uint64
}

func NewBudget(limit uint64) *Budget { return &Budget{limit: limit} }
func (b *Budget) Used() uint64       { return b.used.Load() }
func (b *Budget) Exhausted() bool    { return b != nil && b.used.Load() >= b.limit }
func (b *Budget) take(n uint64) bool {
	if b == nil {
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
