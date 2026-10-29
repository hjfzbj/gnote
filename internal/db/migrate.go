package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"notes/internal/db/bigram"
)

// DBFileName / BackupsDirName 是 {DATA_DIR} 下的固定名字（7.4 的备份目录口径）。
const (
	DBFileName     = "notes.db"
	BackupsDirName = "backups"
)

// migrationsFS 在编译期把全部迁移脚本嵌入二进制（8.4）。
//
// 嵌入是必须的：运行时从磁盘读 .sql 的话，"二进制自包含"（11.1）就不成立，
// 换台机器拷过去会因找不到迁移脚本而无法启动。
//
//go:embed migrations/*.sql
var migrationsFS embed.FS

const migrationsDir = "migrations"

// migrationFileRe 约束文件名：`<序号>_<小写下划线名>.sql`。
var migrationFileRe = regexp.MustCompile(`^(\d{3})_([a-z0-9_]+)\.sql$`)

// Migration 是一个迁移脚本。Version 等于文件名中的序号，即应用后的 user_version。
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// LoadMigrations 读取嵌进来的迁移脚本并按序号升序返回。
//
// 序号必须是从 1 开始的连续整数且无重复：跳跃或重复会让 user_version 失去
// "已应用到第几步"的含义，届时"是否需要迁移"的判断本身就是错的。
func LoadMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationsFS, migrationsDir)
	if err != nil {
		return nil, fmt.Errorf("读取嵌入的迁移目录失败: %w", err)
	}

	type found struct {
		file    string
		version int
		name    string
	}
	var list []found
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("迁移文件名不符合 <序号>_<名字>.sql: %q", e.Name())
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("迁移文件序号非法: %q", e.Name())
		}
		list = append(list, found{file: e.Name(), version: v, name: m[2]})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("没有找到任何迁移脚本")
	}
	sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })

	out := make([]Migration, 0, len(list))
	for i, f := range list {
		if f.version != i+1 {
			return nil, fmt.Errorf("迁移序号必须从 1 连续：第 %d 个文件的序号是 %d", i+1, f.version)
		}
		b, err := fs.ReadFile(migrationsFS, migrationsDir+"/"+f.file)
		if err != nil {
			return nil, fmt.Errorf("读取迁移脚本 %s 失败: %w", f.file, err)
		}
		out = append(out, Migration{Version: f.version, Name: f.name, SQL: string(b)})
	}
	return out, nil
}

// OpenWithMigrations 是带迁移的启动入口（8.4）。
//
// 步骤刻意按此顺序：打开主池 → 迁移（含迁移前备份）→ 打开任务池 → 8.3 启动自检。
// 迁移必须在任何业务查询之前完成，因此不能用"双池一起开，再挑一个迁移"的写法。
func OpenWithMigrations(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	migrations, err := LoadMigrations()
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, DBFileName)

	mainDB, err := openOne(DSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("打开主池失败: %w", err)
	}
	if err := Migrate(ctx, mainDB, filepath.Join(dataDir, BackupsDirName), migrations); err != nil {
		_ = mainDB.Close()
		return nil, err
	}
	taskDB, err := openOne(DSN(dbPath))
	if err != nil {
		_ = mainDB.Close()
		return nil, fmt.Errorf("打开任务池失败: %w", err)
	}
	st := &Store{DB: mainDB, TaskDB: taskDB, dbPath: dbPath}
	if err := st.SelfCheck(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}
	// 8.2 / 1.1（第 58 轮）：先接管 checkpoint 调度，再启动维护循环。
	// 顺序不可换 —— 若先起循环再改 PRAGMA，中间那一小段时间里 autocheckpoint
	// 仍会在提交路径上触发，等于把要消除的尖峰留了个窗口。
	if err := st.takeOverCheckpointing(); err != nil {
		_ = st.Close()
		return nil, err
	}
	// 8.2：① 1 s 的 PASSIVE（接替 autocheckpoint，控延迟）；② 空闲 30 min 的
	// TRUNCATE（控 `-wal` 文件大小）。放在自检之后 —— 自检失败即启动失败，
	// 此时不该留下任何常驻 goroutine。
	st.startMaintenance()
	return st, nil
}

