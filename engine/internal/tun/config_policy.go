package tun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
)

const maxTunConfigBytes = 8 << 20

type configObject = map[string]any

// Only this package can create a validated snapshot. Neither retries nor
// staging reopen the client's mutable config after the authorization decision.
type protectedConfig struct {
	document configObject
	owner    string
}

// AuthorizeProtectedConfig is called for both plans before the controller
// touches WFP. The client's digest pins the input, never its authority.
func AuthorizeProtectedConfig(cfg Config, owner string) (Config, error) {
	if !cfg.RequireProtectedConfig || len(strings.TrimSpace(cfg.ConfigSHA256)) != 64 {
		return Config{}, errors.New("privileged TUN requires a configuration digest")
	}
	path := cfg.ConfigPath
	if !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Base(filepath.Dir(path)) != "runtime" ||
		(filepath.Base(path) != "sing-box.json" && filepath.Base(path) != "sing-box-ipv4.json") {
		return Config{}, errors.New("unexpected TUN runtime config path")
	}
	if err := checkLocalConfigPath(path); err != nil {
		return Config{}, err
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return Config{}, errors.New("cannot open TUN runtime directory")
	}
	defer dir.Close()
	file, err := dir.Open(filepath.Base(path))
	if err != nil {
		return Config{}, errors.New("cannot open TUN configuration")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTunConfigBytes {
		return Config{}, errors.New("invalid TUN configuration file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxTunConfigBytes+1))
	if err != nil || len(data) > maxTunConfigBytes {
		return Config{}, errors.New("cannot read bounded TUN configuration")
	}
	if !strings.EqualFold(fileintegrity.SHA256Bytes(data), strings.TrimSpace(cfg.ConfigSHA256)) {
		return Config{}, errors.New("requested sing-box config SHA-256 digest mismatch")
	}
	doc, err := validateTunDocument(data, filepath.Dir(path))
	if err != nil {
		return Config{}, err
	}
	cfg.protected = &protectedConfig{document: doc, owner: owner}
	return cfg, nil
}

// Decode a single JSON value, rejecting duplicate (including escaped) names.
// Re-encoding the validated tree also removes any dependency on how the
// bundled runtime parses the original spelling or ordering of members.
func readTunValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, errors.New("TUN config nesting limit exceeded")
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		obj := configObject{}
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, errors.New("invalid TUN field name")
			}
			if _, exists := obj[name]; exists {
				return nil, errors.New("duplicate TUN field")
			}
			obj[name], err = readTunValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = dec.Token()
		return obj, err
	case json.Delim('['):
		items := []any{}
		for dec.More() {
			value, err := readTunValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		_, err = dec.Token()
		return items, err
	default:
		return token, nil
	}
}

// Keep this closed schema in sync with desktop/internal/services/tun_config.go.
// A new sing-box option must be reviewed here before an elevated host uses it.
func validateTunDocument(data []byte, runtimeDir string) (configObject, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	raw, err := readTunValue(dec, 0)
	doc, ok := raw.(configObject)
	if err != nil || !ok || !utf8.Valid(data) {
		return nil, errors.New("invalid or ambiguous TUN configuration")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after TUN configuration")
	}
	schema := configFields{
		"log":       configFields{"level": choice("warn"), "timestamp": boolean}.valid,
		"inbounds":  validInbound,
		"outbounds": list(validOutbound),
		"dns": configFields{
			"servers": list(validDNS), "rules": list(validDNSRule), "final": textValue, "reverse_mapping": boolean,
		}.valid,
		"route": configFields{
			"auto_detect_interface": boolean, "find_process": boolean, "default_domain_resolver": textValue,
			"final": textValue, "rules": list(validRouteRule), "rule_set": list(localRuleSet(runtimeDir)),
		}.valid,
		"experimental": configFields{
			"cache_file": configFields{"enabled": boolean, "store_fakeip": boolean}.valid,
			"clash_api":  validClashAPI,
		}.valid,
	}
	if len(doc) != len(schema) {
		return nil, errors.New("unexpected or missing TUN config section")
	}
	for name, check := range schema {
		if !check(doc[name]) {
			return nil, fmt.Errorf("TUN %s is outside the permitted configuration", name)
		}
	}
	experimental := doc["experimental"].(configObject)
	cache, ok := experimental["cache_file"].(configObject)
	if !ok || cache["enabled"] != true {
		return nil, errors.New("missing managed TUN cache")
	}
	return doc, nil
}

type fieldCheck func(any) bool
type configFields map[string]fieldCheck

func (schema configFields) valid(value any) bool {
	obj, ok := value.(configObject)
	if !ok {
		return false
	}
	for key, v := range obj {
		if check := schema[key]; check == nil || !check(v) {
			return false
		}
	}
	return true
}

func textValue(value any) bool {
	s, ok := value.(string)
	return ok && !strings.ContainsRune(s, 0)
}

func boolean(value any) bool {
	_, ok := value.(bool)
	return ok
}

func regexValue(value any) bool {
	s, ok := value.(string)
	if !ok || strings.ContainsRune(s, 0) || len(s) > 4096 {
		return false
	}
	_, err := regexp.Compile(s)
	return err == nil
}

func portNumber(value any) bool {
	n, ok := value.(float64)
	return ok && n > 0 && n <= 65535 && float64(uint16(n)) == n
}

func choice(options ...string) fieldCheck {
	return func(value any) bool {
		s, ok := value.(string)
		return ok && slices.Contains(options, s)
	}
}

func list(check fieldCheck) fieldCheck {
	return func(value any) bool {
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			if !check(item) {
				return false
			}
		}
		return true
	}
}

