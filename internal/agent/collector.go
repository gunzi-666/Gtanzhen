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

// 某方向读数回落时，暂存回落前的高位和时间。下一次增长若回到高位，
// 则忽略中间的低读数；若仍低于高位，则确认计数器已重置。
type counterReading struct {
	value, beforeDrop uint64
	beforeDropAt      time.Time
}

func (c *counterReading) advance(value uint64, prevAt, now time.Time) (delta uint64, speed float64) {
	prev := c.value
	c.value = value
	if value < prev && c.beforeDrop == 0 {
		c.beforeDrop, c.beforeDropAt = prev, prevAt
	}
	if value <= prev {
		return 0, 0
	}
	if c.beforeDrop != 0 && value >= c.beforeDrop {
		prev, prevAt = c.beforeDrop, c.beforeDropAt
	}
	c.beforeDrop, c.beforeDropAt = 0, time.Time{}
	delta = value - prev
	if elapsed := now.Sub(prevAt).Seconds(); elapsed > 0 {
		speed = float64(delta) / elapsed
	}
	return delta, speed
}

type interfaceCounters struct {
	in, out counterReading
}

// 同一采集器重连时保留标识和累计值。每张网卡独立计算，防止新增网卡的历史流量被算入。
type netCounter struct {
	id                string
	last              map[string]interfaceCounters
	totalIn, totalOut uint64
	lastTime          time.Time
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

	fillConnectionCounts(&m)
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
	var down, up float64
	next := make(map[string]interfaceCounters, len(counters))
	for _, nic := range counters {
		c, ok := n.last[nic.Name]
		if !ok {
			c.in.value, c.out.value = nic.BytesRecv, nic.BytesSent
		} else {
			in, inSpeed := c.in.advance(nic.BytesRecv, n.lastTime, now)
			out, outSpeed := c.out.advance(nic.BytesSent, n.lastTime, now)
			n.totalIn += in
			n.totalOut += out
			down += inSpeed
			up += outSpeed
		}
		next[nic.Name] = c
	}
	m.NetCounterID = n.id
	m.NetInTransfer, m.NetOutTransfer = n.totalIn, n.totalOut
	m.NetInSpeed, m.NetOutSpeed = uint64(down), uint64(up)
	n.last, n.lastTime = next, now
}

// rootPath 返回统计磁盘用量的根路径，按平台区分。
func rootPath() string {
	if runtime.GOOS == "windows" {
		return "C:\\"
	}
	return "/"
}
