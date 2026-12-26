package main

import (
	"context"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func watchOutput(ctx context.Context, w io.Writer) (io.Writer, func()) {
	file, ok := w.(*os.File)
	if !ok {
		return w, func() {}
	}
	raw, err := file.SyscallConn()
	if err != nil {
		return w, func() {}
	}
	var pipe bool
	if err := raw.Control(func(handle uintptr) {
		kind, err := windows.GetFileType(windows.Handle(handle))
		pipe = err == nil && kind == windows.FILE_TYPE_PIPE
	}); err != nil || !pipe {
		return w, func() {}
	}
	return pipeOutput{ctx, file, raw}, func() {}
}

type pipeOutput struct {
	ctx  context.Context
	file *os.File
	raw  syscall.RawConn
}

func (w pipeOutput) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	written := make(chan struct{})
	canceled := make(chan struct{})
	stop := context.AfterFunc(w.ctx, func() {
		defer close(canceled)
		// Inherited Windows pipes can be synchronous and lack write deadlines.
		// Retry until Write returns, in case cancellation beat WriteFile.
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-written:
				return
			default:
			}
			_ = w.raw.Control(func(handle uintptr) { _ = windows.CancelIoEx(windows.Handle(handle), nil) })
			select {
			case <-written:
				return
			case <-ticker.C:
			}
		}
	})
	n, err := w.file.Write(p)
	close(written)
	if !stop() {
		<-canceled
	}
	return n, err
}