func singleOrList(check fieldCheck) fieldCheck {
	return func(v any) bool { return check(v) || list(check)(v) }
}

func validInbound(value any) bool {
	items, ok := value.([]any)
	if !ok || len(items) != 1 {
		return false
	}
	in, ok := items[0].(configObject)
	if !ok || in["type"] != "tun" || in["interface_name"] != tunInterfaceName ||
		in["tag"] != "tun-in" || in["auto_route"] != true || in["mtu"] != float64(1492) {
		return false
	}
	fields := configFields{
		"type": textValue, "tag": textValue, "interface_name": textValue, "address": list(textValue),
		"mtu": portNumber, "auto_route": boolean, "strict_route": boolean,
		"stack": choice("system", "mixed", "gvisor"), "dns_mode": choice("hijack", "disabled"),
		"route_exclude_address": list(textValue),
	}
	addresses, _ := in["address"].([]any)
	if !fields.valid(in) || len(addresses) < 1 || len(addresses) > 2 {
		return false
	}
	for i, item := range addresses {
		p, err := netip.ParsePrefix(item.(string))
		if err != nil || !p.Addr().IsPrivate() || p.Addr() != p.Masked().Addr().Next() ||
			(i == 0 && (!p.Addr().Is4() || p.Bits() != 30)) ||
			(i == 1 && (!p.Addr().Is6() || p.Bits() != 126)) {
			return false
		}
	}
	return true
}

func validOutbound(value any) bool {
	obj, ok := value.(configObject)
	if !ok {
		return false
	}
	switch obj["type"] {
	case "direct":
		return configFields{
			"type": textValue, "tag": textValue, "bind_interface": textValue,
			"inet4_bind_address": textValue, "inet6_bind_address": textValue,
		}.valid(obj)
	case "socks", "http":
		host, _ := obj["server"].(string)
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Zone() == "" && (ip.IsLoopback() || ip.IsPrivate()) &&
			portNumber(obj["server_port"]) && configFields{
			"type": textValue, "tag": textValue, "server": textValue, "server_port": portNumber,
			"username": textValue, "password": textValue, "version": choice("5"),
			"network": choice("tcp", "udp"), "detour": textValue,
		}.valid(obj)
	}
	return false
}

