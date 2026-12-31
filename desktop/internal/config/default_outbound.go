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
	if !routing.ValidOutbound(value) && !routing.Remote(value) && routing.ProxyID(value) == "" {
		return "", fmt.Errorf("全局默认规则的出口无效：%q", value)
	}
	return value, nil
}

// Persist named exits even when offline, but require a currently authorized
// dual-stack pairing both when selecting one and at every TUN start.
func ValidateDefaultOutbound(value string, adapters []adapters.View, targets ...map[string]string) error {
	outbound, err := NormalizeDefaultOutbound(value)
	if err != nil {
		return err
	}
	if routing.Remote(outbound) {
		if len(targets) != 1 || targets[0][outbound] != routing.DualTarget {
			return fmt.Errorf("全局默认规则需要可用的双栈云端网关，请检查 %s 的配对、网卡授权及连接状态", outbound)
		}
		return nil
	}
	outbound = routing.BaseOutbound(outbound)
	if _, ok := routing.AvailableOutbounds(adapters)[outbound]; !ok {
		return fmt.Errorf("全局默认规则引用了未启用或不可用的网卡出口：%s；请在设置 → 高级网络中重新选择", outbound)
	}
	return nil
}
