-- 002_indexes.sql —— 全部索引（方案书 7.2）
--
-- 单独成文件而不是并入 001_init.sql：表与索引分属两批改动时，8.4 要求"未应用的迁移
-- 按序号升序执行"，有多个迁移脚本才能验证"旧版本库升级时按序应用且不丢数据"这条验收。
--
-- 注意：notes.uid / attachments.uid 的 UNIQUE 约束由 SQLite 自动建索引，无需重复创建。

-- notes
CREATE INDEX idx_notes_updated  ON notes(is_archived, deleted_at, updated_at DESC, id DESC);
CREATE INDEX idx_notes_created  ON notes(is_archived, deleted_at, created_at DESC, id DESC);
CREATE INDEX idx_notes_title    ON notes(is_archived, deleted_at, title COLLATE NOCASE ASC, id ASC);
CREATE INDEX idx_notes_title_d  ON notes(is_archived, deleted_at, title COLLATE NOCASE DESC, id DESC);
CREATE INDEX idx_notes_folder   ON notes(folder_id, deleted_at, updated_at DESC, id DESC);

-- links / mentions
CREATE INDEX idx_links_source  ON note_links(source_note_id);
CREATE INDEX idx_links_target  ON note_links(target_note_id);
CREATE INDEX idx_links_uid     ON note_links(target_uid);          -- 悬空链接回填
CREATE INDEX idx_mentions_src  ON note_mentions(source_note_id);
CREATE INDEX idx_mentions_tgt  ON note_mentions(target_note_id);

-- tasks / versions / attachments / tags
--
-- 【审查修正 M2.6-F1｜任务索引只留一条，且列序为 (note_id, line_no, status)】
-- 方案书 5.7.1 原给的是 `idx_tasks_status(status, note_id)` + `idx_tasks_note(note_id)`，
-- 并写"必要时补 tasks(note_id, status, line_no)"。实测（2,000～3,000 篇语料
-- EXPLAIN QUERY PLAN）证明这三条规定都错了，此处按实测结论落地：
--
--  1. `tasks(note_id, status, line_no)` **不能**消除排序：note_id 等值后索引按
--     `status` 再按 `line_no` 排，而列表要求的是"同一笔记内按 line_no 升序"。
--     实测在"无 status 过滤"这一**主路径**上仍是
--     `USE TEMP B-TREE FOR LAST TERM OF ORDER BY`。
--     正确列序是 `(note_id, line_no, status)`：note_id 等值后直接按 line_no 有序，
--     status 附在末尾使其可在索引内求值（无需回表取 status）。
--  2. 保留 `idx_tasks_status(status, note_id)` 时，`?status=open|done` 分支
--     **必然**以 tasks 为驱动表（`SEARCH t USING INDEX idx_tasks_status`）+ 全量
--     临时排序 —— 恰是 5.7.1 想避免的情形。删掉它之后，5 种查询形态（首页 /
--     status 过滤 / 游标页 / status + 游标 / 文件夹筛选）**全部**变成
--     `SEARCH n USING INDEX idx_notes_updated` + `SEARCH t USING INDEX
--     idx_tasks_note_line (note_id=?)`，零临时排序、LIMIT 命中即停。
--  3. `idx_tasks_note(note_id)` 是新索引的前缀，留着就是"两条索引并存靠优化器猜"
--     （5.7.1 明令禁止），故一并删除。
--
-- 一条索引同时服务"回表定位（5.7.2 的 (note_id, line_no) 查找）"与"列表排序"，
-- 与 5.7.1「二选一，不得两条索引并存靠优化器猜」的意图一致。
CREATE INDEX idx_tasks_note_line ON tasks(note_id, line_no, status);
CREATE INDEX idx_versions_note  ON note_versions(note_id, created_at DESC);
CREATE INDEX idx_attach_note    ON attachments(note_id) WHERE note_id IS NOT NULL;
CREATE INDEX idx_attach_orphan  ON attachments(orphaned_at) WHERE orphaned_at IS NOT NULL;
CREATE INDEX idx_attach_sha     ON attachments(sha256);
CREATE INDEX idx_note_tags_tag  ON note_tags(tag_id);
CREATE INDEX idx_daily_note     ON daily_notes(note_id);

-- 回收站列表（deleted_at IS NOT NULL 的部分索引，避免全表扫描）
CREATE INDEX idx_notes_trash    ON notes(deleted_at DESC, id DESC) WHERE deleted_at IS NOT NULL;
-- 版本历史的全局时间清理（跨笔记按 created_at 扫描）
CREATE INDEX idx_versions_time  ON note_versions(created_at);
-- 筛选视图：置顶 / 收藏（部分索引，避免 1 万行全表扫描）
CREATE INDEX idx_notes_pinned   ON notes(updated_at DESC, id DESC)
  WHERE deleted_at IS NULL AND is_pinned = 1;
CREATE INDEX idx_notes_favorite ON notes(updated_at DESC, id DESC)
  WHERE deleted_at IS NULL AND is_favorite = 1;
