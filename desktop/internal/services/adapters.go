package services

import (
	"fmt"
	"net"
	"runtime"
	"sort"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// Keep the control response type stable while the domain owns the facts.
type AdapterView = adapters.View

type AdapterService struct {
	settings             *config.Store
	saveRuntimeSelection func(string, bool, []AdapterView) ([]AdapterView, error)
}

func NewAdapterService(settings *config.Store) *AdapterService {
	return &AdapterService{settings: settings}
}

func (s *AdapterService) List() ([]AdapterView, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("扫描网络适配器失败：%w", err)
	}
	metadata, err := adapterInventory(interfaces)
	if err != nil {
		return nil, err
	}
	result := make([]AdapterView, 0, len(interfaces))
	missingIdentity := false
	for _, item := range interfaces {
		if item.Flags&net.FlagUp == 0 || item.Flags&net.FlagLoopback != 0 || isHypoMuxManagedAdapter(item.Name) {
			continue
		}
		details := metadata[item.Index]
		// net.Interfaces and GetAdaptersAddresses are separate snapshots.
		// Reject an index which was recycled in between rather than applying a
		// stored permission to another card or downgrading a GUID to an alias.
		if runtime.GOOS == "windows" && (details.StableID == "" || !strings.EqualFold(details.Alias, item.Name)) {
			missingIdentity = true
			continue
		}
		id := details.StableID
		if id == "" {
			id = item.Name
		}
		kind := "ethernet"
		lowerName := strings.ToLower(item.Name)
		if strings.Contains(lowerName, "wi-fi") || strings.Contains(lowerName, "wifi") ||
			strings.Contains(lowerName, "wlan") || strings.Contains(item.Name, "无线") {
			kind = "wifi"
		}
		description := item.HardwareAddr.String()
		if description == "" {
			description = "Windows 网络接口"
		}
		if details.Kind != "" {
			kind = details.Kind
		}
		ipv4, ipv6 := details.PreferredIPv4, details.PreferredIPv6
		if ipv4 == "" && ipv6 == "" {
			continue
		}
		if details.Description != "" {
			description = details.Description
		}
		result = append(result, AdapterView{
			ID:             id,
			Name:           item.Name,
			Description:    description,
			Address:        ipv4,
			PrefixLength:   details.IPv4PrefixLength,
			SourceIPv6:     ipv6,
			IfIndex:        item.Index,
			IPv6IfIndex:    details.IPv6IfIndex,
			Gateway:        details.Gateway,
			IPv6Gateway:    details.IPv6Gateway,
			IPv6Metric:     details.IPv6Metric,
			IPv6AutoMetric: details.IPv6AutoMetric,
			DNSServers:     details.DNSServers,
			Metric:         details.Metric,
			AutoMetric:     details.AutoMetric,
			Kind:           kind,
			Operational:    true,
			IsVirtual:      details.IsTunnel || isVirtualAdapter(item.Name, description),
		})
	}
	if missingIdentity && len(result) == 0 {
		return nil, fmt.Errorf("暂时无法确认网络接口标识，请重新扫描")
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Kind != result[j].Kind {
			return result[i].Kind < result[j].Kind
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return s.settings.ApplyPreferences(result), nil
}

func isHypoMuxManagedAdapter(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "HypoMux-Tun")
}

// Use driver descriptions as well as aliases: Windows users can rename a
// VMware/Hyper-V interface to an ordinary Ethernet name. This is a display
// classification, never a reason to remove an interface from the engine.
func isVirtualAdapter(name, description string) bool {
	value := strings.ToLower(name + " " + description)
	for _, marker := range []string{
		"vmware", "vmnet", "hyper-v", "hyperv", "vethernet", "virtualbox", "vbox",
		"virtual ethernet", "virtual adapter", "virtual network", "virtual nic",
		"wintun", "wireguard", "tailscale", "zerotier", "tap-windows", "tap-win32",
		"meta tunnel", "mihomo", "clash", "radmin vpn", "famatech radmin",
		"vpn client adapter", "docker", "wsl", "loopback adapter", "虚拟",
		"teredo", "isatap", "6to4",
	} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func (s *AdapterService) Refresh() ([]AdapterView, error) {
	return s.List()
}

func (s *AdapterService) SaveSelection(mode string, weighted bool, adapters []AdapterView) ([]AdapterView, error) {
	if s.saveRuntimeSelection != nil {
		return s.saveRuntimeSelection(mode, weighted, adapters)
	}
	return s.saveSelection(mode, weighted, adapters)
}

func (s *AdapterService) saveSelection(mode string, weighted bool, adapters []AdapterView) ([]AdapterView, error) {
	available, err := s.List()
	if err != nil {
		return nil, err
	}
	if err := s.persistSelection(mode, weighted, adapters); err != nil {
		return nil, err
	}
	return s.settings.ApplyPreferences(available), nil
}

func (s *AdapterService) persistSelection(mode string, weighted bool, adapters []AdapterView) error {
	selected, weights, err := prepareSelection(s.settings.Cached(), adapters)
	if err != nil {
		return err
	}
	_, err = s.settings.UpdateHome(mode, weighted, selected, weights)
	return err
}

func prepareSelection(current config.Profile, inventory []AdapterView) ([]string, map[string]int, error) {
	return current.Preferences().Selection(inventory)
}
