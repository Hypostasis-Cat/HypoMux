package proxy

import (
	"io"
	"net"
	"os"
	"strings"
	"sync"
)

const (
	tcpRelayInitialSize = 16 * 1024
	tcpRelayBufferSize  = 128 * 1024
	tcpSocketBufferSize = 1024 * 1024
)

type tcpTuningMode uint8

const (
	tcpTuningAuto tcpTuningMode = iota
	tcpTuningOff
	tcpTuningForce
)

var (
	smallRelayBuffers = relayBuffers(tcpRelayInitialSize)
	bulkRelayBuffers  = relayBuffers(tcpRelayBufferSize)
)

func relayBuffers(size int) *sync.Pool {
	return &sync.Pool{New: func() any {
		buffer := make([]byte, size)
		return &buffer
	}}
}

func tcpTuningModeFromEnvironment() tcpTuningMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("HYPOMUX_TCP_TUNING"))) {
	case "off":
		return tcpTuningOff
	case "force":
		return tcpTuningForce
	default:
		return tcpTuningAuto
	}
}

func (s *Server) shouldTuneTCP(channel string) bool {
	switch s.tcpTuningMode {
	case tcpTuningOff:
		return false
	case tcpTuningForce:
		return true
	}
	if channel == "" {
		return len(s.scheduler.adapterPool()) >= 2
	}
	if channel != ChannelAggregation {
		return false
	}
	scheduler := s.schedulers[channel]
	return scheduler != nil && len(scheduler.adapterPool()) >= 2
}

func (s *Server) tcpProfileName() string {
	switch s.tcpTuningMode {
	case tcpTuningOff:
		return "baseline"
	case tcpTuningForce:
		return "forced-1m"
	}
	if s.shouldTuneTCP("") || s.shouldTuneTCP(ChannelAggregation) {
		return "aggregation-1m"
	}
	return "baseline"
}

func tuneTCPConnection(connection net.Conn) {
	tcp, ok := connection.(*net.TCPConn)
	if !ok {
		return
	}
	// Tuning is deliberately best effort. A platform or security product that
	// rejects one of these options must not make an otherwise valid flow fail.
	_ = tcp.SetReadBuffer(tcpSocketBufferSize)
	_ = tcp.SetWriteBuffer(tcpSocketBufferSize)
	_ = tcp.SetNoDelay(true)
}

// Grow each direction independently. A busy download need not keep a second
// large buffer pinned while the upload is waiting for the next request.
// Read directly so WriterTo cannot bypass sizing or the accounting writer.
func copyTCPRelay(dst io.Writer, src io.Reader) error {
	pool := smallRelayBuffers
	buf := pool.Get().(*[]byte)
	defer func() { pool.Put(buf) }()
	fullReads := 0
	for {
		n, readErr := src.Read(*buf)
		if n > 0 {
			written, err := dst.Write((*buf)[:n])
			if err != nil {
				return err
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		if pool == smallRelayBuffers && n == len(*buf) {
			fullReads++
			// Leave short bursts on the small buffer. Four full reads
			// move a bulk stream to the normal 128 KiB path after 64 KiB.
			if fullReads == 4 {
				pool.Put(buf)
				pool = bulkRelayBuffers
				buf = pool.Get().(*[]byte)
			}
		}
	}
}
