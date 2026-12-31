package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func validRateSource(source string, tun bool) bool {
	return source == "aggregate" || source == "nic" || (tun && source == "tun")
}

func Validate(value Profile) error {
	if _, err := NormalizeDefaultOutbound(value.DefaultOutbound); err != nil {
		return err
	}
	if value.UpdateChannel != "" && value.UpdateChannel != "stable" && value.UpdateChannel != "preview" {
		return fmt.Errorf("不支持的更新渠道：%s", value.UpdateChannel)
	}
	if _, err := NormalizeStrategy(value.Strategy, value.Weighted); err != nil {
		return err
	}
	if _, err := NormalizeTUNStack(value.TUNStack); err != nil {
		return err
	}
	if value.Mode != "proxy" && value.Mode != "tun" {
		return fmt.Errorf("不支持的运行模式：%s", value.Mode)
	}
	if value.Language != "zh" && value.Language != "en" {
		return fmt.Errorf("不支持的界面语言：%s", value.Language)
	}
	if value.AutoStartEngine && !value.Autostart {
		return errors.New("开机自动启动加速需要先开启开机自启")
	}
	if value.SOCKSPort < 1 || value.SOCKSPort > 65534 {
		return errors.New("SOCKS5 端口必须在 1–65534 之间")
	}
	if value.HTTPPort < 1 || value.HTTPPort > 65534 {
		return errors.New("HTTP 端口必须在 1–65534 之间")
	}
	if value.SOCKSPort == value.HTTPPort {
		return fmt.Errorf("SOCKS5 与 HTTP 端口不能相同（socks_port=%d，http_port=%d）；请将两个端口设为不同值，例如 10800 和 10801", value.SOCKSPort, value.HTTPPort)
	}
	if _, err := normalizeDNSSettings(value); err != nil {
		return err
	}
	if len(value.RoutingMatchOrder) > 0 && !routing.ValidMatchOrder(value.RoutingMatchOrder) {
		return errors.New("无效的分流匹配顺序")
	}
	if err := routing.ValidateProxies(routing.ProxyBindings(value.RoutingRules, value.DefaultOutbound), value.ProxyServers); err != nil {
		return err
	}
	if err := routing.ValidateRuleSets(value.RuleSets); err != nil {
		return err
	}
	switch value.DNSPolicy {
	case "auto", "off", "system", "alidns", "dnspod", "google", "custom", "dot":
	default:
		return fmt.Errorf("不支持的 DNS 解析策略：%s", value.DNSPolicy)
	}
	switch value.DNSEgressMode {
	case DNSEgressAuto, DNSEgressSystem:
	case DNSEgressAdapter:
		if strings.TrimSpace(value.DNSAdapterID) == "" {
			return errors.New("指定 DNS 出口网卡时必须选择一张网卡")
		}
	default:
		return fmt.Errorf("不支持的 DNS 出口模式：%s", value.DNSEgressMode)
	}
	if len(value.DNSAdapterID) > 256 || strings.ContainsRune(value.DNSAdapterID, '\x00') {
		return errors.New("DNS 出口网卡标识无效")
	}
	for id, weight := range value.AdapterWeights {
		if weight < AdapterWeightMin || weight > AdapterWeightMax {
			return fmt.Errorf("网卡 %s 的调度权重必须在 %d–%d 之间", id, AdapterWeightMin, AdapterWeightMax)
		}
	}
	return nil
}
