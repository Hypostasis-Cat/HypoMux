package hotspot

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Credentials are passed on stdin and stored only in user-encrypted preferences,
// never on the command line, in telemetry, or in general HypoMux settings.
type Config struct {
	AdapterID string `json:"adapter_id,omitempty"`
	SSID      string `json:"ssid"`
	Password  string `json:"password"`
	Band      string `json:"band"`
	// Keep the preferred band so turning compatibility off restores it.
	CompatibilityMode bool `json:"compatibility_mode,omitempty"`
}

type Status struct {
	HotspotAdapterID      string   `json:"hotspot_adapter_id,omitempty"`
	HotspotAdapter        string   `json:"hotspot_adapter,omitempty"`
	SessionID             string   `json:"session_id,omitempty"`
	ConfiguredBand        string   `json:"configured_band,omitempty"`
	BandFallback          string   `json:"band_fallback,omitempty"`
	CompatibilityMode     bool     `json:"compatibility_mode,omitempty"`
	ConfiguredAuth        string   `json:"configured_auth,omitempty"`
	TransmitLinkMbps      float64  `json:"transmit_link_mbps,omitempty"`
	ReceiveLinkMbps       float64  `json:"receive_link_mbps,omitempty"`
	Devices               []Device `json:"devices,omitempty"`
	DevicesAvailable      bool     `json:"devices_available"`
	UpdatedAt             string   `json:"updated_at,omitempty"`
	State                 string   `json:"state"`
	SSID                  string   `json:"ssid"`
	Band                  string   `json:"band"`
	Clients               int      `json:"clients"`
	SharedAdapter         string   `json:"shared_adapter"`
	SharingVerified       bool     `json:"sharing_verified"`
	SharingCheck          string   `json:"sharing_check,omitempty"`
	CleanupComplete       bool     `json:"cleanup_complete"`
	HotspotOffConfirmed   *bool    `json:"hotspot_off_confirmed,omitempty"`
	ConfigurationRestored *bool    `json:"configuration_restored,omitempty"`
	CleanupError          string   `json:"cleanup_error,omitempty"`
	Ready                 bool     `json:"ready"`
	Message               string   `json:"message,omitempty"`
	Diagnostics           string   `json:"diagnostics,omitempty"`
	GatewayAddress        string   `json:"gateway_address,omitempty"`
	// IdleTimeout reports Windows' no-client power saving handling;
	// StopReason "windows_off" marks a hotspot Windows turned off by itself.
	IdleTimeout string `json:"idle_timeout,omitempty"`
	StopReason  string `json:"stop_reason,omitempty"`
}

type Device struct {
	MAC   string   `json:"mac"`
	Hosts []string `json:"hosts"`
}

type Adapter struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Upstream    bool   `json:"upstream"`
}

var hotspotAdapterGUID = regexp.MustCompile(`^(?:\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

func (a Adapter) Matches(id string) bool {
	if hotspotAdapterGUID.MatchString(id) {
		return strings.EqualFold(strings.Trim(id, "{}"), strings.Trim(a.ID, "{}"))
	}
	return strings.EqualFold(id, a.Name)
}

func (config Config) Validate() error {
	if config.AdapterID != "" && !hotspotAdapterGUID.MatchString(config.AdapterID) {
		return errors.New("热点发射网卡标识无效，请重新选择网卡")
	}
	if !utf8.ValidString(config.SSID) || strings.TrimSpace(config.SSID) == "" || len(config.SSID) > 32 || strings.ContainsAny(config.SSID, "\x00\r\n") {
		return errors.New("热点名称不能为空，且不能超过 32 个 UTF-8 字节或包含换行")
	}
	if len(config.Password) < 8 || len(config.Password) > 63 {
		return errors.New("热点密码需要 8–63 个 ASCII 字符")
	}
	for _, c := range config.Password {
		if c < 32 || c > 126 {
			return errors.New("热点密码仅支持可打印 ASCII 字符")
		}
	}
	if config.Band != "auto" && config.Band != "2.4" && config.Band != "5" {
		return errors.New("不支持的热点频段")
	}
	return nil
}
