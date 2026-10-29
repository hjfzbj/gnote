-- 003_preferences.sql —— preferences 默认值（方案书 7.4）
--
-- 7.4 要求"首次启动时若表为空，批量插入全部默认值"。把这件事放进迁移脚本，
-- 是为了与 8.4 的 C 级验收一致：**配置默认值只有这一处来源**，代码里不另写一份。
--
-- 用 INSERT OR IGNORE：迁移只在空表上运行，但用户对偏好项的修改必须永远赢过默认值
-- （否则任何一次重放都会把用户设置冲掉）。
--
-- **`{DATA_DIR}` 是占位符，原样入库**：展开发生在**读取侧**（preferences service），
-- 按当前进程的 DATA_DIR 替换成真实路径；写入侧（含本迁移）一律不展开。
--
-- 为什么不在迁移时就替换成绝对路径：DATA_DIR 是可配项（11.4），而 11.5 的迁移场景
-- 是"把整个数据目录拷到新机器后启动"。若把旧机器的绝对路径写进库，换机器后
-- backup_dir 会指向一个不存在的目录，备份随即**静默写到错误的地方** ——
-- 这比"读取时多一次字符串展开"的代价高得多。占位符随库迁移，天然可移植。
-- 口径见 7.4。
--
-- **`inbox_folder_id` 不在本文件中**：它没有默认值，是收件箱系统文件夹创建后写入的
-- （7.4 表中明确写着"首次启动写入"），因此不在默认值清单内。

INSERT OR IGNORE INTO preferences(key, value) VALUES
  -- 【第五十九轮】自动备份默认 **关闭**（用户明确要求"程序改为默认不备份"）。
  -- 存量库里已写入的 'true' 由 008_backup_default_off.sql 定向翻过来。
  -- 手动备份（POST /api/backup）不受此开关约束，随时可用。
  ('backup_enabled',            'false'),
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
