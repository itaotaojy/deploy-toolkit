package store

// RenameConfigGroup 批量重命名部署配置的分组：所有 group_name=oldName 的配置改为 newName。
func (s *Store) RenameConfigGroup(oldName, newName string) error {
	_, err := s.db.Exec(
		`UPDATE deploy_configs SET group_name=?, updated_at=? WHERE group_name=?`,
		newName, now(), oldName,
	)
	return err
}

// ClearConfigGroup 删除分组：该分组下的配置回到未分组（group_name 置空）。
func (s *Store) ClearConfigGroup(name string) error {
	_, err := s.db.Exec(
		`UPDATE deploy_configs SET group_name='', updated_at=? WHERE group_name=?`,
		now(), name,
	)
	return err
}
