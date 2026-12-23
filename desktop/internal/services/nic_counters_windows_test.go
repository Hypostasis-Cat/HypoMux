//go:build windows

package services

import (
	"net"
	"os"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"golang.org/x/sys/windows"
)

func TestWindowsInterfaceOctets(t *testing.T) {
	row := windows.MibIfRow2{
		InterfaceLuid: 7, InOctets: 1 << 40, InUcastOctets: 200, InMulticastOctets: 30, InBroadcastOctets: 1,
		OutUcastOctets: 700, OutMulticastOctets: 60, OutBroadcastOctets: 2, OutUcastPkts: 100,
	}
	var meter observe.Throughput
	read := func(second int64) *observe.Rate {
		return meter.UpdateNIC(time.Unix(second, 0), map[string]observe.NICCounters{"wifi": interfaceOctets(&row)}).Total
	}
	if c := interfaceOctets(&row); c.Received != 1<<40 || c.Sent != 762 || c.SplitReceived || !c.SplitSent {
		t.Fatalf("unexpected interface counters: %+v", c)
	}
	read(1)
	row.InOctets += 8192
	row.OutUcastOctets += 512
	if got := read(2); got == nil || got.Download != 8192 || got.Upload != 512 {
		t.Fatal("split counters lost", got)
	}
	row.OutOctets = 1 << 42
	if got := read(3); got != nil {
		t.Fatal("changing counter families caused a spike", got)
	}
	row.InOctets = 0
	if got := read(4); got != nil {
		t.Fatal("did not reset the receive baseline", got)
	}
	row.InMulticastOctets += 42
	if got := read(5); got == nil || got.Download != 42 || got.Upload != 0 {
		t.Fatal("failed to recover after a counter switch", got)
	}
}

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
		basic := windows.MibIfRow2{InterfaceIndex: uint32(iface.Index)}
		if err := readBasicInterfaceRow(&basic); err != nil || basic.InterfaceLuid != counters.LUID ||
			basic.InterfaceGuid.String() != adapter.ID || basic.OperStatus != windows.IfOperStatusUp {
			t.Fatalf("GetIfEntry2 fallback failed for interface %d: %v", iface.Index, err)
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
