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
CREATE INDEX idx_tasks_status   ON tasks(status, note_id);
CREATE INDEX idx_tasks_note     ON tasks(note_id);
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
