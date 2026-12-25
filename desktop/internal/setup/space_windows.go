//go:build windows

package setup

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	mib = 1 << 20
	// Two journal generations (up to 4 MiB each), registry exports and logs.
	transactionReserve = 12 * mib
	// Directory entries, allocation rounding and filesystem metadata.
	volumeReserve = mib
)

var errSpaceCheck = errors.New("disk space check failed")

func parsePayloadSizes(raw string) (map[string]uint64, error) {
	sizes := make(map[string]uint64)
	for _, pair := range strings.Fields(raw) {
		name, value, ok := strings.Cut(pair, "=")
		n, err := strconv.ParseUint(value, 10, 63)
		if !ok || !isPayloadDigestName(name) || sizes[name] != 0 || err != nil || n == 0 {
			return nil, fmt.Errorf("invalid payload size: %s", pair)
		}
		sizes[name] = n
	}
	if len(sizes) != len(payloadDigestNames) {
		return nil, errors.New("incomplete payload sizes")
	}
	return sizes, nil
}

// expected is present only before NSIS extracts the remaining payload. The
// helper itself is already on disk in both passes, as is the installer.
func checkInstallSpace(root string, items []Item, p windowsPlatform, expected map[string]uint64, uninstaller uint64) error {
	sizes := make(map[string]uint64)
	old := make(map[string]uint64)
	for _, item := range items {
		if err := p.ValidateTarget(item.Target); err != nil {
			return err
		}
		if info, err := os.Lstat(item.Target); err == nil {
			old[item.Target] = uint64(info.Size())
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if item.Source == "" {
			continue
		}
		name := filepath.Base(item.Source)
		if n := expected[name]; n > 0 {
			sizes[name] = n
		} else {
			info, err := os.Lstat(item.Source)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() <= 0 {
				return fmt.Errorf("invalid payload size: %s", name)
			}
			sizes[name] = uint64(info.Size())
		}
	}
	needs, err := spaceByDrive(root, items, sizes, old, expected != nil, uninstaller)
	if err != nil {
		return err
	}
	if err := checkVolumes(needs, probeVolume); err != nil {
		return fmt.Errorf("%w: %w", errSpaceCheck, err)
	}
	return nil
}

// Keep per-destination backups separate. A shared source is extracted and
// staged once but its installed copies may belong to different volumes.
func spaceByDrive(root string, items []Item, sizes, old map[string]uint64, extracting bool, uninstaller uint64) (map[string]uint64, error) {
	needs := make(map[string]uint64)
	var invalid error
	add := func(path string, n uint64) {
		drive := strings.ToUpper(filepath.VolumeName(path))
		if drive == "" || n > math.MaxUint64-needs[drive] {
			invalid = fmt.Errorf("invalid space estimate for %s", path)
			return
		}
		needs[drive] += n
	}
	add(root, transactionReserve)
	if uninstaller == 0 {
		// WriteUninstaller embeds the helper and recovery engine. Its final
		// size is unavailable during an unsigned, single-pass NSIS build.
		helper, engine := sizes["hypomux.exe"], sizes["hypomux-engine.exe"]
		if helper > math.MaxUint64-4*mib || engine > math.MaxUint64-4*mib-helper {
			return nil, errors.New("invalid uninstaller estimate")
		}
		uninstaller = helper + engine + 4*mib
	}
	seen := make(map[string]bool)
	for _, item := range items {
		previous := old[item.Target]
		add(root, previous)
		var n uint64
		switch {
		case item.Source != "":
			name := filepath.Base(item.Source)
			n = sizes[name]
			if n == 0 {
				return nil, fmt.Errorf("missing size of %s", name)
			}
			if !seen[item.Source] {
				seen[item.Source] = true
				add(root, n)
				if extracting && name != "hypomux.exe" {
					add(item.Source, n)
				}
			}
		case filepath.Base(item.Target) == "uninstall.exe":
			n = uninstaller
		default:
			n = 64 << 10 // Shortcut created by NSIS.
		}
		// Reserve the full new file. Old files can be compressed or sparse,
		// so their logical sizes are not guaranteed free space on replacement.
		add(item.Target, n)
	}
	return needs, invalid
}

// The setup paths have passed noLinks, so no intermediate volume mount can
// redirect a write. Group multiple drive letters for one volume by its GUID.
func probeVolume(drive string) (string, uint64, error) {
	root, err := windows.UTF16PtrFromString(drive + "\\")
	if err != nil {
		return "", 0, err
	}
	var guid [64]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &guid[0], uint32(len(guid))); err != nil {
		return "", 0, err
	}
	var available uint64
	if err := windows.GetDiskFreeSpaceEx(root, &available, nil, nil); err != nil {
		return "", 0, err
	}
	return windows.UTF16ToString(guid[:]), available, nil
}

func checkVolumes(needs map[string]uint64, probe func(string) (string, uint64, error)) error {
	type volume struct {
		drives              string
		required, available uint64
	}
	drives := make([]string, 0, len(needs))
	for drive := range needs {
		drives = append(drives, drive)
	}
	sort.Strings(drives)
	byID := make(map[string]*volume)
	var ordered []*volume
	for _, drive := range drives {
		id, free, err := probe(drive)
		if err != nil {
			return fmt.Errorf("cannot check free space on %s %w", drive, err)
		}
		v := byID[id]
		if v == nil {
			v = &volume{drive, volumeReserve, free}
			byID[id] = v
			ordered = append(ordered, v)
		} else {
			v.drives += " / " + drive
			v.available = min(v.available, free)
		}
		if needs[drive] > math.MaxUint64-v.required {
			return errors.New("invalid total space estimate")
		}
		v.required += needs[drive]
	}
	var result error
	for _, v := range ordered {
		if v.available < v.required {
			result = errors.Join(result, fmt.Errorf("%s requires %d MiB, available %d MiB",
				v.drives, 1+(v.required-1)/mib, v.available/mib))
		}
	}
	return result
}
