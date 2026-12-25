package services

import (
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestLocalQuotaReconciliation(t *testing.T) {
	now := time.Now()
	links := []config.LocalLink{{ID: "usb", Daily: 1, Monthly: 2}}
	var u LinkUsage
	u.roll(now)
	u.add(1 << 20)
	rows := []adapterTelemetry{{Name: "phone"}}
	get := func(at time.Time) string {
		return pendingQuota(links, map[string]LinkUsage{"usb": u}, map[string]string{"phone": "usb"}, rows, at)["phone"]
	}
	if get(now) != "day" {
		t.Fatal("missing notice")
	}
	rows[0].Quota = "day"
	if get(now) != "" {
		t.Fatal("duplicate notice")
	}
	u.add(1 << 20)
	if get(now) != "month" {
		t.Fatal("daily exclusion hid monthly limit")
	}
	if get(now.AddDate(0, 2, 0)) != "" {
		t.Fatal("stale exclusion")
	}
}
