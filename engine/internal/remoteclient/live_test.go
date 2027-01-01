package remoteclient_test

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
)

func TestLiveTCPPathAccounting(t *testing.T) {
	for _, mode := range []string{carrier.TCP, carrier.QUIC} {
		t.Run(mode, func(t *testing.T) {
			f := newTransportFixture(t, 2, flow.Options{}, service, mode)
			live := new(flow.Monitor)
			f.exit.Options.Live = live
			f.exit.Transports = []string{mode, mode}
			at := time.Now()
			for i := range 2 {
				live.Sample(i, 100+i, at)
			}
			f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
			app := f.dial(t)
			payload := bytes.Repeat([]byte("verified"), 128<<10)
			if _, err := app.Write(payload); err != nil {
				t.Fatal(err)
			}
			out := make([]byte, len(payload))
			if _, err := io.ReadFull(app, out); err != nil || !bytes.Equal(payload, out) {
				t.Fatal(err)
			}
			var first [2]flow.PathSample
			// A fast loopback echo can finish before the first SYNC reply.
			// Poll at the baseline timestamp so Sample does not drain the
			// byte counters used by the two one-second intervals below.
			deadline := time.Now().Add(2 * time.Second)
			for i := range first {
				for live.Sample(i, 100+i, at).RTTMS <= 0 && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
				}
				first[i] = live.Sample(i, 100+i, at.Add(time.Second))
				p := first[i]
				if p.State != "active" || p.TCP != 1 || p.UDP != 0 || p.RTTMS <= 0 || p.UpBPS == 0 || p.DownBPS == 0 {
					t.Fatal(p)
				}
			}
			if err := app.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadAll(app); err != nil {
				t.Fatal(err)
			}
			stats := f.verify(t, len(payload), len(payload))
			for i, path := range stats.Paths {
				last := live.Sample(i, 100+i, at.Add(2*time.Second))
				if last.State != "idle" || last.TCP != 0 || first[i].UpBPS+last.UpBPS != path.Delivered*8 || first[i].DownBPS+last.DownBPS != path.Received*8 {
					t.Fatal("live data differs from final path accounting", i, first[i], last, path)
				}
			}
		})
	}
}
