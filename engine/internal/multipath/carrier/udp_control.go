package carrier

import (
	"time"

	"github.com/quic-go/quic-go"
)

// The application queues complement (and never bypass) QUIC's own
// congestion controller. These limits are per generation and direction.
const (
	maxUDPQueue = 512
	maxUDPBytes = 512 << 10
)

type udpControl struct {
	start, sampled       time.Time
	packets, lost, bytes uint64
	loss                 float64
	rtt, baseline        time.Duration
	rate                 float64 // estimated bytes/sec, including QUIC overhead
	finish, assigned     time.Time
	lastDrop, blockedAt  time.Time
	demand               int
}

// Lost is a gauge. quic-go can undo a prior loss on receipt of a late ACK.
func (c *udpControl) observe(now time.Time, s quic.ConnectionStats, queued int) {
	if !c.sampled.IsZero() && now.Sub(c.sampled) < 25*time.Millisecond {
		return
	}
	if c.start.IsZero() {
		c.start = now
	}
	c.rtt = max(time.Millisecond, s.SmoothedRTT)
	c.baseline = s.MinRTT
	if c.baseline <= 0 {
		c.baseline = c.rtt
	}
	dt := now.Sub(c.sampled)
	window := float64(s.CongestionWindow) / c.rtt.Seconds()
	if window <= 0 {
		window = 2 << 20
	}
	// Use achieved service when the transport is backpressured. A low
	// send rate on a lightly used adapter is not a capacity measurement.
	if !c.sampled.IsZero() && dt < time.Second && s.PacketsSent >= c.packets && s.BytesSent >= c.bytes {
		sent := s.PacketsSent - c.packets
		if sent >= 8 {
			var losses uint64
			if s.PacketsLost > c.lost {
				losses = min(sent, s.PacketsLost-c.lost)
			}
			c.loss = .7*c.loss + .3*float64(losses)/float64(sent)
		} else {
			c.loss *= .85
		}
		if queued >= 8 && dt >= 25*time.Millisecond {
			service := float64(s.BytesSent-c.bytes) / dt.Seconds()
			window = min(window, max(service*1.25, window*.2))
		}
	} else if dt >= time.Second {
		c.loss = 0
	}
	window = min(128<<20, max(64<<10, window))
	if c.rate == 0 || dt >= time.Second {
		c.rate = window
	} else {
		gain := .3
		if window < c.rate {
			gain = .6
		}
		c.rate += gain * (window - c.rate)
	}
	c.sampled, c.packets, c.lost, c.bytes = now, s.PacketsSent, s.PacketsLost, s.BytesSent
}

func (c *udpControl) duration(bytes int) time.Duration {
	return time.Duration(float64(time.Second) * float64(bytes) / max(c.rate, 64<<10))
}

func (c *udpControl) inflation() time.Duration {
	return max(0, c.rtt-c.baseline-max(5*time.Millisecond, c.baseline/4))
}

// Give cold QUIC paths some room to finish slow start. Later, limit the
// queue by both its age and its drain time, even for tiny datagrams.
func (c *udpControl) limits(now time.Time) (int, time.Duration) {
	if now.Sub(c.start) < max(500*time.Millisecond, min(time.Second, 4*c.rtt)) {
		return maxUDPBytes, 350 * time.Millisecond
	}
	age := min(200*time.Millisecond, max(80*time.Millisecond, c.rtt))
	return min(maxUDPBytes, max(96<<10, int(c.rate*age.Seconds()))), age
}

func (c *udpControl) cost(now time.Time, queued, size int) time.Duration {
	// Preserve rotation across idle healthy paths. Under load include
	// virtual service time because SendDatagram queues before actual send.
	virtual := max(time.Duration(0), c.finish.Sub(now))
	pending := max(virtual, c.duration(queued))
	stall := time.Duration(0)
	if !c.blockedAt.IsZero() {
		stall = max(0, now.Sub(c.blockedAt)-2*time.Millisecond)
	}
	if stall == 0 && c.loss < .01 && (c.demand < 16 && queued < 8<<10 ||
		pending == 0 && (c.inflation() == 0 || now.Sub(c.assigned) >= 100*time.Millisecond)) {
		return 0
	}
	return pending + c.duration(size) + min(50*time.Millisecond, c.inflation()/2) +
		time.Duration(c.loss*float64(100*time.Millisecond)) + min(150*time.Millisecond, stall)
}

func (c *udpControl) reserve(now time.Time, size int) {
	c.assigned = now
	c.demand = min(16, c.demand+1)
	c.finish = now.Add(min(100*time.Millisecond, max(time.Duration(0), c.finish.Sub(now))+c.duration(size)))
}

// Parity protects isolated transport losses only. Competing with a full
// queue for more bandwidth when it is already dropping makes loss worse.
func (c *udpControl) repair(now time.Time, backlog int) bool {
	return c.loss >= .002 && c.loss < .08 && c.inflation() < 10*time.Millisecond &&
		now.Sub(c.lastDrop) > time.Second && backlog < 8 && c.finish.Sub(now) < 5*time.Millisecond
}
