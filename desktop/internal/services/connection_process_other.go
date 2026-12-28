//go:build !windows

package services

import "net/netip"

func proxyListenerName(netip.AddrPort) string { return "" }

func resolveConnectionProcesses(_ []connectionTelemetry) map[uint64]string {
	return map[uint64]string{}
}
