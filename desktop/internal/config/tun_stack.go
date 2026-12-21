package config

import (
	"fmt"
	"strings"
)

func NormalizeTUNStack(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "":
		return "system", nil
	case "system", "mixed", "gvisor":
		return value, nil
	default:
		return "", fmt.Errorf("不支持的 TUN 协议栈：%s（可选 system、mixed、gvisor）", value)
	}
}
