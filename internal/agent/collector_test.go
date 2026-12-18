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

// 同一网卡临时归零不能把开机以来累计流量重新记一遍，另一方向和其它网卡仍要正常采集。
func TestTemporaryInterfaceCounterDrop(t *testing.T) {
	const high = uint64(1) << 50
	for _, low := range []uint64{0, 42, high - 1} {
		var n netCounter
		when := time.Unix(100, 0)
		for i, cur := range []uint64{high, high + 100, low, low, high + 130} {
			var m protocol.Metrics
			n.sample(&m, []net.IOCountersStat{
				{Name: "wan", BytesRecv: cur, BytesSent: high + uint64(i)*10},
				{Name: "vpn", BytesRecv: uint64(i) * 4, BytesSent: uint64(i) * 6},
			}, when)
			if i == 4 {
				if m.NetInTransfer != 146 || m.NetOutTransfer != 64 {
					t.Fatalf("low=%d, cumulative in/out %d/%d", low, m.NetInTransfer, m.NetOutTransfer)
				}
				// wan 恢复时的 30 字节分摊至 6 秒，vpn 仍按 2 秒计算。
				if m.NetInSpeed != 7 || m.NetOutSpeed != 8 {
					t.Fatalf("low=%d, speed %d/%d", low, m.NetInSpeed, m.NetOutSpeed)
				}
			}
			when = when.Add(2 * time.Second)
		}
	}
}

func TestInterfaceCountersResetIndependently(t *testing.T) {
	var n netCounter
	steps := []struct{ in, out, expectedIn, expectedOut uint64 }{
		{1000, 2000, 0, 0},
		{25, 2010, 0, 10},
		{35, 0, 10, 10},
		{40, 2020, 15, 20},
		{50, 0, 25, 20},
		{60, 10, 35, 30},
	}
	for i, step := range steps {
		var m protocol.Metrics
		n.sample(&m, []net.IOCountersStat{{Name: "wan", BytesRecv: step.in, BytesSent: step.out}}, time.Unix(int64(i), 0))
		if m.NetInTransfer != step.expectedIn || m.NetOutTransfer != step.expectedOut {
			t.Fatalf("step %d totals=%d/%d", i, m.NetInTransfer, m.NetOutTransfer)
		}
	}
}
