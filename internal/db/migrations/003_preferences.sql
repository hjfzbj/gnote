-- 003_preferences.sql —— preferences 默认值（方案书 7.4）
--
-- 7.4 要求"首次启动时若表为空，批量插入全部默认值"。把这件事放进迁移脚本，
-- 是为了与 8.4 的 C 级验收一致：**配置默认值只有这一处来源**，代码里不另写一份。
--
-- 用 INSERT OR IGNORE：迁移只在空表上运行，但用户对偏好项的修改必须永远赢过默认值
-- （否则任何一次重放都会把用户设置冲掉）。
--
-- **`{DATA_DIR}` 是占位符**，运行时由服务端替换为实际数据目录（7.4 / 11.4）。
--
-- **`inbox_folder_id` 不在本文件中**：它没有默认值，是收件箱系统文件夹创建后写入的
-- （7.4 表中明确写着"首次启动写入"），因此不在默认值清单内。

INSERT OR IGNORE INTO preferences(key, value) VALUES
  ('backup_enabled',            'true'),
  ('backup_interval_hours',     '24'),
  ('backup_retain_count',       '7'),
  ('backup_dir',                '{DATA_DIR}/backups'),
  ('history_enabled',           'true'),
  ('history_retain_days',       '30'),
  ('daily_stats_retain_days',   '365'),
  ('history_max_versions',      '30'),
  ('history_dedup_minutes',     '15'),
  ('trash_retain_days',         '30'),
  ('attachment_retain_days',    '30'),
  ('daily_word_goal',           '0'),
  ('typewriter_mode',           'false'),
  ('keybindings',               '{}'),
  ('list_view_mode',            'card'),
  ('kanban_group_by',           'tag'),
  ('theme',                     'light'),
  ('editor_font_size',          '16'),
  ('timezone',                  'Asia/Shanghai');
