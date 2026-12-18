// Package agent 实现探针端：采集指标、维护 WS 连接、执行下发任务。
package agent

import (
	"context"
	"crypto/rand"
	"fmt"
	"runtime"
	"time"

	"probe/internal/protocol"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
)

type interfaceBytes struct {
	in, out uint64
}

// 同一采集器重连时保留标识和累计值。每张网卡独立计算，防止新增网卡的历史流量被算入。
type netCounter struct {
	id       string
	last     map[string]interfaceBytes
	total    interfaceBytes
	lastTime time.Time
}

// Collector 负责采集主机静态信息与动态指标。
type Collector struct {
	net netCounter
}

// NewCollector 创建采集器。
func NewCollector() *Collector {
	return &Collector{}
}

// HostInfo 采集主机静态信息（上线时调用一次）。
func (c *Collector) HostInfo() protocol.HostInfo {
	info := protocol.HostInfo{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
	}

	if hi, err := host.Info(); err == nil {
		info.Hostname = hi.Hostname
		info.Platform = hi.Platform
		info.PlatformVersion = hi.PlatformVersion
		info.KernelVersion = hi.KernelVersion
		info.Virtualization = hi.VirtualizationSystem
		info.BootTime = hi.BootTime
		if hi.OS != "" {
			info.OS = hi.OS
		}
	}

	if cpus, err := cpu.Info(); err == nil {
		for _, ci := range cpus {
			info.CPU = append(info.CPU, fmt.Sprintf("%s %d Cores", ci.ModelName, ci.Cores))
		}
	}
	if len(info.CPU) == 0 {
		if n, err := cpu.Counts(true); err == nil {
			info.CPU = append(info.CPU, fmt.Sprintf("%d Cores", n))
		}
	}

	if vm, err := mem.VirtualMemory(); err == nil {
		info.MemTotal = vm.Total
	}
	if sm, err := mem.SwapMemory(); err == nil {
		info.SwapTotal = sm.Total
	}
	if usage, err := disk.Usage(rootPath()); err == nil {
		info.DiskTotal = usage.Total
	}

	// 自测公网 IPv4/IPv6：连接来源地址只有一个（双栈机器通常走 v6），
	// 两个都要就得 Agent 自己探测后上报。
	info.IPv4, info.IPv6 = PublicIPs()

	return info
}

// Metrics 采集一次动态指标。
func (c *Collector) Metrics(ctx context.Context) protocol.Metrics {
	var m protocol.Metrics

	if percents, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(percents) > 0 {
		m.CPU = percents[0]
	}

	if vm, err := mem.VirtualMemory(); err == nil {
		m.MemUsed = vm.Used
	}
	if sm, err := mem.SwapMemory(); err == nil {
		m.SwapUsed = sm.Used
	}
	if usage, err := disk.Usage(rootPath()); err == nil {
		m.DiskUsed = usage.Used
	}

	if l, err := load.Avg(); err == nil {
		m.Load1 = l.Load1
		m.Load5 = l.Load5
		m.Load15 = l.Load15
	}

	c.fillNetwork(&m)

	m.TCPConnCount, m.UDPConnCount = connectionCounts()
	if pids, err := process.Pids(); err == nil {
		m.ProcessCount = uint64(len(pids))
	}
	if up, err := host.Uptime(); err == nil {
		m.Uptime = up
	}

	return m
}

// fillNetwork 采集失败时不覆盖上一次成功的读数。
func (c *Collector) fillNetwork(m *protocol.Metrics) {
	counters, err := net.IOCounters(true)
	if err != nil || len(counters) == 0 {
		return
	}
	c.net.sample(m, counters, time.Now())
}

func (n *netCounter) sample(m *protocol.Metrics, counters []net.IOCountersStat, now time.Time) {
	if n.id == "" {
		n.id = rand.Text()
	}
	var delta interfaceBytes
	next := make(map[string]interfaceBytes, len(counters))
	for _, nic := range counters {
		cur := interfaceBytes{nic.BytesRecv, nic.BytesSent}
		next[nic.Name] = cur
		if prev, ok := n.last[nic.Name]; ok {
			if cur.in >= prev.in {
				delta.in += cur.in - prev.in
			}
			if cur.out >= prev.out {
				delta.out += cur.out - prev.out
			}
		}
	}
	n.total.in += delta.in
	n.total.out += delta.out
	m.NetCounterID = n.id
	m.NetInTransfer, m.NetOutTransfer = n.total.in, n.total.out
	if elapsed := now.Sub(n.lastTime).Seconds(); !n.lastTime.IsZero() && elapsed > 0 {
		m.NetInSpeed = uint64(float64(delta.in) / elapsed)
		m.NetOutSpeed = uint64(float64(delta.out) / elapsed)
	}
	n.last, n.lastTime = next, now
}

// rootPath 返回统计磁盘用量的根路径，按平台区分。
func rootPath() string {
	if runtime.GOOS == "windows" {
		return "C:\\"
	}
	return "/"
}
