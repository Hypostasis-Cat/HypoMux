//go:build !windows

package systemproxy

import "fmt"

func enableSystemProxy(_ string, _ int, _ int) error {
	return fmt.Errorf("系统代理模式仅在 Windows 上可用")
}

func restoreForOwner(string) (string, error) { return "", nil }

func arm(string) (*Guard, error) { return nil, fmt.Errorf("系统代理保护仅支持 Windows") }

func RunGuard() error { return fmt.Errorf("系统代理保护仅支持 Windows") }

func Restore() (string, error) { return "", nil }
