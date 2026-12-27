package carrier

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

type countingSocket struct {
	udpSocket
	total atomic.Uint64
}

func (s *countingSocket) WriteTo(p []byte, addr net.Addr) (int, error) {
	s.total.Add(uint64(len(p)))
	return len(p), nil
}

func TestSendBudgetConcurrent(t *testing.T) {
	if NewSendBudget(0, nil) != nil {
		t.Fatal("zero budget should keep native socket")
	}
	var calls atomic.Int32
	b := NewSendBudget(101, func() { calls.Add(1) })
	raw := &countingSocket{}
	socket := &budgetSocket{udpSocket: raw, budget: b}
	var group sync.WaitGroup
	for range 64 {
		group.Go(func() {
			n, err := socket.WriteTo(make([]byte, 10), nil)
			if !(n == 10 && err == nil || n == 0 && errors.Is(err, ErrSendBudget)) {
				t.Errorf("unexpected result: %d, %v", n, err)
			}
		})
	}
	group.Wait()
	// Once a packet would exceed the budget, even smaller ones are denied.
	if n, err := socket.WriteTo([]byte{1}, nil); n != 0 || !errors.Is(err, ErrSendBudget) {
		t.Fatal("write after cancellation", n, err)
	}
	sent, exceeded := b.Usage()
	if !exceeded || calls.Load() != 1 || sent != 100 || raw.total.Load() != sent {
		t.Fatal(sent, exceeded, calls.Load(), raw.total.Load())
	}
}
