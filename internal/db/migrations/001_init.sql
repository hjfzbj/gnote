-- 001_init.sql —— 初始 schema：核心表 + FTS 对象（方案书 7.1）
--
-- 本文件是 7.1 建表 DDL 的**唯一落地位置**：代码中不存在第二份 CREATE（8.4 的 C 级验收）。
-- 表名、列、约束、触发器的口径一律以方案书 7.1 为准，改 schema 必须先改本文件。
--
-- 已与 7.1 逐表逐列核对一致（16 张表 + notes_fts 与三个触发器），含 M0 实测要求的
-- notes.aliases 实列与"触发器直接取 new/old.aliases"的写法（2026-10-09 同步）。
--
-- **为什么这里没有 PRAGMA 行**：7.1 的 DDL 片段开头有
--   PRAGMA journal_mode = WAL;  PRAGMA foreign_keys = ON;
-- 但迁移脚本整体在 BEGIN IMMEDIATE 事务内执行（8.4），而这两个 PRAGMA 在事务内是
-- no-op（journal_mode 在事务内根本不允许切换），照抄进来会静默失效。
-- 它们由每条连接的 initConn 执行并断言（8.1.1），因此此处不重复。
--
-- **为什么 notes 有 aliases 实列**：见 5.4 的【M0 实测修正】。notes_fts 是
-- external content 表，5.4.5 的 rebuild 内部执行
-- `SELECT title, content, aliases FROM notes AS T`，aliases 若不是 notes 的真实列
-- 会直接报 no such column: T.aliases，导入期全量建索引与 CLI check-fts 全部失效。

-- 建表顺序：被引用的表先建。notes.folder_id 引用 folders(id)，
-- 尽管 SQLite 允许前向引用，仍按依赖顺序建，避免迁移脚本或未来严格模式出错。
CREATE TABLE users (
  id            INTEGER PRIMARY KEY CHECK (id = 1),
  password_hash TEXT    NOT NULL,
  token_version INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT    NOT NULL,
  updated_at    TEXT    NOT NULL
);

CREATE TABLE folders (
  id         INTEGER PRIMARY KEY,
  name       TEXT    NOT NULL,
  parent_id  INTEGER REFERENCES folders(id) ON DELETE CASCADE,
  is_system  INTEGER NOT NULL DEFAULT 0,
  key        TEXT,                              -- 系统文件夹标识：'inbox'
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TEXT    NOT NULL
);

CREATE TABLE notes (
  id          INTEGER PRIMARY KEY,
  uid         TEXT    NOT NULL UNIQUE,          -- 22 字符 base64url
  title       TEXT    NOT NULL DEFAULT '',
  content     TEXT    NOT NULL DEFAULT '',
  -- 别名拼串（空格分隔），与 metadata.aliases 数组同源，由 service 层在写入时一并维护。
  -- 必须是真实列而非触发器里 json_each 抽取，原因见本文件头部（5.4 【M0 实测修正】）。
  aliases     TEXT    NOT NULL DEFAULT '',
  metadata    TEXT    NOT NULL DEFAULT '{}',    -- JSON
  folder_id   INTEGER REFERENCES folders(id) ON DELETE SET NULL,
  is_pinned   INTEGER NOT NULL DEFAULT 0,
  is_favorite INTEGER NOT NULL DEFAULT 0,
  is_archived INTEGER NOT NULL DEFAULT 0,
  deleted_at  TEXT,
  version     INTEGER NOT NULL DEFAULT 1,
  word_count  INTEGER NOT NULL DEFAULT 0,       -- 上次保存时的码点数，用于增量统计
  created_at  TEXT    NOT NULL,
  updated_at  TEXT    NOT NULL
);

CREATE TABLE tags (
  id         INTEGER PRIMARY KEY,
  name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
  color      TEXT,
  created_at TEXT    NOT NULL
);

CREATE TABLE note_tags (
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  tag_id  INTEGER NOT NULL REFERENCES tags(id)  ON DELETE CASCADE,
  PRIMARY KEY (note_id, tag_id)
);

CREATE TABLE note_links (
  id             INTEGER PRIMARY KEY,
  source_note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  -- ON DELETE 必须是 SET NULL，不是 CASCADE：
  -- 目标笔记被彻底删除时，源笔记正文里的 /note/<uid> 链接仍然存在，
  -- 语义上应退化为"悬空链接"（target_note_id=NULL、target_uid 保留），
  -- 而不是把整行级联删掉。用 CASCADE 会让出链/反链面板与正文不一致，
  -- 且直到源笔记下次保存重建链接表之前，这段关系彻底消失（与 5.5.3 的悬空链接设计冲突）。
  target_note_id INTEGER REFERENCES notes(id) ON DELETE SET NULL,  -- NULL = 悬空
  target_uid     TEXT    NOT NULL,
  target_title   TEXT    NOT NULL DEFAULT '',
  source_line    INTEGER NOT NULL,   -- 必须非空：SQLite 中多个 NULL 不违反 UNIQUE，
                                     -- 可空会让 (source, target, line) 约束对该类行失效
  created_at     TEXT    NOT NULL,
  UNIQUE (source_note_id, target_uid, source_line)  -- 同一篇对同一目标、同一行只记一条
);

CREATE TABLE note_mentions (
  id             INTEGER PRIMARY KEY,
  source_note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  target_note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  matched_text   TEXT    NOT NULL,
  source_line    INTEGER NOT NULL,   -- 必须非空：SQLite 中多个 NULL 不违反 UNIQUE，
                                     -- 可空会让 (source, target, line) 约束对该类行失效
  updated_at     TEXT    NOT NULL,
  -- 有意不含 source_line：提及是"同一对笔记只记一条"的去重语义（5.5.2），
  -- source_line 只记录首次出现位置。**不要为了"与 note_links 保持一致"而加上它**。
  UNIQUE (source_note_id, target_note_id)      -- 同一篇对同一目标只记一条
);

