package agent

import (
	"os"
	"path/filepath"
	"probe/internal/protocol"
	"testing"
)

func TestConnectionCounts(t *testing.T) {
	tests := []struct {
		name         string
		sockstat     string
		sockstat6    string
		tcp, udp     uint64
		noTCP, noUDP bool
	}{
		{
			name: "dual stack",
			sockstat: "sockets: used 100\n" +
				"TCP: inuse 12 orphan 2 tw 7 alloc 20 mem 5\n" +
				"UDP: inuse 4 mem 9\nUDPLITE: inuse 8\n",
			sockstat6: "TCP6: inuse 3\nUDP6: inuse 1\nRAW6: inuse 6\n",
			tcp:       22, udp: 5,
		},
		{
			name:     "IPv6 disabled",
			sockstat: "TCP: tw 3  orphan 1  inuse 100000\nUDP:\tinuse 5",
			tcp:      100003, udp: 5,
		},
		{
			name:      "only sockstat6 readable",
			sockstat6: "TCP6: inuse 8\nUDP6: inuse 9\n",
			tcp:       8, udp: 9,
		},
		{
			name:      "invalid or missing fields",
			sockstat:  "TCP: inuse 3 tw bad\nUDP: inuse -1\n",
			sockstat6: "TCP6: inuse\nUDP6: inuse 2\n",
			tcp:       3, udp: 2,
		},
		{name: "no summaries", noTCP: true, noUDP: true},
		{name: "zero TCP without UDP", sockstat: "TCP: inuse 0 tw 0\n", noUDP: true},
		{name: "UDP without valid TCP", sockstat: "TCP: inuse -1\nUDP: inuse 0\n", noTCP: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOST_PROC", root)
			dir := filepath.Join(root, "net")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{"sockstat": tt.sockstat, "sockstat6": tt.sockstat6} {
				if data != "" {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			var m protocol.Metrics
			fillConnectionCounts(&m)
			if m.TCPUnavailable != tt.noTCP || m.UDPUnavailable != tt.noUDP {
				t.Fatalf("bad availability: %+v", m)
			}
			tcp, udp := m.TCPConnCount, m.UDPConnCount
			if tcp != tt.tcp || udp != tt.udp {
				t.Fatalf("got TCP=%d UDP=%d, want TCP=%d UDP=%d", tcp, udp, tt.tcp, tt.udp)
			}
		})
	}
}
