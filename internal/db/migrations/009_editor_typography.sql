-- 009_editor_typography.sql —— 编辑器排版四项 + 默认打开方式（第六十一轮）
--
-- 【为什么必须是新迁移，而不是只改 003】
-- 003 早已在存量库上跑过，`INSERT OR IGNORE` 不会重放。只往 003 里加行，效果是
-- "新装库有、老库没有"，而偏好读取是**按 key 取、缺了就回落内置默认** —— 表面上
-- 不报错，实际后果是：老库里这四项永远读不到，用户在设置里改完看着保存成功，
-- 重开又回到默认（写进去了，但永远没人读）。
--
-- 【为什么用 INSERT OR IGNORE 而不是 UPDATE】
-- 这四项是**新增**的偏好，存量库里本来就没有行，不存在"要不要覆盖用户选择"的
-- 问题；`OR IGNORE` 还顺带保证了这条迁移可以被安全重放（迁移框架理论上重跑时
-- 不会把用户改过的值冲掉）。
--
-- 【取值依据】
--   · editor_font_family：sans = 系统 UI 无衬线。项目里编辑区此前被 CM6 baseTheme
--     钉成 monospace（西文等宽、中文回落到某个字重不一的代替字体），而右侧预览
--     用的是 sans —— 同一篇笔记在两种模式下字形不同，与"所见即所得"相反。行业
--     默认（Obsidian / Notion / Bear）都是 UI 字体，故默认 sans，等宽留作选项。
--   · editor_line_height：1.7。中文正文的通行区间是 1.6–1.8（西文 1.4–1.5 偏紧），
--     与 `styles/markdown.css` 里预览既有的 1.7 对齐。
--   · editor_line_width：800。与 `--content-max-width` 的既有值一致（行宽 800 去
--     两侧内边距 ≈ 48 个中文字符，落在 Bringhurst 的 45–75 区间中段）。
--   · default_open_mode：preview。与"打开一篇已存在的笔记，第一诉求是看"这条既有
--     口径一致，默认值不改行为，只是一个可改的开关。
INSERT OR IGNORE INTO preferences(key, value) VALUES
  ('editor_font_family', 'sans'),
  ('editor_line_height', '1.7'),
  ('editor_line_width',  '800'),
  ('default_open_mode',  'preview');
