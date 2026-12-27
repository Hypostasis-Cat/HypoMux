//go:build !windows

package main

import (
	"context"
	"errors"
	"io"
)

func openAuthenticatedHostPipe(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("authenticated named-pipe transport is only available on Windows")
}
