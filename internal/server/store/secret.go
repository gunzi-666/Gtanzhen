package store

// RotateSecret 保留服务器条目和账期，仅撤销旧机身份。
func (s *Store) RotateSecret(id uint64) error {
	res, err := s.db.Exec("UPDATE servers SET secret=?, last_ip='', last_ipv4='', last_ipv6='' WHERE id=?", genSecret(), id)
	if err != nil {
		return err
	}
	return affected(res)
}
