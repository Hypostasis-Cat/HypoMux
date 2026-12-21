package config

import (
	"fmt"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Missing values retain the fallback used by versions before this preference.
func NormalizeDefaultOutbound(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "aggregation", nil
	}
	if !routing.ValidOutbound(value) {
		return "", fmt.Errorf("全局默认规则的出口无效：%q", value)
	}
	return value, nil
}

func ValidateDefaultOutbound(value string, adapters []adapters.View) error {
	outbound, err := NormalizeDefaultOutbound(value)
	if err != nil {
		return err
	}
	if _, ok := routing.AvailableOutbounds(adapters)[outbound]; !ok {
		return fmt.Errorf("全局默认规则引用了未启用或不可用的网卡出口：%s；请在设置 → 高级网络中重新选择", outbound)
	}
	return nil
}
