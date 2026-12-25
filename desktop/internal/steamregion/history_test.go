package steamregion

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

func runLog(hour, cell int, rates ...int) string {
	var log strings.Builder
	line := func(m, s int, msg string) { fmt.Fprintf(&log, "[2026-12-25 %02d:%02d:%02d] %s\n", hour, m, s, msg) }
	line(0, 0, fmt.Sprintf("Got 13 download sources and 0 caching proxies via directory (CellID %d / Launcher 0)", cell))
	line(0, 1, "AppID 123456 App update changed : Running Update,Downloading,Staging,")
	line(0, 3, "HTTP (CDN,4) - cache1.steamcontent.com (5.6.7.8:80 / 5.6.7.8:80, host: cache1.steamcontent.com) request")
	for i, v := range rates {
		line(i+1, 0, fmt.Sprintf("Current download rate: %d.000 Mbps", v))
	}
	line(len(rates), 30, "AppID 123456 App update changed : Running Update,Downloading,Stopping,")
	line(len(rates), 31, "Current download rate: 1.100 Mbps")
	return log.String()
}

func TestSteamRegionRecommendation(t *testing.T) {
	log := runLog(1, 33, 360, 340, 4000) + runLog(2, 33, 300, 300) + runLog(3, 170, 105, 100) + runLog(4, 64, 900)
	report := Analyze([]byte(log), testNow, map[int]string{33: "cn_hongkong"})
	if report.Latest != 64 || report.Target != 33 || len(report.Peers) != 1 || report.Peers[0].IP != "5.6.7.8" || len(report.Regions) != 3 {
		t.Fatal(report)
	}
	for _, r := range report.Regions {
		if r.Cell == 33 && (r.Median != 330 || r.Runs != 2 || r.Samples != 5 || r.Name != "cn_hongkong") {
			t.Fatal(r)
		}
	}
	data, _ := json.Marshal(report)
	for _, text := range []string{"123456", "5.6.7.8", "steamcontent", "AppID"} {
		if bytes.Contains(data, []byte(text)) {
			t.Fatal("private data leaked")
		}
	}
	if got := Analyze([]byte(runLog(1, 33, 115, 115)+runLog(2, 170, 100, 100)), testNow, nil); got.Target != 170 {
		t.Fatal("noise caused a switch", got)
	}
}

func TestSteamRegionFiltersAmbiguousTraffic(t *testing.T) {
	log := runLog(1, 33, 100, 100)
	for name, test := range map[string]string{
		"expired": strings.ReplaceAll(log, "2026-12", "2026-10"),
		"cache":   strings.Replace(log, "HTTP (CDN", "Enabling local content cache (CDN", 1),
		"overlap": strings.Replace(log, "HTTP (CDN", "AppID 444 App update changed : Running Update,Downloading, (CDN", 1),
		"verify":  strings.ReplaceAll(log, "Downloading", "Verifying"),
		"tail":    strings.Replace(log, "02:30", "02:03", 1),
		"unknown": strings.Replace(log, "CellID", "Zone", 1),
		"noisy":   strings.Replace(log, "02:00", "01:02", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if r := Analyze([]byte(test), testNow, nil); r.Target != 0 || len(r.Peers) != 0 {
				t.Fatal(r)
			}
		})
	}
	for _, ip := range []string{"198.18.0.2", "127.0.0.1", "10.1.0.2", "[fc00::2]", "[::ffff:127.0.0.1]", "100.65.0.1"} {
		r := Analyze([]byte(strings.ReplaceAll(log, "5.6.7.8", ip)), testNow, nil)
		if len(r.Peers) != 0 {
			t.Fatalf("accepted %s", ip)
		}
	}
}

func TestSteamRegionCatalogAndReader(t *testing.T) {
	data := &bytes.Buffer{}
	u32 := func(i uint32) { _ = binary.Write(data, binary.LittleEndian, i) }
	data.Write(make([]byte, 16))
	u32(7)
	u32(0)
	data.WriteByte(0)
	u32(1)
	data.WriteByte(0)
	u32(2)
	data.WriteByte(1)
	u32(3)
	data.WriteString("cn_hongkong\x00")
	data.WriteByte(2)
	u32(4)
	u32(1)
	data.Write([]byte{8, 8})
	binary.LittleEndian.PutUint32(data.Bytes(), 0x07564429)
	binary.LittleEndian.PutUint32(data.Bytes()[20:], uint32(data.Len()-24))
	binary.LittleEndian.PutUint64(data.Bytes()[8:], uint64(data.Len()))
	u32(5)
	data.WriteString("other\x00client_cell_list\x0033\x00loc_name\x00steamchina\x00")
	if c := catalog(bytes.NewReader(data.Bytes())); c[33] != "cn_hongkong" {
		t.Fatal(c)
	}
	for i := 0; i < data.Len(); i++ {
		_ = catalog(bytes.NewReader(data.Bytes()[:i]))
	}
	dir := t.TempDir()
	reader := Reader{}
	if r := reader.read(dir, testNow); r.State != "unavailable" {
		t.Fatal(r)
	}
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", "content_log.txt"), []byte(runLog(1, 33, 420, 450)), 0600); err != nil {
		t.Fatal(err)
	}
	if r := reader.read(dir, testNow); r.Target != 33 || r.Regions[0].Name != "" {
		t.Fatal(r)
	}
}

func TestSteamLocalReport(t *testing.T) {
	if os.Getenv("HYPOMUX_TEST_STEAM_LOCAL") != "1" {
		t.Skip("opt-in, local metadata only")
	}
	var reader Reader
	got := reader.Read(time.Now())
	if got.State == "unavailable" {
		t.Fatal("Steam download log unavailable")
	}
	t.Logf("region names=%d latest=%d target=%d hints=%d", len(reader.names), got.Latest, got.Target, len(got.Peers))
	for _, r := range got.Regions {
		t.Logf("cell=%d %s samples=%d runs=%d median=%.1f", r.Cell, r.Name, r.Samples, r.Runs, r.Median)
	}
}
