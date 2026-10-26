-- 006_view_note_order.sql — 手动排序改为**视图级**（用户第四十轮定夺，2026-10-25）
--
-- 背景：第三十九轮把手动排序实现成 `notes.position` **全局一条序**。用户复盘时
-- 明确否定该模型：「全局一条序极不推荐，行业里是否定的。应当使用容器级/视图级
-- 排序，排序是视图的属性，不是笔记的属性」。
--
-- 行业口径（已核实两派）：
--   · **OneNote = 严格 per-container**：页面只能在同一个 section 内拖动排序，
--     跨 section 是"移动"而非"排序"；一篇页面只属于一个 section，所以容器之间
--     天然无干扰；
--   · **Notion = 排序是视图的属性**：每个 database view 各自保存 Sort / Filter
--     设置，Manual（拖拽）顺序也按 view 组织，一个 view 里排的序不影响另一个
--     view。本项目第二栏的"全部笔记 / 文件夹 / 标签 / 收藏 / 归档"正是多个
--     **view 对同一批 notes 的过滤**，形态与 Notion 同构，故取 Notion 口径。
--
-- 全局一条序的真实缺陷（用户观察到的"视图之间互相干扰"的具体实例）：
--   一篇笔记可以打多个标签。在「工作」标签视图里把它拖到最前，全局 position
--   随之改变，于是它在「重要」标签视图里的位置也变了 —— 用户从未在那个视图里
--   排过它。OneNote 模型无此问题（一篇页面只属一个 section），Notion 模型也
--   无此问题（每个 view 各自记序）。
--
-- 本迁移做四件事：
--   ① 建 view_note_order：顺序按 view_key 分片存放，主键 (view_key, note_id)；
--   ② 废弃 notes.position 与 idx_notes_position / idx_notes_manual —— 顺序不再是
--      笔记的属性，列留在表里只会诱导后来的实现继续用它；
--   ③ view_note_order.note_id 挂 ON DELETE CASCADE：笔记彻底删除时顺序行自动
--      消失，不需要额外的清理代码（比 notes.position 更不易漏）；
--   ④ 建 idx_vno_key_pos：服务**该视图内的顺序扫描**（renumberView 按
--      (view_key, position) 取全视图顺序行；以及任何按视图分片读位置的查询）。
--      注意它**不能**让列表的 ORDER BY 免排序：排序键是
--      `COALESCE(vno.position, notes.id + 1e9)`，是个表达式，SQLite 无法用索引
--      直接满足，列表仍会有一次 USE TEMP B-TREE FOR ORDER BY（在 10.3 的预算内：
--      排序规模 = 当前视图的命中行数 × 一页 limit，1 万篇库实测见 docs 的验证记录）。
--
-- view_key 的取值（服务端从 folderId / tagId / filter 推导，客户端不传）：
--   all             全部笔记（无 folderId / tagId，filter=all）
--   folder:<id>     某文件夹（含收件箱：folder_id = ? OR IS NULL 的那个视图）
--   tag:<id>        某标签
--   filter:favorite 收藏视图
--   filter:archived 归档视图
--   filter:pinned   置顶视图
--   每日笔记列表不参与（按日期排，日期即身份，第三十八轮口径）
--
-- 迁移脚本一经发布即不可变（既有纪律）：本文件不得在发布后修改。

CREATE TABLE IF NOT EXISTS view_note_order (
  view_key TEXT    NOT NULL,
  note_id  INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (view_key, note_id)
);

CREATE INDEX IF NOT EXISTS idx_vno_key_pos ON view_note_order(view_key, position, note_id);

-- 废弃第三十九轮的全局序列与两个索引。SQLite 3.35+ 支持 ALTER TABLE DROP COLUMN，
-- 本项目驱动（ncruces/go-sqlite3 → sqlite 3.53）满足；引用该列的索引会随列一起
-- 消失，但显式 DROP 更直白，也避免"依赖隐式行为"的歧义。
DROP INDEX IF EXISTS idx_notes_position;
DROP INDEX IF EXISTS idx_notes_manual;
ALTER TABLE notes DROP COLUMN position;
