//go:build !windows

package tray

import "context"

func Run(ctx context.Context, _ Actions) error { <-ctx.Done(); return nil }
func Approve(context.Context, string) bool     { return false }