func validDNS(value any) bool {
	obj, ok := value.(configObject)
	if !ok {
		return false
	}
	fields := configFields{"type": textValue, "tag": textValue}
	switch obj["type"] {
	case "local":
	case "fakeip":
		fields["inet4_range"] = choice("198.18.0.0/15")
		fields["inet6_range"] = choice("fc00::/18")
	case "udp", "tcp", "tls", "https":
		fields["server"], fields["server_port"] = textValue, portNumber
		fields["bind_interface"], fields["inet4_bind_address"], fields["inet6_bind_address"] = textValue, textValue, textValue
		if obj["type"] == "https" {
			// Only DoH has a URL path. It is never a filesystem path.
			fields["path"] = func(v any) bool {
				s, ok := v.(string)
				return ok && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") && !strings.ContainsAny(s, "\\\r\n\x00")
			}
		}
		if obj["type"] == "https" || obj["type"] == "tls" {
			fields["tls"] = configFields{"enabled": boolean, "server_name": textValue}.valid
		}
	default:
		return false
	}
	return fields.valid(obj)
}

func validDNSRule(value any) bool {
	return configFields{
		"type": choice("logical"), "mode": choice("and"), "rules": list(validDNSRule),
		"query_type": list(choice("A", "AAAA")), "protocol": list(choice("dns")), "invert": boolean,
		"domain": list(textValue), "server": textValue, "tag": textValue, "timeout": textValue,
		"action": choice("evaluate", "respond", "predefined"), "match_response": textValue,
		"response_rcode": choice("NOERROR", "NXDOMAIN"), "rcode": choice("SERVFAIL"), "race": boolean,
	}.valid(value)
}

func validRouteRule(value any) bool {
	return configFields{
		"type": choice("logical"), "mode": choice("and", "or"), "rules": list(validRouteRule),
		"action":  choice("sniff", "resolve", "hijack-dns", "route", "reject"),
		"timeout": textValue, "server": textValue, "strategy": choice("prefer_ipv4", "prefer_ipv6", "ipv4_only", "ipv6_only"),
		"process_path": list(textValue), "process_name": list(textValue), "rule_set": list(textValue),
		"invert": boolean, "outbound": textValue, "udp_connect": boolean, "override_address": textValue,
		"network": singleOrList(choice("tcp", "udp")), "protocol": singleOrList(choice("dns")),
		"domain": list(textValue), "domain_suffix": list(textValue), "domain_regex": list(regexValue), "ip_cidr": list(textValue),
		"port": singleOrList(portNumber),
	}.valid(value)
}

var managedSetTag = regexp.MustCompile("^hypomux-((process|domain|ip|custom-ip|early-ip|ext)-[0-9a-f]{16}|proxy-scope)$")

// Only the compiler's local, read-only watch targets are allowed. Remote
// downloads, arbitrary paths and all other rule-set options are excluded.
func localRuleSet(runtimeDir string) fieldCheck {
	return func(value any) bool {
		obj, ok := value.(configObject)
		if !ok || len(obj) != 4 || obj["type"] != "local" || obj["format"] != "source" {
			return false
		}
		tag, _ := obj["tag"].(string)
		if !managedSetTag.MatchString(tag) {
			return false
		}
		path := filepath.Join(runtimeDir, "rule-sets", strings.TrimPrefix(tag, "hypomux-")+".json")
		return obj["path"] == path && checkLocalConfigPath(path) == nil
	}
}

func validClashAPI(value any) bool {
	obj, ok := value.(configObject)
	if !ok || len(obj) != 2 {
		return false
	}
	endpoint, _ := obj["external_controller"].(string)
	addr, err := netip.ParseAddrPort(endpoint)
	secret, _ := obj["secret"].(string)
	return err == nil && addr.Addr() == netip.MustParseAddr("127.0.0.1") && addr.Port() != 0 &&
		len(secret) >= 32 && textValue(secret)
}
