-- 012_editor_narrow_width.sql
-- 【第十三轮】窄宽模式正文列宽度（用户可调，范围 640–960，默认 800）。
--
-- 与 editor_line_width 的分工：后者是"当前模式"（窄宽值或 100%），
-- 由工具栏按钮切换；本项是"窄宽模式下正文列有多宽"，由设置窗体调整。
--
-- 行业标准最佳舒适阅读行宽 640–960px（Bringhurst 45–75 字符，中文 16px
-- 约 30–45 字/行），默认 800 与既有 --content-max-width 一致。

INSERT OR IGNORE INTO preferences (key, value) VALUES
  ('editor_narrow_width', '800');
