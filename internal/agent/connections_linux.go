package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux 只读内核汇总值。gopsutil 的 Connections 会遍历所有进程的
// /proc/<pid>/fd 来查找连接归属，高连接数主机上每次采集的开销很大。
func connectionCounts() (tcp, udp uint64) {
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
			case "TCP:":
				// 两个地址族的 TIME_WAIT 都记在 sockstat 的 tw 中，只加一次。
				tcp += sockstatValue(fields[1:], "inuse") + sockstatValue(fields[1:], "tw")
			case "TCP6:":
				tcp += sockstatValue(fields[1:], "inuse")
			case "UDP:", "UDP6:":
				udp += sockstatValue(fields[1:], "inuse")
			}
		}
	}
	return tcp, udp
}

func sockstatValue(fields []string, key string) uint64 {
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] == key {
			n, err := strconv.ParseUint(fields[i+1], 10, 32)
			if err != nil {
				return 0
			}
			return n
		}
	}
	return 0
}
