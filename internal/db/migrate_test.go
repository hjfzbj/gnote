package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 8.4 的【验收】B：① 空库启动 → 建库成功且 user_version 为当前版本
// ② 在旧版本库上启动 → 迁移按序应用且数据保留
// ③ 迁移前自动生成一次备份
// ④ 注入一个失败迁移 → 启动失败、不静默降级、现场保留
// 另覆盖 7.1（全部表存在、触发器带 WHEN）、7.4（默认值）、8.3（双池 tokenizer 自检）。
//
// ── 本文件的性质：M1 阶段的**临时实现凭证**（审查决策 D1，选项 C）──────────
//
// 项目纪律是"仅黑盒验收、白盒测试最后阶段再做"，而 `scripts/acceptance/`（15.3 的
// 黑盒脚本目录）要到 **M2.0** 才建立 —— M1 是纯数据层、没有 HTTP 接口，此时 8.4 的
// 四条 B 级验收**没有任何黑盒载体**。因此本文件保留到 M2，作为这段窗口期里唯一的
// 自动化凭证，并承担一个黑盒做不到的职责：注入"失败迁移"（验收 ④）需要干扰内部路径，
// 黑盒脚本做不到。
//
// **退出条件（必须执行，不是可选项）**：M2.0 建立 `scripts/acceptance/` 后，
// 将 ①②③ 三条迁为黑盒用例（起二进制 → 打 HTTP → 断言），本文件随即删除；
// 验收 ④ 若届时仍无黑盒手段，保留本文件并在注释里写明理由。
// 在此之前**不得新增**任何 `_test.go`（红线：禁止新增白盒测试代码）。

var wantTables = []string{
	"users", "folders", "notes", "tags", "note_tags", "note_links", "note_mentions",
	"note_versions", "tasks", "daily_stats", "daily_touched_notes", "attachments",
	"templates", "daily_notes", "preferences", "app_meta", "notes_fts",
	// 第四十轮：手动排序改为视图级（006_view_note_order.sql）。顺序按 view_key
	// 分片存放，不再挂在 notes 上。
	"view_note_order",
}

var wantIndexes = []string{
	"idx_notes_updated", "idx_notes_created", "idx_notes_title", "idx_notes_title_d",
	"idx_notes_folder", "idx_links_source", "idx_links_target", "idx_links_uid",
	"idx_mentions_src", "idx_mentions_tgt", "idx_tasks_note_line",
	"idx_versions_note", "idx_attach_note", "idx_attach_orphan", "idx_attach_sha",
	"idx_note_tags_tag", "idx_daily_note", "idx_notes_trash", "idx_versions_time",
	"idx_notes_pinned", "idx_notes_favorite",
	// 第四十轮：视图级手动排序索引（006）。服务该视图内的顺序扫描；
	// 列表的 ORDER BY 是 COALESCE 表达式，仍会有一次 TEMP B-TREE（见 10.3 预算）。
	"idx_vno_key_pos",
}

// wantPreferences 是 7.4 的默认值表（不含 inbox_folder_id：它由收件箱文件夹创建后写入）。
var wantPreferences = map[string]string{
	// 【第五十九轮】自动备份默认关闭（用户要求"程序默认不备份"）。
	"backup_enabled":          "false",
	"backup_interval_hours":   "24",
	"backup_retain_count":     "7",
	"backup_dir":              "{DATA_DIR}/backups",
	"history_enabled":         "true",
	"history_retain_days":     "30",
	"daily_stats_retain_days": "365",
	"history_max_versions":    "30",
	"history_dedup_minutes":   "15",
	"trash_retain_days":       "30",
	"attachment_retain_days":  "30",
	"daily_word_goal":         "0",
	"typewriter_mode":         "false",
	"keybindings":             "{}",
	"list_view_mode":          "card",
	"kanban_group_by":         "tag",
	"theme":                   "paper",
	"theme_light":             "paper",
	"theme_dark":              "graphite-dark",
	"editor_font_size":        "16",
	// 【第六十一轮】排版四项 + 默认打开方式（009_editor_typography.sql）。
	"editor_font_family": "sans",
	"editor_line_height": "1.7",
	"editor_line_width":  "800",
	"default_open_mode":  "preview",
	// 【第六十三轮】010_reading_editor_prefs.sql：五项补充设置。
	"editor_paragraph_spacing": "0",
	"editor_first_line_indent": "0",
	"strict_line_breaks":       "false",
	"show_line_numbers":        "false",
	"spellcheck":               "false",
	"timezone":                 "Asia/Shanghai",
	// 【第十三轮】012_editor_narrow_width.sql 新增的默认值。
	// 迁移加了这一行却没同步本表，测试会报"preferences 行数 = 31, want 30"——
	// 属于判据滞后，不是迁移写错。新增偏好四件套时这张表必须同批更新。
	"editor_narrow_width": "800",
}

func TestOpenWithMigrationsOnEmptyDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	st, err := OpenWithMigrations(ctx, dir)
	if err != nil {
		t.Fatalf("空库启动失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	if got, want := mustVersion(t, ctx, st.DB), latestMigrationVersion(t); got != want {
		t.Errorf("user_version = %d, want %d", got, want)
	}

	for _, name := range wantTables {
		if !exists(ctx, st.DB, "table", name) && !existsVirtual(ctx, st.DB, name) {
			t.Errorf("缺少表 %s", name)
		}
	}
	for _, name := range wantIndexes {
		if !exists(ctx, st.DB, "index", name) {
			t.Errorf("缺少索引 %s", name)
		}
	}

	// 7.4：preferences 默认值必须齐全且取值正确。
	got := readPreferences(ctx, st.DB)
	if len(got) != len(wantPreferences) {
		t.Errorf("preferences 行数 = %d, want %d", len(got), len(wantPreferences))
	}
	for k, want := range wantPreferences {
		if got[k] != want {
			t.Errorf("preferences[%s] = %q, want %q", k, got[k], want)
		}
	}
	// inbox_folder_id 没有默认值，不应被写入。
	if _, ok := got["inbox_folder_id"]; ok {
		t.Error("inbox_folder_id 不应在默认值中（7.4：首次启动才写入）")
	}
}

// TestMigrateUpgradeKeepsDataAndBacksUp 覆盖 8.4 的验收 ② 与 ③。
func TestMigrateUpgradeKeepsDataAndBacksUp(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	backupDir := filepath.Join(dir, BackupsDirName)
	dbPath := filepath.Join(dir, DBFileName)

	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("加载迁移失败: %v", err)
	}
	if len(migrations) < 2 {
		t.Fatalf("迁移脚本至少需要 2 个才能验证升级路径，实际 %d", len(migrations))
	}

	// 1) 先造一个"旧版本库"：只应用到第 1 个迁移。
	d, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	if err := Migrate(ctx, d, backupDir, migrations[:1]); err != nil {
		t.Fatalf("旧版本建库失败: %v", err)
	}
	insertNote(t, ctx, d, "uid-old-0001", "旧标题", "旧正文")
	if got := mustVersion(t, ctx, d); got != 1 {
		t.Fatalf("user_version = %d, want 1", got)
	}
	_ = d.Close()

	// 2) 升级到最新版。
	d2, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("重开库失败: %v", err)
	}
	defer func() { _ = d2.Close() }()
	if err := Migrate(ctx, d2, backupDir, migrations); err != nil {
		t.Fatalf("升级失败: %v", err)
	}

	// 期望值取"迁移目录里最大的版本号"，不写死数字。
	// 【第 58 轮】原来这里写死 6，加 007 之后没同步，两个用例一直假红 ——
	// 而假红会掩盖真问题（比如迁移真的少跑了一个）。版本号是迁移目录的
	// **派生量**，判据就该从目录推，而不是抄一份。
	if got, want := mustVersion(t, ctx, d2), maxMigrationVersion(migrations); got != want {
		t.Errorf("升级后 user_version = %d, want %d", got, want)
	}
	var title string
	if err := d2.QueryRowContext(ctx, "SELECT title FROM notes WHERE uid='uid-old-0001'").Scan(&title); err != nil {
		t.Fatalf("数据未保留: %v", err)
	}
	if title != "旧标题" {
		t.Errorf("升级后标题 = %q, want 旧标题", title)
	}
	if len(readPreferences(ctx, d2)) == 0 {
		t.Error("003 未生效：preferences 为空")
	}

	// 3) 迁移前必须自动备份一次（8.4 第 3 条）。
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("读取备份目录失败: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("备份目录条目数 = %d, want 1", len(entries))
	}
	backupDB := filepath.Join(backupDir, entries[0].Name(), DBFileName)
	if _, err := os.Stat(backupDB); err != nil {
		t.Fatalf("备份产出的 notes.db 不存在: %v", err)
	}
}

