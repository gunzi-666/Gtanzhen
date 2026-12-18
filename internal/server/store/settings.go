package store

import "database/sql"

// GetSetting 读取一个配置项，不存在返回默认值 def。
func (s *Store) GetSetting(key, def string) string {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if err != nil {
		return def
	}
	return v
}

const upsertSetting = `INSERT INTO settings(key,value) VALUES(?,?)
	ON CONFLICT(key) DO UPDATE SET value=excluded.value`

// SetSetting 写入一个配置项。
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(upsertSetting, key, value)
	return err
}

// SetSettings 将相互依赖的设置一起保存，避免部分写入。
func (s *Store) SetSettings(pairs map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for key, value := range pairs {
		if _, err := tx.Exec(upsertSetting, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AllSettings 返回全部配置项。
func (s *Store) AllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// LookupSetting 区分从未配置和读库故障。认证设置只有前者可用启动值。
func (s *Store) LookupSetting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return v, err == nil, err
}
