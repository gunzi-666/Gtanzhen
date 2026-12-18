package store

import (
	"log"
	"os"
	"strconv"
	"time"
)

// 数据保留策略。
const (
	minuteRetention = 7 * 24 * time.Hour   // 分钟级保留 7 天
	hourRetention   = 365 * 24 * time.Hour // 小时级保留 12 个月
)

// RollupWorker 周期性地把分钟数据聚合为小时，并清理过期数据。
// agg 用于在聚合前先落盘内存中的分钟桶。
func (s *Store) RollupWorker(agg *Aggregator) {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		var rolledUntil int64
		for {
			end := time.Now().Truncate(time.Hour).Unix()
			if agg != nil && !agg.FlushAll() {
				// 不用不完整的分钟数据生成小时记录，保留进度，等待落盘成功。
				<-ticker.C
				continue
			}
			// 每个整点只聚合一次，失败后下一轮重试。
			if end != rolledUntil {
				if err := s.rollupHours(rolledUntil, end); err != nil {
					log.Printf("rollup hours: %v", err)
				} else {
					rolledUntil = end
				}
			}
			s.cleanup()
			<-ticker.C
		}
	}()
}

// rollupHours 按节点和小时查缺补漏。启动时检查仍保留的分钟数据，
// 不用其他节点的最新进度跳过空档，也不覆盖可能只剩部分分钟的已有小时。
func (s *Store) rollupHours(start, end int64) error {
	if start > end {
		start = 0
	}
	if start >= end {
		return nil
	}
	_, err := s.db.Exec(
		`INSERT INTO metrics_hour(server_id,ts,cpu_avg,cpu_max,mem_used,disk_used,net_in,net_out,load1,tcp_conn_count,udp_conn_count)
		 SELECT server_id, ts/3600*3600, AVG(cpu_avg), MAX(cpu_max), AVG(mem_used), AVG(disk_used), AVG(net_in), AVG(net_out), AVG(load1),
		        AVG(tcp_conn_count), AVG(udp_conn_count)
		 FROM metrics_minute m WHERE ts>=? AND ts<?
		   AND NOT EXISTS (SELECT 1 FROM metrics_hour h WHERE h.server_id=m.server_id AND h.ts=m.ts/3600*3600)
		 GROUP BY server_id, ts/3600`,
		start, end,
	)
	return err
}

// cleanup 删除超过保留期的历史数据。
func (s *Store) cleanup() {
	minuteCutoff := time.Now().Add(-minuteRetention).Unix()
	hourCutoff := time.Now().Add(-hourRetention).Unix()
	if _, err := s.db.Exec(`DELETE FROM metrics_minute WHERE ts<?`, minuteCutoff); err != nil {
		log.Printf("cleanup minute: %v", err)
	}
	if _, err := s.db.Exec(`DELETE FROM metrics_hour WHERE ts<?`, hourCutoff); err != nil {
		log.Printf("cleanup hour: %v", err)
	}
	// 监控结果保留 30 天。
	monCutoff := time.Now().Add(-30 * 24 * time.Hour).Unix()
	if _, err := s.db.Exec(`DELETE FROM monitor_results WHERE ts<?`, monCutoff); err != nil {
		log.Printf("cleanup monitor: %v", err)
	}
	// 仅在管理员明确指定有效正整数时清理日志。以秒计算，避免天数转 Duration 后溢出。
	days, err := strconv.ParseUint(os.Getenv("PROBE_LOG_RETENTION_DAYS"), 10, 32)
	if err != nil || days == 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(days)*86400
	for _, table := range []string{"task_logs", "alert_events"} {
		if _, err := s.db.Exec("DELETE FROM "+table+" WHERE created_at<?", cutoff); err != nil {
			log.Printf("cleanup %s: %v", table, err)
		}
	}
}
