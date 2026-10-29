-- 007_pin_order_indexes.sql —— 列表排序的 is_pinned 前导索引（第五十七轮）
--
-- 【缺陷】第三十九轮给列表 ORDER BY 前置了 `is_pinned DESC`（置顶恒排最前），
-- 但索引没跟着改。002 里的 idx_notes_* 全部以 `(is_archived, deleted_at)` 开头，
-- 之后直接是排序键 —— 一旦排序键前面多出一列 `is_pinned`，索引就**不再覆盖
-- ORDER BY**，SQLite 退化为"全表取行 + 临时 B 树排序"，LIMIT 停止条件失效。
--
-- 实测（1 万篇语料、EXPLAIN QUERY PLAN 与 20 次计时，本机）：
--
--   ORDER BY is_pinned DESC, updated_at DESC, id DESC   → USE TEMP B-TREE，104 ms
--   同一查询去掉 is_pinned                              → SEARCH idx_notes_updated，0.5 ms
--   ORDER BY is_pinned DESC, created_at DESC, id DESC   → USE TEMP B-TREE，105 ms
--
-- 1.1 的指标是"列表首屏 P95 < 50 ms"，拿 104 ms 是明确的违反，而且它与语料量
-- 成正比（100 万行就是 10 s 级），属于必须先修的复杂度问题，不是"这台机器慢"。
--
-- 【为什么是六条】排序选项表（NoteListView 的 SORT_OPTIONS）一共六个带方向的
-- 项：修改时间 ↑↓、创建时间 ↑↓、标题 ↑↓。SQLite 只有在**索引方向与 ORDER BY
-- 逐列同向（或整体反向）**时才能免排序，而这里第一列 `is_pinned DESC` 与后面的
-- ASC 方向相反，正反扫都不成立 —— 所以每个方向各要一条。
--
-- 与 002 的旧索引族不是重复：旧族服务"排序键里没有 is_pinned"的查询
-- （图谱默认中心 `ORDER BY updated_at DESC LIMIT 1`、导出的 id 列举等），
-- 新族服务列表端点。两族的首列不同，不存在"一条是另一条前缀"的冗余。
--
-- 列序 `(deleted_at, is_archived, ...)`：这两个条件是列表的**等值过滤**，
-- 放在最前面才能让计划变成 `SEARCH ... (deleted_at=? AND is_archived=?)`
-- 而不是全索引扫描。`filter=favorite` 时 is_favorite 作为残余条件不影响顺序，
-- `is_archived=1`（归档视图）同样命中。
--
-- 不含 folder_id / tag 的收窄：那两种收窄靠各自的索引，排序仍会临时排序 ——
-- 第五十七轮实测其 P95 见 docs 的响应式/性能表，未超 50 ms 的组合不额外建索引
-- （每个索引都要在每次保存时维护，能不加就不加）。

CREATE INDEX idx_notes_pin_upd_d ON notes(deleted_at, is_archived, is_pinned DESC, updated_at DESC, id DESC);
CREATE INDEX idx_notes_pin_upd_a ON notes(deleted_at, is_archived, is_pinned DESC, updated_at ASC,  id ASC);
CREATE INDEX idx_notes_pin_crt_d ON notes(deleted_at, is_archived, is_pinned DESC, created_at DESC, id DESC);
CREATE INDEX idx_notes_pin_crt_a ON notes(deleted_at, is_archived, is_pinned DESC, created_at ASC,  id ASC);
CREATE INDEX idx_notes_pin_ttl_a ON notes(deleted_at, is_archived, is_pinned DESC, title COLLATE NOCASE ASC,  id ASC);
CREATE INDEX idx_notes_pin_ttl_d ON notes(deleted_at, is_archived, is_pinned DESC, title COLLATE NOCASE DESC, id DESC);

-- ── 两条"高选择性收窄"的专用索引 ──────────────────────────────────────
--
-- 上面六条的第一列之后就是排序键，`folder_id = ?` / `is_favorite = 1` 只能当
-- **残余条件**：十有八九它们一个都命中不了，于是按序扫完整个索引才返回空集
-- （实测 1 万篇里收藏为空时 95 ms、空文件夹 94 ms）—— 这比改造前的临时排序
-- 还慢，是"加了索引反倒更糟"的典型。
--
-- 修法要分两种：
--
-- ① 文件夹：`folder_id` 是参数，能让它成为**等值前缀**才行。002 的
--    idx_notes_folder 只有 `(folder_id, deleted_at, updated_at)`，排序键被
--    is_pinned 打断，照样要临时排序。这里**替换**它（DROP + CREATE），
--    而不是再并一条 —— 两条同前缀的索引并存会让优化器靠猜，正是 002 里
--    「一条是另一条前缀就删掉」的口径。新索引直接提供 `folder_id=? + 有序`，
--    临时排序与全索引扫描同时消失。
--
-- ② 收藏：`is_favorite` 放进**等值前缀**（与文件夹同理），而不是做部分索引。
--    部分索引在语义上更省空间，但**优化器不会选它**：实测 `SCAN ... USING INDEX
--    idx_partial` 明明 0 行 0 ms，计划却在 `SEARCH ... idx_notes_pin_upd_d` 上
--    花 121 ms —— 它对"带两个等值的 SEARCH"的代价估计优于"扫一个小索引的
--    SCAN"，而收藏视图恰恰是"收藏为空"时最坏（要扫完全部 10k 行才知道没有）。
--    把 is_favorite 变成第三等值列，计划就变成 `SEARCH (deleted_at=? AND
--    is_archived=? AND is_favorite=?)`，优化器必然优先采用（等值列多即代价低），
--    代价是一个与其它六条同量级的普通索引。这里选"确定的快"而不是"省一点空间
--    但要靠提示或 ANALYZE 才能生效"。
--
-- 归档视图不需要额外索引：`is_archived = 1` 本身就是上面六条的第二列，
-- 等值 seek 直接命中（实测 42 µs）。
-- 标签收窄没有对应索引（标签是多对多，无法做前缀），实测走 EXISTS + 按序扫描
-- 3 ms 量级：命中率高的标签立刻凑够 51 条即停，不另行优化。

DROP INDEX IF EXISTS idx_notes_folder;
CREATE INDEX idx_notes_folder ON notes(folder_id, deleted_at, is_archived, is_pinned DESC, updated_at DESC, id DESC);

CREATE INDEX idx_notes_fav_pin ON notes(deleted_at, is_archived, is_favorite, is_pinned DESC, updated_at DESC, id DESC);
