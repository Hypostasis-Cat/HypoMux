package agentclient

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

// StartAgent launches the installed sibling and reports its exit independently
// of the caller's readiness deadline.
func StartAgent(ctx context.Context) (<-chan error, error) {
	command, err := siblingCommand("hypomux.exe", "--background")
	if err != nil {
		return nil, err
	}
	var stderr startupLog
	command.Stderr = &stderr
	command.WaitDelay = time.Second
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() {
		err := command.Wait()
		if err != nil {
			if detail := strings.TrimSpace(stderr.buffer.String()); detail != "" {
				err = fmt.Errorf("%w：%s", err, detail)
			}
		}
		exited <- err
	}()
	return exited, nil
}

type startupLog struct{ buffer bytes.Buffer }

func (log *startupLog) Write(p []byte) (int, error) {
	const limit = 4096
	n := min(len(p), limit-log.buffer.Len())
	_, _ = log.buffer.Write(p[:n])
	return len(p), nil
}
