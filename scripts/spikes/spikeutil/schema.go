package spikeutil

import (
	"context"
	"database/sql"
)

// ApplyMinimalSchema 建立烟囱测试所需的最小模式。
//
// 这不是 7.1 的权威建表 DDL，只是 M0 验证 FTS / 并发所必需的最小集
// （notes + notes_fts + app_meta + 三个带 WHEN 的触发器，见 5.4.2 / 5.4.5）。
// M1.1 阶段以 internal/db/migrations/001_init.sql（7.1）为准，本函数随之废弃。
func ApplyMinimalSchema(ctx context.Context, d *sql.DB) error {
	stmts := []string{
		`CREATE TABLE notes (
			id         INTEGER PRIMARY KEY,
			uid        TEXT NOT NULL UNIQUE,
			title      TEXT NOT NULL DEFAULT '',
			content    TEXT NOT NULL DEFAULT '',
			metadata   TEXT NOT NULL DEFAULT '{}',
			-- aliases 必须是 notes 的**真实列**，不能只由触发器从 metadata 的 JSON 里抽取：
			-- content='notes' 的 external content 表执行 rebuild（5.4.5）时会
			--   SELECT title, content, aliases FROM notes AS T
			-- 若 aliases 不是 notes 的列，rebuild 直接报 "no such column: T.aliases"，
			-- 导入期的全量建索引与 CLI check-fts 全部失效。
			-- 代价：5.4.2 的触发器不再需要每行的 json_each（写入路径反而更快）。
			aliases    TEXT NOT NULL DEFAULT '',
			is_archived INTEGER NOT NULL DEFAULT 0,
			deleted_at TEXT,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX idx_notes_updated ON notes(updated_at DESC, id DESC)`,
		`CREATE TABLE app_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO app_meta (key, value) VALUES ('fts_enabled', '1')`,
		// tokenize='cjk_bigram' 依赖 8.3 的连接级注册；未注册则建表即失败。
		`CREATE VIRTUAL TABLE notes_fts USING fts5(
			title, content, aliases,
			content='notes', content_rowid='id',
			tokenize='cjk_bigram'
		)`,
		// 触发器带 WHEN 开关（5.4.5）：禁止用 DROP TRIGGER 实现导入期跳过。
		`CREATE TRIGGER notes_ai AFTER INSERT ON notes
		 WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
		 BEGIN
		   INSERT INTO notes_fts(rowid, title, content, aliases)
		   VALUES (new.id, new.title, new.content, new.aliases);
		 END`,
		`CREATE TRIGGER notes_ad AFTER DELETE ON notes
		 WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
		 BEGIN
		   INSERT INTO notes_fts(notes_fts, rowid, title, content, aliases)
		   VALUES ('delete', old.id, old.title, old.content, old.aliases);
		 END`,
		`CREATE TRIGGER notes_au AFTER UPDATE ON notes
		 WHEN (SELECT value FROM app_meta WHERE key = 'fts_enabled') = '1'
		 BEGIN
		   INSERT INTO notes_fts(notes_fts, rowid, title, content, aliases)
		   VALUES ('delete', old.id, old.title, old.content, old.aliases);
		   INSERT INTO notes_fts(rowid, title, content, aliases)
		   VALUES (new.id, new.title, new.content, new.aliases);
		 END`,
	}
	return WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		for _, st := range stmts {
			if _, err := conn.ExecContext(ctx, st); err != nil {
				return err
			}
		}
		return nil
	})
}

// FTSProbe 执行 8.3 要求的探测查询。
//
// 绝不能用 INSERT INTO notes_fts(notes_fts) VALUES('rebuild') 探测：那是全量重建，
// 1 万篇折算 90 s，双池各跑一次直接击穿"冷启动 < 3 s"。FTS5 在打开虚拟表时
// 就会定位 tokenizer，因此一条 MATCH 查询即可完成探测（空表同样有效）。
func FTSProbe(d *sql.DB) error {
	var n int
	return d.QueryRow(`SELECT count(*) FROM notes_fts WHERE notes_fts MATCH 'test'`).Scan(&n)
}
