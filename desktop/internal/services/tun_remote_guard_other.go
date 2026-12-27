//go:build !windows

package services

import "net"

func routeListenConfig() net.ListenConfig           { return net.ListenConfig{} }
func ownsRouteConnection(*net.TCPConn, uint32) bool { return false }
