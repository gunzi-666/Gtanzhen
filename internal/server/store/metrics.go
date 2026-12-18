package store

import (
	"log"
	"sync"
	"time"

	"probe/internal/protocol"
)

// minuteBucket 累积某台服务器当前分钟内的采样。
type minuteBucket struct {
	minuteTs   int64 // 该分钟起始 Unix 秒
	count      int
	cpuSum     float64
	cpuMax     float64
	memUsed    uint64
	diskUsed   uint64
	netIn      uint64
	netOut     uint64
	load1Sum   float64
	tcpSum     float64
	udpSum     float64
	tcpMissing int
	udpMissing int
}

// Aggregator 把高频原始指标聚合为分钟级并落库，同时维护月流量。
type Aggregator struct {
	store   *Store
	mu      sync.Mutex
	buckets map[uint64]*minuteBucket
	retry   map[uint64][]*minuteBucket // 只保留未成功写入的已结束分钟
}

// NewAggregator 创建聚合器。
func NewAggregator(s *Store) *Aggregator {
	return &Aggregator{store: s, buckets: make(map[uint64]*minuteBucket), retry: make(map[uint64][]*minuteBucket)}
}

// Add 接收一条原始指标采样。
func (a *Aggregator) Add(serverID uint64, m protocol.Metrics) {
	a.mu.Lock()
	now := time.Now()
	minuteTs := now.Truncate(time.Minute).Unix()
	b, ok := a.buckets[serverID]
	if !ok || b.minuteTs != minuteTs {
		if ok && !a.flush(serverID, b) {
			a.retry[serverID] = append(a.retry[serverID], b)
		}
		b = &minuteBucket{minuteTs: minuteTs}
		a.buckets[serverID] = b
	}
	b.add(m)
	a.mu.Unlock()

	if err := a.store.updateTraffic(serverID, m, now); err != nil {
		log.Printf("update traffic for server %d: %v", serverID, err)
	}
}

func (b *minuteBucket) add(m protocol.Metrics) {
	b.count++
	b.cpuSum += m.CPU
	if m.CPU > b.cpuMax {
		b.cpuMax = m.CPU
	}
	b.memUsed = m.MemUsed
	b.diskUsed = m.DiskUsed
	b.netIn = m.NetInSpeed
	b.netOut = m.NetOutSpeed
	b.load1Sum += m.Load1
	if m.TCPUnavailable {
		b.tcpMissing++
	} else {
		b.tcpSum += float64(m.TCPConnCount)
	}
	if m.UDPUnavailable {
		b.udpMissing++
	} else {
		b.udpSum += float64(m.UDPConnCount)
	}
}

// 缺测不能算作零，整分钟缺测保留 SQL NULL，小时 AVG 会自动略过。
func connectionMean(sum float64, valid int) any {
	if valid <= 0 {
		return nil
	}
	return sum / float64(valid)
}

// flush 把一个分钟桶写入 metrics_minute（调用方须持锁）。
func (a *Aggregator) flush(serverID uint64, b *minuteBucket) bool {
	if b.count == 0 {
		return true
	}
	count := float64(b.count)
	_, err := a.store.db.Exec(
		`INSERT OR REPLACE INTO metrics_minute(server_id,ts,cpu_avg,cpu_max,mem_used,disk_used,net_in,net_out,load1,tcp_conn_count,udp_conn_count)
		 SELECT id,?,?,?,?,?,?,?,?,?,? FROM servers WHERE id=?`,
		b.minuteTs,
		b.cpuSum/count, b.cpuMax,
		b.memUsed, b.diskUsed, b.netIn, b.netOut,
		b.load1Sum/count,
		connectionMean(b.tcpSum, b.count-b.tcpMissing),
		connectionMean(b.udpSum, b.count-b.udpMissing),
		serverID,
	)
	if err != nil {
		log.Printf("flush metrics for server %d: %v", serverID, err)
	}
	return err == nil
}

// FlushAll 重试失败的分钟桶并落盘当前桶。返回是否全部成功，用于决定能否推进小时汇总。
func (a *Aggregator) FlushAll() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-minuteRetention).Unix()
	for id, pending := range a.retry {
		// 若数据库仍不可写，保留队列，下轮从第一个失败的分钟继续。
		for len(pending) > 0 && (pending[0].minuteTs < cutoff || a.flush(id, pending[0])) {
			pending[0] = nil
			pending = pending[1:]
		}
		if len(pending) == 0 {
			delete(a.retry, id)
		} else {
			a.retry[id] = pending
		}
	}
	complete := len(a.retry) == 0
	minute := now.Truncate(time.Minute).Unix()
	for id, b := range a.buckets {
		if !a.flush(id, b) {
			complete = false
		} else if b.minuteTs < minute {
			delete(a.buckets, id)
		}
	}
	return complete
}

// ForgetServer 删除已注销服务器尚未落库的采样。
func (a *Aggregator) ForgetServer(id uint64) {
	a.mu.Lock()
	delete(a.buckets, id)
	delete(a.retry, id)
	a.mu.Unlock()
}

// MetricPoint 是历史查询返回的一个数据点。
type MetricPoint struct {
	Ts           int64   `json:"ts"`
	CPU          float64 `json:"cpu"`
	MemUsed      uint64  `json:"mem_used"`
	DiskUsed     uint64  `json:"disk_used"`
	NetIn        uint64  `json:"net_in"`
	NetOut       uint64  `json:"net_out"`
	Load1        float64 `json:"load1"`
	TCPConnCount *uint64 `json:"tcp_conn_count"`
	UDPConnCount *uint64 `json:"udp_conn_count"`
}

// History 仅返回可见服务器的历史，公开查询与状态页列表遵循相同的可见性。
// 范围超过 24 小时用小时表，否则用分钟表。
func (s *Store) History(serverID uint64, from, to int64) ([]MetricPoint, error) {
	table := "metrics_minute"
	if to-from > 24*3600 {
		table = "metrics_hour"
	}
	// 读出时才将连接数均值取整，避免小时聚合时重复舍入。
	rows, err := s.db.Query(
		`SELECT ts,cpu_avg,CAST(mem_used AS INTEGER),CAST(disk_used AS INTEGER),
		 CAST(net_in AS INTEGER),CAST(net_out AS INTEGER),load1,
		 CAST(ROUND(tcp_conn_count) AS INTEGER),CAST(ROUND(udp_conn_count) AS INTEGER) FROM `+table+
			` WHERE server_id=(SELECT id FROM servers WHERE id=? AND hidden=0)
			  AND ts>=? AND ts<=? ORDER BY ts`,
		serverID, from, to,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricPoint{}
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.Ts, &p.CPU, &p.MemUsed, &p.DiskUsed, &p.NetIn, &p.NetOut, &p.Load1, &p.TCPConnCount, &p.UDPConnCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TrafficMonth 可按账期起始日 YYYY-MM-DD 精确查询。兼容原来的 YYYY-MM
// 查询时返回该月最先建立的账单，避免改重置日后同月历史查询串账。
func (s *Store) TrafficMonth(serverID uint64, ym string) (in, out uint64) {
	first, last := ym, ym
	if len(ym) == 7 {
		first, last = ym+"-01", ym+"-28"
	}
	_ = s.db.QueryRow(`SELECT in_bytes,out_bytes FROM traffic_monthly
		WHERE server_id=? AND year_month BETWEEN ? AND ? ORDER BY rowid LIMIT 1`, serverID, first, last).Scan(&in, &out)
	return
}