// TestFailingMigrationFailsClosed 覆盖 8.4 的验收 ④。
func TestFailingMigrationFailsClosed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	backupDir := filepath.Join(dir, BackupsDirName)
	dbPath := filepath.Join(dir, DBFileName)

	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("加载迁移失败: %v", err)
	}

	d, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	if err := Migrate(ctx, d, backupDir, migrations[:1]); err != nil {
		t.Fatalf("建库失败: %v", err)
	}
	insertNote(t, ctx, d, "uid-before-fail", "迁移前标题", "迁移前正文")
	_ = d.Close()

	// 注入一个"第二条语句运行时失败"的迁移：第一条会先成功，用于验证整篇回滚。
	bad := append([]Migration{migrations[0]}, Migration{
		Version: 2,
		Name:    "deliberately_broken",
		SQL: "CREATE TABLE should_not_exist(x TEXT NOT NULL);\n" +
			"INSERT INTO should_not_exist(x) VALUES(NULL);",
	})

	d2, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("重开库失败: %v", err)
	}
	defer func() { _ = d2.Close() }()

	if err := Migrate(ctx, d2, backupDir, bad); err == nil {
		t.Fatal("失败迁移必须返回错误，实际返回 nil（静默降级）")
	}

	// 现场保留：版本没前进、半途表不存在、原有数据完好、库仍可用。
	if got := mustVersion(t, ctx, d2); got != 1 {
		t.Errorf("失败后 user_version = %d, want 1（应原地不动）", got)
	}
	if exists(ctx, d2, "table", "should_not_exist") {
		t.Error("迁移失败但第一张表已提交：迁移未在同一个事务内完成")
	}
	var title string
	if err := d2.QueryRowContext(ctx, "SELECT title FROM notes WHERE uid='uid-before-fail'").Scan(&title); err != nil {
		t.Fatalf("失败后数据丢失: %v", err)
	}
	if title != "迁移前标题" {
		t.Errorf("失败后标题 = %q, want 迁移前标题", title)
	}
}

// TestRefuseOlderBinary 验证不允许用旧版本二进制打开新库（降级启动必须失败）。
func TestRefuseOlderBinary(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DBFileName)

	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("加载迁移失败: %v", err)
	}
	d, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	if err := Migrate(ctx, d, filepath.Join(dir, BackupsDirName), migrations); err != nil {
		t.Fatalf("建库失败: %v", err)
	}
	_ = d.Close()

	d2, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("重开库失败: %v", err)
	}
	defer func() { _ = d2.Close() }()
	if err := Migrate(ctx, d2, filepath.Join(dir, BackupsDirName), migrations[:1]); err == nil {
		t.Fatal("schema 版本高于程序认识的版本时必须报错，实际放行")
	}
}

// TestFTSObjectsUsable 验证三个 FTS 对象可用，重点是对 5.4 【M0 实测修正】的回归：
// aliases 若不是 notes 的真实列，这里的 rebuild 会直接报 no such column: T.aliases。
func TestFTSObjectsUsable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	st, err := OpenWithMigrations(ctx, dir)
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	insertNote(t, ctx, st.DB, "uid-fts-0001", "笔记软件", "这是一篇关于笔记软件的测试文档", "gnote")

	// 触发器自动同步：查询侧同样走 cjk_bigram 切分。
	var n int
	if err := st.DB.QueryRowContext(ctx,
		"SELECT count(*) FROM notes_fts WHERE notes_fts MATCH '笔记'").Scan(&n); err != nil {
		t.Fatalf("FTS 查询失败: %v", err)
	}
	if n != 1 {
		t.Errorf("命中数 = %d, want 1", n)
	}

	// rebuild 是导入期与 CLI check-fts 的路径，必须是可用的。
	if _, err := st.DB.ExecContext(ctx, "INSERT INTO notes_fts(notes_fts) VALUES('rebuild')"); err != nil {
		t.Fatalf("notes_fts rebuild 失败（aliases 很可能不是 notes 的真实列）: %v", err)
	}
	var after int
	if err := st.DB.QueryRowContext(ctx,
		"SELECT count(*) FROM notes_fts WHERE notes_fts MATCH '软件'").Scan(&after); err != nil {
		t.Fatalf("rebuild 后查询失败: %v", err)
	}
	if after != 1 {
		t.Errorf("rebuild 后命中数 = %d, want 1", after)
	}

	// 双池都要注册分词器（8.3 的 B 级验收）。
	if err := st.SelfCheck(ctx); err != nil {
		t.Errorf("8.3 启动自检失败: %v", err)
	}
}