CREATE TABLE note_versions (
  id         INTEGER PRIMARY KEY,
  note_id    INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  content    BLOB    NOT NULL,   -- zlib 压缩后的正文
  size       INTEGER NOT NULL,   -- 解压后字节数
  created_at TEXT    NOT NULL
);

CREATE TABLE tasks (
  id          INTEGER PRIMARY KEY,
  note_id     INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  line_no     INTEGER NOT NULL,
  text        TEXT    NOT NULL,
  status      INTEGER NOT NULL DEFAULT 0,   -- 0 未完成 / 1 完成
  anchor_hash TEXT    NOT NULL,
  updated_at  TEXT    NOT NULL
);

CREATE TABLE daily_stats (
  date          TEXT    PRIMARY KEY,   -- 用户时区的 YYYY-MM-DD
  words_added   INTEGER NOT NULL DEFAULT 0,
  notes_touched INTEGER NOT NULL DEFAULT 0,
  edits         INTEGER NOT NULL DEFAULT 0
);

-- notes_touched 的"当日首次"判定表（见 5.8.2）。
-- 缺此表则无法判定：daily_stats 只存当天汇总值（无 note 维度），
-- 进程重启后内存信息丢失，会退化为"每次保存都 +1"（重复计数）。
CREATE TABLE daily_touched_notes (
  date    TEXT    NOT NULL,            -- 用户时区的 YYYY-MM-DD，与 daily_stats.date 同口径
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  PRIMARY KEY (date, note_id)
) WITHOUT ROWID;                       -- 纯键值表，省一层间接索引

CREATE TABLE attachments (
  id          INTEGER PRIMARY KEY,
  uid         TEXT    NOT NULL UNIQUE,
  note_id     INTEGER REFERENCES notes(id) ON DELETE SET NULL,
  filename    TEXT    NOT NULL,       -- 原始文件名，仅展示
  filepath    TEXT    NOT NULL,
  mime_type   TEXT    NOT NULL,
  size        INTEGER NOT NULL,
  sha256      TEXT    NOT NULL,
  orphaned_at TEXT,
  created_at  TEXT    NOT NULL
);

CREATE TABLE templates (
  id         INTEGER PRIMARY KEY,
  name       TEXT    NOT NULL,
  content    TEXT    NOT NULL,   -- 纯 GFM
  is_builtin INTEGER NOT NULL DEFAULT 0,
  created_at TEXT    NOT NULL
);

CREATE TABLE daily_notes (
  date    TEXT    PRIMARY KEY,   -- 用户时区的 YYYY-MM-DD
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE
);

CREATE TABLE preferences (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- ── 以下四个对象是 FTS 的组成部分，必须与核心表一同创建 ──────────────
-- 它们散落在 5.4.2（建表与触发器）与 5.4.5（fts_enabled 开关）定义，
-- 此处集中列出是为了"照着第七章建库"不会漏建。

CREATE TABLE app_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
INSERT INTO app_meta(key, value) VALUES ('fts_enabled', '1');

-- 建库顺序约束：notes_fts 是 external content 表，content='notes' 要求 notes 表先于它创建；
-- 且必须先插入 fts_enabled='1'，否则下面三个触发器因 WHEN 恒假而全部不生效。
CREATE VIRTUAL TABLE notes_fts USING fts5(
  title, content, aliases,
  content='notes', content_rowid='id',
  tokenize='cjk_bigram'          -- 自定义分词器，注册见 8.3
);

-- 触发器：带 fts_enabled 开关的 WHEN 条件（全文档的唯一权威版本见 7.1）。
-- 不使用 5.4.2 那种无 WHEN 的讲解简化版：那样会让导入期 fts_enabled=0 的
-- "暂停同步"形同虚设（5.4.5 的性能收益全部丢失）。
-- aliases 直接取 notes.aliases 实列，不再每行跑 json_each（5.4 【M0 实测修正】）。
CREATE TRIGGER notes_ai AFTER INSERT ON notes
WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
BEGIN
  INSERT INTO notes_fts(rowid, title, content, aliases)
  VALUES (new.id, new.title, new.content, new.aliases);
END;

CREATE TRIGGER notes_ad AFTER DELETE ON notes
WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
BEGIN
  -- 'delete' 命令必须提供原值，否则索引残留、搜索会命中已删除的旧内容（5.4.2）。
  INSERT INTO notes_fts(notes_fts, rowid, title, content, aliases)
  VALUES ('delete', old.id, old.title, old.content, old.aliases);
END;

CREATE TRIGGER notes_au AFTER UPDATE ON notes
WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
 AND (old.title   IS NOT new.title
   OR old.content IS NOT new.content
   OR old.aliases IS NOT new.aliases)
 -- 仅在真正影响 FTS 三列的字段变化时触发。置顶 / 收藏 / 归档 / 移动 / 版本号递增 /
 -- updated_at 刷新都不改正文，若无条件触发会造成大量无谓的 FTS 删除+插入（写放大）。
BEGIN
  INSERT INTO notes_fts(notes_fts, rowid, title, content, aliases)
  VALUES ('delete', old.id, old.title, old.content, old.aliases);
  INSERT INTO notes_fts(rowid, title, content, aliases)
  VALUES (new.id, new.title, new.content, new.aliases);
END;
