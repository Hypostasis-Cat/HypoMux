//go:build !windows

package control

import (
	"context"
	"errors"
	"net"
)

var errPlatform = errors.New("本地控制通道仅支持 Windows")

func Listen() (net.Listener, error)   { return nil, errPlatform }
func Identify(net.Conn) (Peer, error) { return Peer{}, errPlatform }
func LocalClient() Client {
	return Client{Dial: func(context.Context) (net.Conn, error) { return nil, errPlatform }}
}

func roleForImage(string, string) (Role, error) { return "", errPlatform }
