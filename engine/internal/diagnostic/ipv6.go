package diagnostic

import (
	"context"
	"fmt"
	"net"
	"time"
)

type ipv6Prober interface {
	ProbeIPv6(source, target [16]byte, ifIndex uint32, payload []byte, timeout time.Duration) probeResult
	Close()
}

func runIPv6(ctx context.Context, config Config, base Result) Result {
	return runIPv6WithProber(ctx, config, base, newIPv6Prober)
}

func runIPv6WithProber(ctx context.Context, config Config, base Result, open func() (ipv6Prober, error)) Result {
	source, target := net.ParseIP(base.SourceIP), net.ParseIP(base.TargetIP)
	if source == nil || source.To4() != nil || source.IsUnspecified() || source.IsMulticast() || source.IsLinkLocalUnicast() {
		base.Note = "invalid --src-ip"
		return base
	}
	if target == nil || target.To4() != nil || target.IsUnspecified() || target.IsMulticast() || target.IsLinkLocalUnicast() {
		base.Note = "invalid --target-ip"
		return base
	}
	if ctx.Err() != nil {
		base.Note = "cancelled"
		return base
	}
	prober, err := open()
	if err != nil {
		base.LossRate = -1
		base.Note = fmt.Sprintf("Icmp6CreateFile failed: %v", err)
		return base
	}
	defer prober.Close()
	var src, dst [16]byte
	copy(src[:], source.To16())
	copy(dst[:], target.To16())
	var rtts []int
	const ipRequestTimedOut = 11010
	var bindCode, apiCode, replyStatus uint32
	timedOut, cancelled := false, false
	for range config.Count {
		if ctx.Err() != nil {
			cancelled = true
			break
		}
		timeout := config.Timeout
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
		}
		if timeout <= 0 {
			cancelled = true
			break
		}
		base.Sent++
		result := prober.ProbeIPv6(src, dst, uint32(max(0, config.IfIndex)), probePayload, timeout)
		switch {
		case result.success:
			rtts = append(rtts, result.roundTripTimeMS)
		case result.bindError:
			bindCode = result.errorCode
		case result.replyStatus != 0:
			replyStatus = result.replyStatus
		case result.errorCode == ipRequestTimedOut:
			timedOut = true
		case result.errorCode != 0:
			apiCode = result.errorCode
		}
	}
	// A local send failure is not evidence of packet loss. Keep the original
	// cause even when a later attempt times out or receives a reply.
	result := summarize(base, rtts, base.Sent, bindCode != 0, bindCode)
	switch {
	case bindCode != 0:
		result.LossRate = -1
	case apiCode != 0:
		result.Status, result.LossRate = "unavailable", -1
		result.Note = fmt.Sprintf("Icmp6SendEcho2 failed (WinError %d)", apiCode)
	case cancelled || ctx.Err() != nil:
		result.Note = "cancelled"
	case replyStatus != 0:
		result.Note = fmt.Sprintf("ICMPv6 reply status: %d", replyStatus)
	case timedOut:
		result.Note = fmt.Sprintf("Icmp6SendEcho2 timed out (WinError %d)", ipRequestTimedOut)
	}
	return result
}
