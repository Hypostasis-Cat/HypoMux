package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
	"github.com/pion/stun/v3"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type ProxyCheck struct {
	Status string `json:"status"`
	MS     int64  `json:"ms"`
}
type ProxyReport struct {
	Port ProxyCheck `json:"port"`
	TCP  ProxyCheck `json:"tcp"`
	UDP  ProxyCheck `json:"udp"`
}

// Only fixed destinations are reachable through this desktop diagnostic.
// An HTTPS handshake verifies forwarding and the destination certificate.
// A verified STUN reply proves that UDP data made a round trip through SOCKS.
func ProbeProxy(ctx context.Context, server routing.ProxyServer) (ProxyReport, error) {
	pass, err := usersecret.Open(server)
	if err != nil {
		return ProxyReport{}, err
	}
	return probeProxy(ctx, upstreamClient{spec: server.ProxySpec, password: pass, tcp: N.SystemDialer, udp: N.SystemDialer}, proxyProbeTargets{
		https: "www.baidu.com:443",
		tls:   &tls.Config{ServerName: "www.baidu.com", MinVersion: tls.VersionTLS12},
		stun:  []string{"stun.miwifi.com:3478", "stun.voipgate.com:3478"},
	})
}

type proxyProbeTargets struct {
	https string
	tls   *tls.Config
	stun  []string
}

func probeProxy(parent context.Context, p upstreamClient, targets proxyProbeTargets) (ProxyReport, error) {
	addr, err := routing.ProxyAddress(p.spec.Address, p.spec.Port)
	if err != nil {
		return ProxyReport{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 9*time.Second)
	defer cancel()
	result := ProxyReport{TCP: ProxyCheck{Status: "skipped"}, UDP: ProxyCheck{Status: "skipped"}}
	switch {
	case p.spec.Protocol == "http":
		result.UDP.Status = "unsupported"
	case p.spec.TCPOnly:
		result.UDP.Status = "disabled"
	}
	start := time.Now()
	c, err := (&net.Dialer{Timeout: 2500 * time.Millisecond}).DialContext(ctx, "tcp", addr.String())
	result.Port = elapsedCheck(start, "unreachable")
	if err != nil {
		return result, parent.Err()
	}
	_ = c.Close()
	result.Port.Status = "ok"
	var udp chan ProxyCheck
	if p.spec.ForwardUDP() {
		udp = make(chan ProxyCheck, 1)
		go func() { udp <- checkProxyUDP(ctx, p, targets.stun) }()
	}
	start = time.Now()
	conn, err := p.connect(ctx, M.ParseSocksaddr(targets.https))
	if err != nil {
		result.TCP = elapsedCheck(start, proxyFailure(err))
	} else {
		secure := tls.Client(conn, targets.tls)
		err = secure.HandshakeContext(ctx)
		conn.Close()
		result.TCP = elapsedCheck(start, "ok")
		if err != nil {
			result.TCP.Status = "tls"
		}
	}
	if udp != nil {
		result.UDP = <-udp
	}
	return result, parent.Err()
}

func proxyFailure(err error) string {
	switch {
	case errors.Is(err, errProxyAuth):
		return "auth"
	case errors.Is(err, errProxyRefused):
		return "refused"
	case errors.Is(err, errProxyRelay):
		return "relay"
	default:
		return "failed"
	}
}

func elapsedCheck(start time.Time, status string) ProxyCheck {
	return ProxyCheck{Status: status, MS: time.Since(start).Milliseconds()}
}

func checkProxyUDP(ctx context.Context, p upstreamClient, targets []string) ProxyCheck {
	start := time.Now()
	// Some relays remember the first destination or leave a stale
	// association open. Retry a timeout on a fresh control connection.
	for _, target := range targets {
		if ctx.Err() != nil {
			break
		}
		if status := probeSTUN(ctx, p, target); status != "no_reply" {
			return elapsedCheck(start, status)
		}
	}
	return elapsedCheck(start, "no_reply")
}

func probeSTUN(ctx context.Context, p upstreamClient, target string) string {
	ctrl, c, err := p.associate(ctx)
	if err != nil {
		return proxyFailure(err)
	}
	defer ctrl.Close()
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	request := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	var packet bytes.Buffer
	packet.Write([]byte{0, 0, 0})
	dst := M.ParseSocksaddr(target)
	if err := M.SocksaddrSerializer.WriteAddrPort(&packet, dst); err != nil {
		return "failed"
	}
	packet.Write(request.Raw)
	for _, wait := range []time.Duration{600 * time.Millisecond, 1400 * time.Millisecond} {
		if ctx.Err() != nil {
			break
		}
		deadline := time.Now().Add(wait)
		if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
			deadline = limit
		}
		c.SetDeadline(deadline)
		if _, err = c.Write(packet.Bytes()); err != nil {
			break
		}
		var buf [4096]byte
		for {
			n, err := c.Read(buf[:])
			if err != nil {
				break
			}
			if n < 4 || buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
				continue
			}
			reader := bytes.NewReader(buf[3:n])
			from, err := M.SocksaddrSerializer.ReadAddrPort(reader)
			if err != nil || from.Port != dst.Port || (dst.IsIP() && from.Addr != dst.Addr) {
				continue
			}
			answer := stun.Message{Raw: buf[n-reader.Len() : n]}
			if answer.Decode() == nil && answer.Type == stun.BindingSuccess && answer.TransactionID == request.TransactionID {
				return "ok"
			}
		}
	}
	return "no_reply"
}