// Migrate 把 d 升级到 migrations 的最后一个版本（8.4）。
//
// 行为纪律（C 级验收）：
//   - 每个迁移在自己的一个事务内：BEGIN IMMEDIATE → 执行脚本 → user_version +1 → COMMIT，
//     **版本号与 DDL 同时提交**，"表建了一半但版本已前进"这类残留在构造上不可能出现；
//   - 迁移前自动备份一次（current > 0 时）；
//   - 失败即返回错误，**绝不静默降级**：不删库、不自动回滚到备份、不跳过失败的脚本。
func Migrate(ctx context.Context, d *sql.DB, backupDir string, migrations []Migration) error {
	if len(migrations) == 0 {
		return fmt.Errorf("没有可用的迁移脚本")
	}
	current, err := schemaVersion(ctx, d)
	if err != nil {
		return err
	}
	target := len(migrations)
	switch {
	case current > target:
		// 用旧版本二进制打开新库：继续跑下去只会把不认识的 schema 写坏，必须拒绝启动。
		return fmt.Errorf("数据库 schema 版本 %d 高于本程序认识的 %d：请升级服务端，禁止降级启动", current, target)
	case current == target:
		return nil
	}

	// 迁移前备份（8.4 第 3 条）。current == 0 说明库尚不存在/刚建，无数据可丢，跳过。
	if current > 0 {
		backupPath, err := backupBeforeMigration(ctx, d, backupDir, current)
		if err != nil {
			return fmt.Errorf("迁移前备份失败（未改动数据库）: %w", err)
		}
		fmt.Printf("迁移前已备份到 %s\n", backupPath)
	}

	for _, mig := range migrations[current:] {
		if err := applyMigration(ctx, d, mig); err != nil {
			// 【审查修正 F5】这里必须是 mig.Version-1，不是循环开始前读到的 current。
			// 从 v1 升 v3 而第 2 个迁移失败时，库实际停在 v2；用 current 会说成"保持在 v1"，
			// 让恢复的人按错误的版本去排查（现有单测注入的失败迁移恰好是第一个，测不出来）。
			return fmt.Errorf("迁移 %03d_%s 失败，已回滚该迁移、数据库保持在版本 %d（现场保留）: %w",
				mig.Version, mig.Name, mig.Version-1, err)
		}
	}
	return nil
}

// SchemaVersion 读回 PRAGMA user_version。
func SchemaVersion(ctx context.Context, d *sql.DB) (int, error) {
	return schemaVersion(ctx, d)
}

func schemaVersion(ctx context.Context, d *sql.DB) (int, error) {
	var v int
	if err := d.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("读回 user_version 失败: %w", err)
	}
	return v, nil
}

// applyMigration 在单个事务内执行一个迁移脚本并同步 user_version。
func applyMigration(ctx context.Context, d *sql.DB, mig Migration) error {
	return WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 脚本整体一次 Exec：驱动在无绑定参数时走 sqlite3_exec，会把脚本里的
		// 多条语句逐条跑完（包括 BEGIN...END 的触发器体，不能自行按 ';' 切分）。
		//
		// 【审查修正 F2｜需本地验证】这条"多语句 Exec"的假设**没有被 M0 实测覆盖** ——
		// M0 烟囱的 spikeutil/schema.go 是把 DDL 拆成 []string 逐条 Exec 的，走的不是
		// 同一条路径。风险可控（若假设不成立，001_init.sql 只会建出第一张表，
		// TestOpenWithMigrationsOnEmptyDir 断言 16 张表时立刻失败，不会静默），
		// 但**必须在本地跑一次 `go test ./internal/db/` 确认**。
		//
		// 若确认失败，改为按语句拆分逐条执行，且**必须特殊处理触发器体的
		// BEGIN...END**（不能按 ';' 简单切分；标准做法是累积到 sqlite3_complete() 为真，
		// 见 pressly/goose 的 SQL 语句解析器）。8.4 只要求"每个迁移在一个事务内"，
		// 两种写法都满足，届时改实现即可，无需改方案书。
		if _, err := conn.ExecContext(ctx, mig.SQL); err != nil {
			return err
		}
		// user_version 与 DDL 同事务提交，避免"DDL 成功、版本号没跟上"。
		_, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", mig.Version))
		return err
	})
}

