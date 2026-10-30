-- 010_reading_editor_prefs.sql —— 阅读 / 编辑器补充设置（第六十三轮）
--
-- 对标 Bear（段落间距 / 首行缩进 / 行宽 / 行高）与 Obsidian Editor 页
-- （Strict line breaks / Show line numbers / Spellcheck / Readable line length）
-- 后补齐的五项。009 已跑过，存量库必须靠新迁移 INSERT OR IGNORE 才有这些 key，
-- 否则偏好读取按 key 取时永远缺项、回落内置默认 —— 表现为"改了保存成功、重开回默认"。
--
-- 【默认值取值】
--   · editor_paragraph_spacing = 0：Ulysses 官方默认即 0，理由是多数人靠空行分段；
--     额外间距是可选偏好，不该强加给所有人。
--   · editor_first_line_indent = 0：Markdown 写作默认不缩进；中文 2em 首行缩进
--     是常见排版偏好，留作选项。
--   · strict_line_breaks = false：CommonMark 标准行为（单换行渲染为空格），
--     Obsidian 的 "Strict line breaks" 默认也是关。
--   · show_line_numbers = false：笔记软件默认不显示行号（Obsidian 可开）；
--     行号主要服务技术/代码笔记，按需开启。
--   · spellcheck = false：浏览器原生拼写检查对中文无意义、对英文会误报专有名词，
--     默认关，需要时再开（Obsidian 也是可选开关）。
INSERT OR IGNORE INTO preferences(key, value) VALUES
  ('editor_paragraph_spacing', '0'),
  ('editor_first_line_indent', '0'),
  ('strict_line_breaks',       'false'),
  ('show_line_numbers',        'false'),
  ('spellcheck',               'false');
