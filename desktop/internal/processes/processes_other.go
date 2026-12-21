//go:build !windows

package processes

import "fmt"

func List() ([]string, error) {
	return nil, fmt.Errorf("运行中进程选择仅在 Windows 上可用")
}

func Choices() ([]Choice, error) {
	return nil, fmt.Errorf("运行中进程选择仅在 Windows 上可用")
}