// backupBeforeMigration 按 5.12.2 的目录布局 VACUUM INTO 出一份迁移前快照，
// 并按 5.12.3 对副本做 quick_check（"备份不校验等于没有备份"）。
//
// 时间戳用本机时区而非 preferences.timezone：迁移运行在偏好可读之前，
// 且此备份只服务于"本次迁移失败时手动恢复"，唯一性靠秒级时间戳保证即可。
func backupBeforeMigration(ctx context.Context, d *sql.DB, backupDir string, fromVersion int) (string, error) {
	name := fmt.Sprintf("backup-pre-migrate-v%d-%s", fromVersion, time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	for i := 0; ; i++ {
		dirName := name
		if i > 0 {
			dirName = fmt.Sprintf("%s-%d", name, i)
		}
		target := filepath.Join(backupDir, dirName, DBFileName)
		if _, err := os.Stat(target); err == nil {
			continue // 同一秒内已存在，换一个名字
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		if err := vacuumInto(ctx, d, target, backupDir); err != nil {
			return "", err
		}
		if err := checkCopy(ctx, target); err != nil {
			return "", err
		}
		return target, nil
	}
}

// vacuumInto 执行 VACUUM INTO。
//
// 5.12.1：VACUUM INTO **不接受绑定参数**，只能拼字面量，因此目标路径必须先做
// 白名单校验再转义单引号。SQLite 不会覆盖已存在的目标文件，故调用方负责取名。
func vacuumInto(ctx context.Context, d *sql.DB, targetPath, mustBeUnder string) error {
	abs := filepath.Clean(targetPath)
	prefix := filepath.Clean(mustBeUnder) + string(os.PathSeparator)
	if strings.Contains(filepath.Base(filepath.Dir(abs)), "..") || !strings.HasPrefix(abs, prefix) {
		return fmt.Errorf("非法的备份目标路径: %q（必须在 %q 内）", abs, mustBeUnder)
	}
	escaped := strings.ReplaceAll(abs, "'", "''")
	if _, err := d.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return fmt.Errorf("VACUUM INTO %q 失败: %w", abs, err)
	}
	return nil
}

// checkCopy 对备份副本执行 quick_check（5.12.3）。
//
// 用 openForVerify 而非 openOne：副本必须保持 VACUUM INTO 产出的原样
// （delete 模式、自包含），校验过程不得改写它（见 openForVerify 的 F3 说明）。
func checkCopy(ctx context.Context, copyPath string) error {
	d, err := openForVerify(copyPath)
	if err != nil {
		return fmt.Errorf("打开备份副本失败: %w", err)
	}
	defer func() { _ = d.Close() }()
	var result string
	if err := d.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return fmt.Errorf("对备份副本执行 quick_check 失败: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("备份副本 quick_check = %q", result)
	}
	return nil
}

// SelfCheck 是 8.3 要求的启动自检，两个池都要覆盖。
//
// 缺 taskDB 会导致导入期 FTS 重建静默失败，因此不能只测主池。
func (s *Store) SelfCheck(ctx context.Context) error {
	// (a) tokenizer 是否真的注册了。FTS5 在**打开虚拟表时**就定位 tokenizer，
	//     未注册则任何 MATCH 查询都报 no such tokenizer，一条 LIMIT 1 的查询即可探测。
	//     绝不用 INSERT INTO notes_fts(notes_fts) VALUES('rebuild') 探测——那会全量
	//     重建索引，1 万篇折算 90 s，直接击穿 9.6 的"冷启动 < 3 s"。
	for name, d := range map[string]*sql.DB{"db": s.DB, "taskDB": s.TaskDB} {
		var n int
		if err := d.QueryRowContext(ctx,
			"SELECT count(*) FROM notes_fts WHERE notes_fts MATCH 'test'").Scan(&n); err != nil {
			return fmt.Errorf("%s: %s 分词器未正确注册: %w", name, bigram.Name, err)
		}
	}

	// (b) FTS 触发器开关必须处于开启态（导入异常中断后可能残留 '0'）。
	var ftsOn string
	if err := s.DB.QueryRowContext(ctx,
		"SELECT COALESCE((SELECT value FROM app_meta WHERE key='fts_enabled'), '')").Scan(&ftsOn); err != nil {
		return fmt.Errorf("读取 fts_enabled 失败: %w", err)
	}
	if ftsOn != "1" {
		if _, err := s.DB.ExecContext(ctx,
			"UPDATE app_meta SET value='1' WHERE key='fts_enabled'"); err != nil {
			return fmt.Errorf("重置 fts_enabled 失败: %w", err)
		}
		fmt.Printf("warn: fts_enabled 为 %q，已置回 1；请执行 check-fts 重建索引\n", ftsOn)
	}

	// (c) 三个触发器必须都在。
	var triggers int
	if err := s.DB.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type='trigger' "+
			"AND name IN ('notes_ai','notes_au','notes_ad')").Scan(&triggers); err != nil {
		return fmt.Errorf("检查 FTS 触发器失败: %w", err)
	}
	if triggers != 3 {
		return fmt.Errorf("FTS 触发器缺失: 找到 %d 个，应为 3 个", triggers)
	}
	return nil
}
