package store

import (
	"errors"
	"math"
	"time"

	"probe/internal/protocol"
)

// 使用面板的本地日期，避免 SQLite 默认 UTC 时区和跨月月底的日期归一化。
const currentPeriodSQL = `CASE WHEN reset_day > ? THEN ? ELSE ? END`

func periodArgs(now time.Time) (int, string, string) {
	first := now.AddDate(0, 0, 1-now.Day())
	return now.Day(), first.AddDate(0, -1, 0).Format("2006-01"), now.Format("2006-01")
}

// 正常上报只需执行一次 UPDATE，直接在数据库内计算增量。
// 回退时按方向重新建立基准，不能把回退后的全部读数当作新增流量。
const updateTrafficSQL = `
UPDATE traffic_monthly SET
 in_bytes = in_bytes + max(0,?1-last_in), out_bytes = out_bytes + max(0,?2-last_out),
 last_in=?1, last_out=?2
WHERE server_id=?3 AND counter_id=?4 AND year_month=(
 SELECT ` + currentPeriodSQL + ` FROM servers WHERE id=?3)`

func (s *Store) updateTraffic(id uint64, m protocol.Metrics, now time.Time) error {
	// 旧版的采集失败也会发一对零，不能用它们覆盖有效基准。
	if m.NetCounterID == "" || len(m.NetCounterID) > 64 || m.NetInTransfer > math.MaxInt64 || m.NetOutTransfer > math.MaxInt64 {
		return nil
	}
	day, prev, cur := periodArgs(now)
	res, err := s.trafficStmt.Exec(m.NetInTransfer, m.NetOutTransfer, id, m.NetCounterID, day, prev, cur)
	if err != nil {
		return err
	}
	if err = affected(res); err != ErrNotFound {
		return err
	}
	// 新账期或换机时，保留本期总量，首个样本只设置基准。已删除的服务器不会被写回。
	_, err = s.db.Exec(`INSERT INTO traffic_monthly(server_id,year_month,last_in,last_out,counter_id)
		SELECT id, `+currentPeriodSQL+`, ?, ?, ? FROM servers WHERE id=?
		ON CONFLICT(server_id,year_month) DO UPDATE SET
		last_in=excluded.last_in,last_out=excluded.last_out,counter_id=excluded.counter_id`,
		day, prev, cur, m.NetInTransfer, m.NetOutTransfer, m.NetCounterID, id)
	return err
}

var ErrPeriodChanged = errors.New("计费周期已变化，请刷新后重新校正")

// CorrectTraffic 仅校正管理员确认的当前周期。下次上报重新建立基准，避免重复计入校正之前的流量。
func (s *Store) CorrectTraffic(id uint64, period string, resetDay int, in, out uint64) error {
	day, prev, cur := periodArgs(time.Now())
	res, err := s.db.Exec(`INSERT INTO traffic_monthly(server_id,year_month,in_bytes,out_bytes)
		SELECT id, ?, ?, ? FROM servers WHERE id=? AND reset_day=? AND `+currentPeriodSQL+`=?
		ON CONFLICT(server_id,year_month) DO UPDATE SET
		in_bytes=excluded.in_bytes,out_bytes=excluded.out_bytes,counter_id='',last_in=0,last_out=0`,
		period, in, out, id, resetDay, day, prev, cur, period)
	if err != nil {
		return err
	}
	if err = affected(res); err == ErrNotFound {
		return ErrPeriodChanged
	}
	return err
}
