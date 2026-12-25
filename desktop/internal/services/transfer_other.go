//go:build !windows

package services

import (
	"context"
	"errors"
	"net"
	"os"
)

func privatePartial(_ *os.File) bool       { return false }
func transferDirectory() (string, error)   { return "", errors.New("requires Windows") }
func publishDownload(string, string) error { return errors.New("requires Windows") }
func boundDiagnosticDial(string, net.IP, int) func(context.Context, string) (net.Conn, error) {
	return func(context.Context, string) (net.Conn, error) { return nil, errors.New("requires Windows") }
}
