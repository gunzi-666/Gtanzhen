//go:build !linux

package agent

import (
	"github.com/shirou/gopsutil/v3/net"
	"probe/internal/protocol"
)

func fillConnectionCounts(m *protocol.Metrics) {
	if conns, err := net.Connections("tcp"); err == nil {
		m.TCPConnCount = uint64(len(conns))
	} else {
		m.TCPUnavailable = true
	}
	if conns, err := net.Connections("udp"); err == nil {
		m.UDPConnCount = uint64(len(conns))
	} else {
		m.UDPUnavailable = true
	}
}