// TestTriggersUseFtsSwitch 验证 7.1 的 C 级验收：三个触发器全部带 fts_enabled 开关条件。
func TestTriggersUseFtsSwitch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	st, err := OpenWithMigrations(ctx, dir)
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	for _, name := range []string{"notes_ai", "notes_au", "notes_ad"} {
		var sqlText string
		if err := st.DB.QueryRowContext(ctx,
			"SELECT sql FROM sqlite_master WHERE type='trigger' AND name=?", name).Scan(&sqlText); err != nil {
			t.Fatalf("读取触发器 %s 失败: %v", name, err)
		}
		if !strings.Contains(sqlText, "fts_enabled") {
			t.Errorf("触发器 %s 缺少 fts_enabled 的 WHEN 条件（5.4.5 的暂停同步会失效）", name)
		}
	}
}

func insertNote(t *testing.T, ctx context.Context, d *sql.DB, uid, title, content string, aliasArgs ...string) {
	t.Helper()
	alias := ""
	if len(aliasArgs) > 0 {
		alias = aliasArgs[0]
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
		  VALUES(?, ?, ?, ?, '{}', '2026-10-09T00:00:00Z', '2026-10-09T00:00:00Z')`,
		uid, title, content, alias); err != nil {
		t.Fatalf("插入笔记失败: %v", err)
	}
}

func mustVersion(t *testing.T, ctx context.Context, d *sql.DB) int {
	t.Helper()
	v, err := SchemaVersion(ctx, d)
	if err != nil {
		t.Fatalf("读 user_version 失败: %v", err)
	}
	return v
}

// maxMigrationVersion 返回迁移集合里的最大版本号。
func maxMigrationVersion(ms []Migration) int {
	max := 0
	for _, m := range ms {
		if m.Version > max {
			max = m.Version
		}
	}
	return max
}

// latestMigrationVersion 从磁盘上的迁移目录推导"最新版本号"。
func latestMigrationVersion(t *testing.T) int {
	t.Helper()
	ms, err := LoadMigrations()
	if err != nil {
		t.Fatalf("加载迁移失败: %v", err)
	}
	return maxMigrationVersion(ms)
}

func readPreferences(ctx context.Context, d *sql.DB) map[string]string {
	out := map[string]string{}
	rows, err := d.QueryContext(ctx, "SELECT key, value FROM preferences")
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out
		}
		out[k] = v
	}
	return out
}

func exists(ctx context.Context, d *sql.DB, kind, name string) bool {
	var n int
	err := d.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type=? AND name=?", kind, name).Scan(&n)
	return err == nil && n > 0
}

func existsVirtual(ctx context.Context, d *sql.DB, name string) bool {
	var n int
	err := d.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE name=? AND sql LIKE 'CREATE VIRTUAL TABLE%'",
		name).Scan(&n)
	return err == nil && n > 0
}

/*
 * TestBackupDefaultOffFlipsLegacyDB 钉住「存量库的备份开关会被翻成关」。
 *
 * 只断言新库默认值是不够的：本轮改的是**默认值**，而真实的用户在升级前库里
 * 写着 `true`（旧版 003 的默认）。缺了这条翻转迁移，升级后备份会照旧每 24h
 * 跑一次 —— 用户"我已经改成默认不备份了"的诉求**静默不生效**。
 *
 * 判据按迁移内容定位那一条 SQL，不写死文件名/版本号：以后再插一个 00x 也不会假红。
 */
func TestBackupDefaultOffFlipsLegacyDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DBFileName)
	backupDir := filepath.Join(dir, BackupsDirName)

	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("加载迁移失败: %v", err)
	}
	var flip *Migration
	for i := range migrations {
		if strings.Contains(migrations[i].SQL, "backup_enabled") {
			flip = &migrations[i]
		}
	}
	if flip == nil {
		t.Fatal("没有找到翻转 backup_enabled 的迁移")
	}

	d, err := openOne(DSN(dbPath))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer func() { _ = d.Close() }()
	// 先只跑到翻转迁移**之前**，再手工造出"存量库"的样子（旧默认 true）。
	var upto []Migration
	for _, m := range migrations {
		if m.Version < flip.Version {
			upto = append(upto, m)
		}
	}
	if err := Migrate(ctx, d, backupDir, upto); err != nil {
		t.Fatalf("建旧版库失败: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"UPDATE preferences SET value='true' WHERE key='backup_enabled'"); err != nil {
		t.Fatalf("造存量状态失败: %v", err)
	}
	if got := readPreferences(ctx, d)["backup_enabled"]; got != "true" {
		t.Fatalf("前置条件不成立：backup_enabled = %q, want true", got)
	}

	// 升级到最新：必须被翻成 false。
	if err := Migrate(ctx, d, backupDir, migrations); err != nil {
		t.Fatalf("升级失败: %v", err)
	}
	if got := readPreferences(ctx, d)["backup_enabled"]; got != "false" {
		t.Errorf("存量库升级后 backup_enabled = %q, want false", got)
	}
}
