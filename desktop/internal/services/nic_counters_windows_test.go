//go:build windows

package services

import (
	"net"
	"os"
	"testing"
)

// Read-only check of Windows counter access and interface identity.
func TestReadOnlyWindowsNICCounters(t *testing.T) {
	if os.Getenv("HYPOMUX_RUN_NIC_COUNTER_TEST") != "1" {
		t.Skip("set HYPOMUX_RUN_NIC_COUNTER_TEST=1 to read live Windows counters")
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	metadata := adapterPlatformMetadata()
	var read int
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || isHypoMuxManagedAdapter(iface.Name) {
			continue
		}
		adapter := AdapterView{ID: metadata[iface.Index].StableID, IfIndex: iface.Index}
		counters := readNICCounters(adapter)
		if counters.LUID == 0 {
			t.Fatalf("cannot read active interface %d", iface.Index)
		}
		read++
		adapter.ID = "{ffffffff-ffff-ffff-ffff-ffffffffffff}"
		if readNICCounters(adapter).LUID != 0 {
			t.Fatal("an adapter with a recycled index was accepted")
		}
	}
	if read == 0 {
		t.Fatal("expected an active Windows interface")
	}
	t.Logf("verified %d live interface(s)", read)
}
