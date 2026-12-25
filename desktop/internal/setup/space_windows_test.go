//go:build windows

package setup

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSpaceBudgetByDrive(t *testing.T) {
	items := []Item{
		{"D:\\Apps\\hypomux.exe", "T:\\temp\\hypomux.exe"},
		{"D:\\Apps\\uninstall.exe", ""},
		{"d:\\Apps\\bin\\sing-box.exe", "T:\\temp\\sing-box.exe"},
		{"C:\\Core\\bin\\sing-box.exe", "T:\\temp\\sing-box.exe"},
		{"C:\\Desktop\\HypoMux.lnk", ""},
	}
	sizes := map[string]uint64{"hypomux.exe": 10 * mib, "sing-box.exe": 70 * mib}
	old := map[string]uint64{items[2].Target: 60 * mib, items[3].Target: 61 * mib}
	for _, tc := range []struct {
		name    string
		count   int
		extract bool
		backups map[string]uint64
		want    map[string]uint64
	}{
		// The helper is already extracted. The service gets an independent
		// installed copy but consumes no extra extraction or staging space.
		{"fresh machine", 5, true, nil, map[string]uint64{
			"C:": transactionReserve + 150*mib + (64 << 10), "D:": 85 * mib, "T:": 70 * mib}},
		{"upgrade after extraction", 5, false, old, map[string]uint64{
			"C:": transactionReserve + 271*mib + (64 << 10), "D:": 85 * mib}},
		{"user", 3, true, nil, map[string]uint64{
			"C:": transactionReserve + 80*mib, "D:": 85 * mib, "T:": 70 * mib}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := spaceByDrive("c:\\Journal", items[:tc.count], sizes, tc.backups, tc.extract, 5*mib)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v: %v", got, tc.want, err)
			}
		})
	}
	for i := range items {
		items[i].Target = "C:" + items[i].Target[2:]
		if items[i].Source != "" {
			items[i].Source = "C:" + items[i].Source[2:]
		}
	}
	got, err := spaceByDrive("C:\\Journal", items, sizes, nil, true, 0)
	// Unsigned single-pass build uses a conservative uninstaller estimate.
	if err != nil || len(got) != 1 || got["C:"] != transactionReserve+(80+70+150+14)*mib+(64<<10) {
		t.Fatalf("single volume estimate: %v, %v", got, err)
	}
}

func TestCheckVolumes(t *testing.T) {
	needs := map[string]uint64{"C:": 200 * mib, "D:": 100 * mib}
	for _, tc := range []struct {
		name  string
		c, d  uint64
		alias bool
		want  string
	}{
		{"exact fit", 201 * mib, 101 * mib, false, ""},
		{"system short", 201*mib - 1, 500 * mib, false, "C: requires 201 MiB, available 200 MiB"},
		{"destination short", 500 * mib, 100 * mib, false, "D: requires 101 MiB, available 100 MiB"},
		{"both short", 0, 0, false, "C: requires 201 MiB, available 0 MiB\nD: requires 101 MiB, available 0 MiB"},
		{"alias", 270 * mib, 270 * mib, true, "C: / D: requires 301 MiB, available 270 MiB"},
		{"same volume exact", 301 * mib, 301 * mib, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkVolumes(needs, func(drive string) (string, uint64, error) {
				if drive == "C:" {
					return "primary", tc.c, nil
				}
				if tc.alias {
					return "primary", tc.d, nil
				}
				return "other", tc.d, nil
			})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	failure := errors.New("not mounted")
	if err := checkVolumes(needs, func(drive string) (string, uint64, error) { return "", 0, failure }); !errors.Is(err, failure) {
		t.Fatalf("volume query error ignored: %v", err)
	}
	if err := checkVolumes(map[string]uint64{"C:": math.MaxUint64}, func(drive string) (string, uint64, error) { return drive, 1, nil }); err == nil {
		t.Fatal("overflow was accepted")
	}
}

func TestSpaceManifestAndWindowsProbe(t *testing.T) {
	const raw = "hypomux-ui.exe=2 hypomux-cli.exe=3 hypomux-engine.exe=4 sing-box.exe=5 wintun.dll=6"
	for _, s := range []string{"", raw + " wintun.dll=6", raw + " unknown.exe=2", raw[:len(raw)-1] + "0", raw[:len(raw)-1] + "-3", raw[:len(raw)-1] + "18446744073709551616"} {
		if _, err := parsePayloadSizes(s); err == nil {
			t.Fatalf("bad size list accepted: %q", s)
		}
	}
	sizes, err := parsePayloadSizes(raw)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	payload, install := filepath.Join(root, "temp"), filepath.Join(root, "安装 目录")
	if err := os.Mkdir(payload, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(payload, "hypomux.exe"), "helper")
	for _, machine := range []bool{true, false} {
		p := windowsPlatform{machine: machine, coreBin: filepath.Join(root, "core", "bin")}
		items, err := installationTargets(install, payload, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkInstallSpace(root, items, p, sizes, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(install); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("space check created installation directory")
		}
		if err := checkInstallSpace(root, items, p, nil, 0); err == nil {
			t.Fatal("post-extraction check ignored missing files")
		}
		tooLarge := map[string]uint64{}
		for k, v := range sizes {
			tooLarge[k] = v
		}
		tooLarge["sing-box.exe"] = 1 << 55
		if err := checkInstallSpace(root, items, p, tooLarge, 0); err == nil || !strings.Contains(err.Error(), "available") {
			t.Fatalf("insufficient space not reported: %v", err)
		}
	}
	for name := range sizes {
		mustWrite(t, filepath.Join(payload, name), "real bytes")
	}
	p := windowsPlatform{machine: true, coreBin: filepath.Join(root, "core", "bin")}
	items, err := makePlan(install, payload, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkInstallSpace(root, items, p, nil, 1024); err != nil {
		t.Fatal(err)
	}
}
