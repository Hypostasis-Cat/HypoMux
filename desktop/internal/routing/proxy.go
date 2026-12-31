package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// The proxy and its transport are one outbound identity. Older clients
// must reject the unknown exit instead of dropping the proxy on save.
var proxyIDPattern = regexp.MustCompile(`^[0-9a-f]{24}$`)
var fakeProxyRange = netip.MustParsePrefix("fc00::/18")

func ProxyID(outbound string) string {
	rest, ok := strings.CutPrefix(outbound, "proxy_")
	if !ok {
		return ""
	}
	id, base, ok := strings.Cut(rest, "_")
	if !ok || !proxyIDPattern.MatchString(id) || base == OutboundReject || !ValidOutbound(base) {
		return ""
	}
	return id
}

func BaseOutbound(outbound string) string {
	if id := ProxyID(outbound); id != "" {
		return strings.TrimPrefix(outbound, "proxy_"+id+"_")
	}
	return outbound
}

// ProxyBindings adds the fallback to the set of transports that must be
// validated and kept alive. It has no match and must never enter a rule set.
func ProxyBindings(rules []Rule, fallback string) []Rule {
	fallback = strings.TrimSpace(fallback)
	if ProxyID(fallback) == "" {
		return rules
	}
	return append(slices.Clip(rules), Rule{Value: "全局默认规则", Outbound: fallback})
}

type ProxySpec struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	TCPOnly  bool   `json:"tcp_only,omitempty"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Process  string `json:"process,omitempty"`
}

// SOCKS5 uses UDP ASSOCIATE by default. TCPOnly lets a user disable it
// for servers that support CONNECT alone.
func (p ProxySpec) ForwardUDP() bool {
	return p.Protocol == "socks5" && !p.TCPOnly
}

type ProxyServer struct {
	ProxySpec
	PasswordBlob string `json:"password_dpapi,omitempty"`
}

type ProxyView struct {
	ProxySpec
	HasPassword bool `json:"has_password,omitempty"`
}

func ProxyViews(servers []ProxyServer) []ProxyView {
	result := make([]ProxyView, 0, len(servers))
	for _, p := range servers {
		result = append(result, ProxyView{p.ProxySpec, p.PasswordBlob != ""})
	}
	return result
}

func ProxyAddress(value string, port int) (netip.AddrPort, error) {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "localhost") {
		value = "127.0.0.1"
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = value[1 : len(value)-1]
	}
	ip, err := netip.ParseAddr(value)
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || !(ip.IsLoopback() || ip.IsPrivate()) || fakeProxyRange.Contains(ip) {
		return netip.AddrPort{}, fmt.Errorf("代理地址须为本机回环或局域网 IP，且不能使用 FakeIP 地址")
	}
	if port < 1 || port > 65535 {
		return netip.AddrPort{}, fmt.Errorf("代理端口必须在 1–65535 之间")
	}
	return netip.AddrPortFrom(ip, uint16(port)), nil
}

func (p ProxySpec) Normalize() (ProxySpec, error) {
	endpoint, err := ProxyAddress(p.Address, p.Port)
	if err != nil {
		return p, err
	}
	p.Address = endpoint.Addr().String()
	p.Name = strings.TrimSpace(p.Name)
	p.Process = strings.TrimSpace(p.Process)
	p.Username = strings.TrimSpace(p.Username)
	if !proxyIDPattern.MatchString(p.ID) || p.Name == "" || len([]rune(p.Name)) > 64 || strings.ContainsAny(p.Name, "\x00\r\n") {
		return p, fmt.Errorf("请输入 1–64 个字符的代理名称")
	}
	if p.Protocol != "socks5" && p.Protocol != "http" {
		return p, fmt.Errorf("代理协议仅支持 SOCKS5 或 HTTP CONNECT")
	}
	if p.Protocol == "http" {
		p.TCPOnly = false // HTTP CONNECT is always TCP-only.
	}
	if len(p.Username) > 255 || strings.ContainsAny(p.Username, "\x00\r\n") || (p.Protocol == "http" && strings.Contains(p.Username, ":")) {
		return p, fmt.Errorf("代理用户名无效")
	}
	if p.Process != "" && (!endpoint.Addr().IsLoopback() || !strings.HasSuffix(strings.ToLower(p.Process), ".exe") || len(p.Process) > 260 || strings.ContainsAny(p.Process, "/\\:\x00\r\n*?") || len(p.Process) <= 4) {
		return p, fmt.Errorf("本机代理进程须填写 .exe 文件名，局域网代理请留空")
	}
	return p, nil
}

// ValidateProxies covers both dormant references and active process-wide
// bindings. A listener cannot have a different upstream NIC per caller.
func ValidateProxies(rules []Rule, servers []ProxyServer) error {
	if len(servers) > 64 {
		return fmt.Errorf("最多可配置 64 个代理服务器")
	}
	byID := make(map[string]ProxyServer, len(servers))
	names := map[string]bool{}
	for _, p := range servers {
		spec, err := p.Normalize()
		if err != nil {
			return err
		}
		if spec != p.ProxySpec || (p.Username == "") != (p.PasswordBlob == "") || len(p.PasswordBlob) > 8192 {
			return fmt.Errorf("代理 %s 的配置或凭据无效", p.Name)
		}
		name := strings.ToLower(p.Name)
		if _, ok := byID[p.ID]; ok || names[name] {
			return fmt.Errorf("代理名称或标识重复")
		}
		byID[p.ID] = p
		names[name] = true
	}
	bindings := map[string]string{}
	for _, r := range rules {
		id := ProxyID(r.Outbound)
		if id == "" {
			continue
		}
		p, ok := byID[id]
		if !ok {
			return fmt.Errorf("规则 %s 引用的代理不存在，请先修改该规则", r.Value)
		}
		if r.Disabled {
			continue
		}
		endpoint, _ := ProxyAddress(p.Address, p.Port)
		if !endpoint.Addr().IsLoopback() {
			continue
		}
		via := BaseOutbound(r.Outbound)
		for _, key := range []string{endpoint.String(), strings.ToLower(p.Process)} {
			if key == "" {
				continue
			}
			if old, ok := bindings[key]; ok && old != via {
				return fmt.Errorf("同一本机代理 %s 只能使用一个网卡出口，请统一相关规则", key)
			}
			bindings[key] = via
		}
	}
	for _, r := range rules {
		if r.Disabled || r.MatchType != MatchProcess {
			continue
		}
		if via, ok := bindings[strings.ToLower(r.Value)]; ok && via != r.Outbound {
			return fmt.Errorf("进程 %s 已作为本机代理，请避免回环或冲突的出口", r.Value)
		}
	}
	return nil
}

func HasProxy(rules []Rule) bool {
	for _, r := range rules {
		if !r.Disabled && ProxyID(r.Outbound) != "" {
			return true
		}
	}
	return false
}

// The TUN process, transport bindings and credentials are fixed at startup.
// Only fingerprint referenced servers. No credentials go in the manifest.
func ProxyDigest(rules []Rule, servers []ProxyServer) string {
	var active []Rule
	used := map[string]bool{}
	for _, r := range rules {
		if id := ProxyID(r.Outbound); id != "" && !r.Disabled {
			active = append(active, r)
			used[id] = true
		}
	}
	if len(active) == 0 {
		return ""
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(active)
	for _, p := range servers {
		if used[p.ID] {
			p.Name = "" // Renaming a server does not change the live connection.
			_ = enc.Encode(p)
			if p.ForwardUDP() {
				// A pinned session from a TCP-only build needs a restart too.
				_ = enc.Encode("udp-associate")
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
