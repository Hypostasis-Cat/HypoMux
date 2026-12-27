//go:build !windows

package main

import (
	"context"
	"io"
	"time"
)

func watchOutput(ctx context.Context, w io.Writer) (io.Writer, func()) {
	file, ok := w.(interface{ SetWriteDeadline(time.Time) error })
	if !ok {
		return w, func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = file.SetWriteDeadline(time.Now())
	})
	return w, func() {
		if !stop() {
			<-done
			_ = file.SetWriteDeadline(time.Time{})
		}
	}
}
