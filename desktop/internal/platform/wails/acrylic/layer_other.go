//go:build !windows || !amd64

package acrylic

import (
	"errors"
)

type Layer struct{}

func (*Layer) Show(uintptr, int) error { return errors.New("adjustable acrylic is unavailable") }
func (*Layer) Hide()                   {}
func (*Layer) Close()                  {}
