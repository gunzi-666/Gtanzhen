//go:build !linux

package agent

import "github.com/shirou/gopsutil/v3/net"

func connectionCounts() (tcp, udp uint64) {
	if conns, err := net.Connections("tcp"); err == nil {
		tcp = uint64(len(conns))
	}
	if conns, err := net.Connections("udp"); err == nil {
		udp = uint64(len(conns))
	}
	return tcp, udp
}
