//go:build !windows

package main

import (
	"context"
	"errors"
	"io"
)

var errPipeUnsupported = errors.New("authenticated named-pipe transport is only available on Windows")

func verifyDesktopHostProcess(uint32) error { return errPipeUnsupported }

func connectAuthenticatedPipe(context.Context, string, func(uint32) error) (io.ReadWriteCloser, error) {
	return nil, errPipeUnsupported
}
