package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"probe/internal/protocol"
)

// Linux 只读内核汇总值。gopsutil 的 Connections 会遍历所有进程的
// /proc/<pid>/fd 来查找连接归属，高连接数主机上每次采集的开销很大。
func fillConnectionCounts(m *protocol.Metrics) {
	m.TCPUnavailable, m.UDPUnavailable = true, true
	root := os.Getenv("HOST_PROC")
	if root == "" {
		root = "/proc"
	}
	for _, name := range []string{"sockstat", "sockstat6"} {
		data, err := os.ReadFile(filepath.Join(root, "net", name))
		if err != nil {
			// 例如未启用 IPv6 时没有 sockstat6。保留可读部分，不回退到进程扫描。
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				continue
			}
			switch fields[0] {
			case "TCP:", "TCP6:":
				if n, ok := sockstatValue(fields[1:], "inuse"); ok {
					m.TCPUnavailable = false
					m.TCPConnCount += n
					// 两个地址族的 TIME_WAIT 都由 sockstat 汇总一次。
					if fields[0] == "TCP:" {
						tw, _ := sockstatValue(fields[1:], "tw")
						m.TCPConnCount += tw
					}
				}
			case "UDP:", "UDP6:":
				if n, ok := sockstatValue(fields[1:], "inuse"); ok {
					m.UDPUnavailable = false
					m.UDPConnCount += n
				}
			}
		}
	}
}

func sockstatValue(fields []string, key string) (uint64, bool) {
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] == key {
			n, err := strconv.ParseUint(fields[i+1], 10, 32)
			return n, err == nil
		}
	}
	return 0, false
}
