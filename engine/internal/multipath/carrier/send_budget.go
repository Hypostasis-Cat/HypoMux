package carrier

import (
	"context"
	"errors"
	"net"
	"sync"
)

var ErrSendBudget = errors.New("server UDP send budget exceeded")

// SendBudget accounts for the entire listener, including handshakes, ACKs,
// retransmissions and shutdown packets. IP and UDP headers are excluded.
type SendBudget struct {
	mu          sync.Mutex
	limit, sent uint64
	exceeded    bool
	cancel      context.CancelFunc
}

// NewSendBudget returns nil for an unlimited native UDP socket.
func NewSendBudget(limit uint64, cancel context.CancelFunc) *SendBudget {
	if limit == 0 {
		return nil
	}
	return &SendBudget{limit: limit, cancel: cancel}
}

func (b *SendBudget) Usage() (sent uint64, exceeded bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sent, b.exceeded
}

// Expose buffer sizing but deliberately hide UDPConn's batch/GSO methods.
// quic-go must route every outgoing datagram through WriteTo.
type udpSocket interface {
	net.PacketConn
	SetReadBuffer(int) error
	SetWriteBuffer(int) error
}

type budgetSocket struct {
	udpSocket
	budget *SendBudget
}

func (s *budgetSocket) WriteTo(p []byte, addr net.Addr) (int, error) {
	b := s.budget
	// Reserve the full datagram under the lock and settle only bytes the
	// socket accepted. Close and deadlines remain independent of this lock.
	b.mu.Lock()
	if b.exceeded {
		b.mu.Unlock()
		return 0, ErrSendBudget
	}
	if uint64(len(p)) > b.limit-b.sent {
		b.exceeded = true
		b.mu.Unlock()
		if b.cancel != nil {
			b.cancel()
		}
		return 0, ErrSendBudget
	}
	n, err := s.udpSocket.WriteTo(p, addr)
	b.sent += uint64(n)
	b.mu.Unlock()
	return n, err
}
