package agent

import (
	"testing"
	"time"

	"probe/internal/protocol"

	"github.com/shirou/gopsutil/v3/net"
)

func TestNetworkCounters(t *testing.T) {
	var n netCounter
	var baseline string
	now := time.Now()
	nic := func(name string, in, out uint64) net.IOCountersStat {
		return net.IOCountersStat{Name: name, BytesRecv: in, BytesSent: out}
	}
	check := func(in, out, down, up uint64, readings ...net.IOCountersStat) {
		t.Helper()
		var m protocol.Metrics
		n.sample(&m, readings, now)
		if baseline == "" {
			baseline = m.NetCounterID
		}
		if baseline == "" || m.NetCounterID != baseline || m.NetInTransfer != in || m.NetOutTransfer != out || m.NetInSpeed != down || m.NetOutSpeed != up {
			t.Fatalf("bad counters %+v", m)
		}
		now = now.Add(2 * time.Second)
	}
	const pb = 1 << 50
	check(0, 0, 0, 0, nic("wan", pb, 2*pb))
	check(10, 4, 5, 2, nic("wan", pb+10, 2*pb+4), nic("tun", pb, pb))
	check(20, 12, 5, 4, nic("tun", pb+4, pb+4), nic("wan", pb+16, 2*pb+8))
	check(22, 16, 1, 2, nic("wan", pb+18, 2*pb+12))
	check(22, 20, 0, 2, nic("wan", 100, 2*pb+16), nic("tun", pb, pb))
	var other netCounter
	var m protocol.Metrics
	other.sample(&m, []net.IOCountersStat{nic("wan", pb, pb)}, now)
	if m.NetCounterID == baseline || m.NetInTransfer != 0 {
		t.Fatal("new collector reused old baseline")
	}
}
