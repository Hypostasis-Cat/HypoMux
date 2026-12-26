package main

import (
	"context"
	"io"
	"os"
	"os/signal"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpdesktop"
)

func runMultipath(args []string, input io.Reader, output io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return mpdesktop.Run(ctx, args, input, output)
}
