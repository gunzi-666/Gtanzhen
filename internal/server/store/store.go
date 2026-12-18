// Package store 负责持久化：服务器登记、指标降采样历史、告警、监控、计划任务等。
// 使用 SQLite（WAL 模式），所有 SQL 集中在本包，便于以后替换为 PostgreSQL。
package store

import (
	"database/sql"
	"fmt"
	"sync/atomic"

	_ "modernc.org/sqlite"
)

// Store 封装数据库连接。
type Store struct {
	db                 *sql.DB
	trafficStmt        *sql.Stmt
	alertRulesRevision atomic.Uint64
}

// Open 打开（或创建）数据库并初始化表结构。
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 写入是串行的，限制连接数避免 "database is locked"。
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	s.trafficStmt, err = db.Prepare(updateTrafficSQL)
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// DB 暴露底层连接（仅供本包内其他文件使用）。
func (s *Store) DB() *sql.DB { return s.db }

// migrate 创建所有表。使用 IF NOT EXISTS，可重复执行。
func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS servers (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			secret       TEXT NOT NULL UNIQUE,
			sort_order   INTEGER NOT NULL DEFAULT 0,
			hidden       INTEGER NOT NULL DEFAULT 0,
			note         TEXT NOT NULL DEFAULT '',
			expires_at   INTEGER NOT NULL DEFAULT 0,
			tags         TEXT NOT NULL DEFAULT '',
			grp          TEXT NOT NULL DEFAULT '',
			last_online_at INTEGER NOT NULL DEFAULT 0,
			last_ip      TEXT NOT NULL DEFAULT '',
			last_ipv4    TEXT NOT NULL DEFAULT '',
			last_ipv6    TEXT NOT NULL DEFAULT '',
			reset_day    INTEGER NOT NULL DEFAULT 1,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS metrics_minute (
			server_id    INTEGER NOT NULL,
			ts           INTEGER NOT NULL,
			cpu_avg      REAL NOT NULL,
			cpu_max      REAL NOT NULL,
			mem_used     INTEGER NOT NULL,
			disk_used    INTEGER NOT NULL,
			net_in       INTEGER NOT NULL,
			net_out      INTEGER NOT NULL,
			load1        REAL NOT NULL,
			tcp_conn_count REAL,
			udp_conn_count REAL,
			PRIMARY KEY (server_id, ts)
		)`,
		`CREATE TABLE IF NOT EXISTS metrics_hour (
			server_id    INTEGER NOT NULL,
			ts           INTEGER NOT NULL,
			cpu_avg      REAL NOT NULL,
			cpu_max      REAL NOT NULL,
			mem_used     INTEGER NOT NULL,
			disk_used    INTEGER NOT NULL,
			net_in       INTEGER NOT NULL,
			net_out      INTEGER NOT NULL,
			load1        REAL NOT NULL,
			tcp_conn_count REAL,
			udp_conn_count REAL,
			PRIMARY KEY (server_id, ts)
		)`,
		`CREATE TABLE IF NOT EXISTS traffic_monthly (
			server_id    INTEGER NOT NULL,
			year_month   TEXT NOT NULL,
			in_bytes     INTEGER NOT NULL DEFAULT 0,
			out_bytes    INTEGER NOT NULL DEFAULT 0,
			last_in      INTEGER NOT NULL DEFAULT 0,
			last_out     INTEGER NOT NULL DEFAULT 0,
			counter_id   TEXT NOT NULL DEFAULT '',
			before_drop_in INTEGER,
			before_drop_out INTEGER,
			PRIMARY KEY (server_id, year_month)
		)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			metric       TEXT NOT NULL,
			operator     TEXT NOT NULL,
			threshold    REAL NOT NULL,
			duration     INTEGER NOT NULL,
			server_ids   TEXT NOT NULL DEFAULT '',
			notification_id INTEGER NOT NULL DEFAULT 0,
			enabled      INTEGER NOT NULL DEFAULT 1,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS alert_events (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id      INTEGER NOT NULL,
			server_id    INTEGER NOT NULL,
			state        TEXT NOT NULL,
			message      TEXT NOT NULL,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS notifications (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			type         TEXT NOT NULL,
			config       TEXT NOT NULL,
			enabled      INTEGER NOT NULL DEFAULT 1,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS monitors (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			type         TEXT NOT NULL,
			target       TEXT NOT NULL,
			server_id    INTEGER NOT NULL,
			interval     INTEGER NOT NULL DEFAULT 60,
			enabled      INTEGER NOT NULL DEFAULT 1,
			revision     INTEGER NOT NULL DEFAULT 0,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS monitor_results (
			monitor_id   INTEGER NOT NULL,
			ts           INTEGER NOT NULL,
			success      INTEGER NOT NULL,
			delay        REAL NOT NULL,
			message      TEXT NOT NULL DEFAULT '',
			revision     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (monitor_id, ts)
		)`,
		`CREATE TABLE IF NOT EXISTS cron_tasks (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			name         TEXT NOT NULL,
			command      TEXT NOT NULL,
			schedule     TEXT NOT NULL,
			server_ids   TEXT NOT NULL DEFAULT '',
			enabled      INTEGER NOT NULL DEFAULT 1,
			created_at   INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS task_logs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id      TEXT NOT NULL,
			cron_id      INTEGER NOT NULL DEFAULT 0,
			server_id    INTEGER NOT NULL,
			success      INTEGER NOT NULL,
			output       TEXT NOT NULL DEFAULT '',
			created_at   INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS metrics_minute_ts ON metrics_minute(ts)`,
		`CREATE INDEX IF NOT EXISTS metrics_hour_ts ON metrics_hour(ts)`,
		`CREATE INDEX IF NOT EXISTS monitor_results_ts ON monitor_results(ts)`,
		`CREATE INDEX IF NOT EXISTS task_logs_created_at ON task_logs(created_at)`,
		`CREATE INDEX IF NOT EXISTS alert_events_created_at ON alert_events(created_at)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key          TEXT PRIMARY KEY,
			value        TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// 旧库补列：列已存在时报错可安全忽略。
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN tags TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN grp TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN last_online_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN last_ip TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN last_ipv4 TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN last_ipv6 TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE servers ADD COLUMN reset_day INTEGER NOT NULL DEFAULT 1`)
	// 旧配置和旧结果都属于第 0 版。变更探测目标时只增加配置版本，不删除历史。
	for _, table := range []string{"monitors", "monitor_results"} {
		if err := s.ensureColumn(table, "revision", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS monitor_results_revision_ts ON monitor_results(monitor_id,revision,ts)`); err != nil {
		return err
	}
	if err := s.ensureColumn("traffic_monthly", "counter_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for _, column := range []string{"before_drop_in", "before_drop_out"} {
		if err := s.ensureColumn("traffic_monthly", column, "INTEGER"); err != nil {
			return err
		}
	}
	// 旧账单仅记录 YYYY-MM，按升级时服务器的重置日补齐，保留原计数与累计量。
	// 仅迁移未带日期的记录，后续调整重置日不会再改写历史账期。
	if _, err := s.db.Exec(`UPDATE traffic_monthly
		SET year_month=year_month || printf('-%02d',coalesce(
			(SELECT reset_day FROM servers WHERE id=traffic_monthly.server_id),1))
		WHERE length(year_month)=7`); err != nil {
		return fmt.Errorf("migrate traffic periods: %w", err)
	}
	// 不回填旧的连接数。NULL 表示当时未采集，0 表示确实没有连接。
	for _, table := range []string{"metrics_minute", "metrics_hour"} {
		for _, column := range []string{"tcp_conn_count", "udp_conn_count"} {
			if err := s.ensureColumn(table, column, "REAL"); err != nil {
				return err
			}
		}
	}
	// 修改重置日后可能重新进入旧周期，旧基准不能跨周期复用。
	_, err := s.db.Exec(`CREATE TRIGGER IF NOT EXISTS reset_traffic_baseline
		AFTER UPDATE OF reset_day ON servers WHEN OLD.reset_day <> NEW.reset_day
		BEGIN UPDATE traffic_monthly SET counter_id='' WHERE server_id=NEW.id; END`)
	if err != nil {
		return err
	}
	return nil
}

// ensureColumn 用于旧库升级，参数仅来自 migrate 中固定的表结构。
func (s *Store) ensureColumn(table, column, definition string) error {
	var exists bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)`, table, column).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err := s.db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
	return err
}
