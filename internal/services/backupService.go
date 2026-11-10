package services

// 5.12 数据备份（目录级快照）+ 5.12.1 ~ 5.12.3 的调用方式、含附件与完整性校验。
//
// **为什么备份单元是目录而不是单个文件**（5.12.2）：正文里的图片以
// `/api/attachments/<uid>/content` 链接存在，物理文件在 `{DATA_DIR}/uploads/` 下。
// 只备份 `.db` 会让恢复后的笔记大面积残缺 —— 列表、搜索、标题全都正常，
// 几百篇笔记却挂着一堆失效图片。这比"整篇丢失"更难发现。

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
	"notes/internal/util"
	"notes/internal/version"
)

// AppVersion 写进 manifest.json，供用户在多个备份之间辨认。
//
// 【预览版发布】不再在这里硬编码第二份版本号：全应用唯一真源是
// internal/version.Version（SemVer 2.0.0），/api/version 与备份清单都读它。
// 保留这个包级变量是为了不改变既有调用点与 ldflags 覆盖能力；链接期若用
// -X notes/internal/version.Version=... 注入，这里在包初始化时即可取到新值。
var AppVersion = version.Version

// manifestName 是备份目录内的清单文件名（5.12.2）。
const manifestName = "manifest.json"

// BackupPrefix 是备份目录名的固定前缀（5.12：backup-{YYYYMMDD-HHmmss}）。
const BackupPrefix = "backup-"

// backupReserveBytes 是退化为复制时给 SQLite 与 WAL 留的余量（沿用 5.10.3 的 256 MB 口径）。
const backupReserveBytes = 256 << 20

// backupDirPlaceholder 是 7.4 默认备份目录里的占位符，在此处展开（5.12.1）。
const backupDirPlaceholder = "{DATA_DIR}"

// ── 响应契约（6.5）───────────────────────────────────────────────────

// BackupInfo 是 GET /api/backups 的每一项。
//
// Verified **必须返回**：恢复时用户要挑一个能用的备份，没有这个字段只能靠猜
// （manifest.json 的作用就是"让用户一眼看出这个备份有 3,842 篇、校验通过"）。
type BackupInfo struct {
	Name            string `json:"name"`
	CreatedAt       string `json:"createdAt"`
	NoteCount       int    `json:"noteCount"`
	AttachmentCount int    `json:"attachmentCount"`
	Verified        bool   `json:"verified"`
	DBSize          int64  `json:"dbSize"`
}

// Manifest 是备份目录内的 manifest.json。
type Manifest struct {
	CreatedAt       string `json:"createdAt"`
	NoteCount       int    `json:"noteCount"`
	SchemaVersion   int    `json:"schemaVersion"`
	SQLiteVersion   string `json:"sqliteVersion"`
	AppVersion      string `json:"appVersion"`
	DBSize          int64  `json:"dbSize"`
	AttachmentCount int    `json:"attachmentCount"`
	Verified        bool   `json:"verified"`
}

// BackupJob 是 GET /api/backup/:jobId 的响应体（6.5）。
//
// Percent 恒为 null：`VACUUM INTO` **没有中间进度**（不像 rebuild 能报百分比），
// 前端据此显示不确定动画。它不是"还没实现进度"，而是这类操作本就没有可报的进度。
type BackupJob struct {
	ID      string `json:"jobId"`
	Status  string `json:"status"` // running | done | failed
	Percent *int   `json:"percent"`
	Error   string `json:"error,omitempty"`
	DirName string `json:"dirName,omitempty"`
}

// 任务状态（6.5）。
const (
	BackupRunning = "running"
	BackupDone    = "done"
	BackupFailed  = "failed"
)

// ── 并发保护（5.12：内存标记 → 409 BACKUP_IN_PROGRESS）───────────────

var (
	backupMu      sync.Mutex
	backupRunning bool
	// backupJobs 保留最近若干次任务供轮询。上限是必需的：轮询端点存在，
	// 若无限累积就是内存泄漏（一个长期运行的服务会攒下成千上万个任务）。
	backupJobs   = map[string]*BackupJob{}
	backupJobSeq int
)

const backupJobKeep = 64

// ── 环境 ──────────────────────────────────────────────────────────────

// BackupEnv 是备份需要的两份路径。
//
// BackupDir 是**已展开**的真实目录（{DATA_DIR} 占位符已替换），展开只在这里发生
// 一次（5.12.1 / M2.6-R3：占位符是唯一入库形态，展开只在最终消费点发生）。
type BackupEnv struct {
	DataDir   string
	BackupDir string
}

// ResolveBackupDir 读取 preferences.backup_dir 并展开 {DATA_DIR} 占位符。
func ResolveBackupDir(ctx context.Context, d *sql.DB, dataDir string) string {
	raw := prefString(ctx, d, "backup_dir", backupDirPlaceholder+"/backups")
	return strings.ReplaceAll(raw, backupDirPlaceholder, dataDir)
}

// ── 触发与轮询 ────────────────────────────────────────────────────────

// StartBackup 触发一次备份，返回 jobId。
//
// 已在执行中 → 409 BACKUP_IN_PROGRESS（5.12 并发保护）。
//
// 备份在**后台**跑：`VACUUM INTO` 在 1 万篇库上是秒级操作，同步返回会让
// `POST /api/backup` 挂住几十秒，前端按钮转圈且可能被代理超时切断。
// 202 + jobId + 轮询是长任务的通行做法（RFC 7240 的 202 Accepted 语义）。
func StartBackup(ctx context.Context, d *sql.DB, env BackupEnv, now string) (string, *apierr.Error) {
	backupMu.Lock()
	if backupRunning {
		backupMu.Unlock()
		return "", apierr.New(apierr.BackupInProgress, "备份正在进行中")
	}
	backupRunning = true
	backupJobSeq++
	id := strconv.Itoa(backupJobSeq) + "-" + sanitizeTS(now)
	job := &BackupJob{ID: id, Status: BackupRunning}
	backupJobs[id] = job
	backupMu.Unlock()

	// 用 Background：备份不属于任何一个 HTTP 请求，请求被取消不应让它半途而废
	// （半途而废会留下一个不完整的备份目录）。
	go func() {
		defer func() {
			backupMu.Lock()
			backupRunning = false
			backupMu.Unlock()
		}()
		res := runBackup(context.Background(), d, env, now)
		backupMu.Lock()
		job.Status = res.status
		job.Error = res.err
		job.DirName = res.dirName
		trimJobs()
		backupMu.Unlock()
	}()
	return id, nil
}

// GetBackupJob 查一个备份任务的状态。不存在 → 404。
func GetBackupJob(id string) (*BackupJob, *apierr.Error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	j, ok := backupJobs[id]
	if !ok {
		return nil, apierr.New(apierr.NotFound, "备份任务不存在")
	}
	cp := *j
	return &cp, nil
}

// trimJobs 丢弃旧任务，只保留最近 backupJobKeep 个（调用方持有锁）。
func trimJobs() {
	if len(backupJobs) <= backupJobKeep {
		return
	}
	// 按序号升序淘汰：id 形如 "<seq>-<ts>"。
	keys := make([]string, 0, len(backupJobs))
	for k := range backupJobs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool {
		na, _ := strconv.Atoi(strings.SplitN(keys[a], "-", 2)[0])
		nb, _ := strconv.Atoi(strings.SplitN(keys[b], "-", 2)[0])
		return na < nb
	})
	for _, k := range keys[:len(keys)-backupJobKeep] {
		delete(backupJobs, k)
	}
}

// sanitizeTS 把 RFC3339 串压成可用于目录名/任务 id 的形态。
func sanitizeTS(s string) string {
	s = strings.NewReplacer(":", "", "-", "", ".", "").Replace(s)
	if len(s) > 15 {
		s = s[:15]
	}
	return s
}

// ── 执行 ──────────────────────────────────────────────────────────────

type backupOutcome struct {
	status  string
	err     string
	dirName string
}

// runBackup 执行一次完整备份。任何一步失败即整体失败（不轮换）。
//
// **顺序不可颠倒**（5.12.2）：先 `VACUUM INTO` 产出 notes.db，后复制 uploads/。
// 这样"库里记了某个附件、但附件没被复制进来"只可能发生在备份期间**新建**的附件上
// （极少且可容忍）；反过来"附件复制进来了、库里没有"则会产生孤儿堆积。
// 前者一次备份就自愈，后者要等 30 天清理任务。
func runBackup(ctx context.Context, d *sql.DB, env BackupEnv, now string) backupOutcome {
	dir, name, err := newBackupDir(env.BackupDir, now)
	if err != nil {
		return backupOutcome{status: BackupFailed, err: err.Error()}
	}
	res := doBackup(ctx, d, env, dir, name, now)
	if res.status == BackupFailed {
		// 失败时**不删除**目录：留给用户一个可检查的现场（比如 uploads 复制
		// 到一半的目录），且失败目录的 verified=false 会显示在列表里。
		// 这与"校验失败不轮换"是同一条原则：**一次失败不得让用户失去已有的东西**。
		_ = writeManifest(dir, name, Manifest{CreatedAt: now, AppVersion: AppVersion, Verified: false})
	}
	return res
}

func doBackup(ctx context.Context, d *sql.DB, env BackupEnv, dir, name, now string) backupOutcome {
	// ① 前置 checkpoint：先把 WAL 折叠回主库，使备份文件自包含（5.12.1 / 8.2）。
	//
	// 它是**可选的**：checkpoint 持写锁，WAL 很大时可能变慢。失败只告警继续 ——
	// 跳过它 `VACUUM INTO` 仍然产出一致快照，只是不够便于归档。
	if _, err := d.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		fmt.Printf("WARN: 备份前 wal_checkpoint 失败（继续备份）: %v\n", err)
	}

	// ② VACUUM INTO 产出 notes.db
	dbPath := filepath.Join(dir, db.DBFileName)
	if err := vacuumInto(ctx, d, dbPath, env.BackupDir); err != nil {
		return backupOutcome{status: BackupFailed, err: err.Error()}
	}

	// ③ 校验副本（quick_check + foreign_key_check）—— **在标记成功与轮换之前**
	if err := db.VerifyBackupCopy(ctx, dbPath); err != nil {
		return backupOutcome{status: BackupFailed, err: err.Error()}
	}

	// ④ 复制 uploads/（硬链接优先，失败退化为复制且先做磁盘预检）
	srcUploads := filepath.Join(env.DataDir, "uploads")
	dstUploads := filepath.Join(dir, "uploads")
	n, err := copyUploads(srcUploads, dstUploads)
	if err != nil {
		return backupOutcome{status: BackupFailed, err: err.Error()}
	}

	// ⑤ 收集元信息
	noteCount := countNotes(ctx, d)
	fi, statErr := os.Stat(dbPath)
	var dbSize int64
	if statErr == nil {
		dbSize = fi.Size()
	}
	m := Manifest{
		CreatedAt:       now,
		NoteCount:       noteCount,
		SchemaVersion:   schemaVersion(ctx, d),
		SQLiteVersion:   sqliteVersion(ctx, d),
		AppVersion:      AppVersion,
		DBSize:          dbSize,
		AttachmentCount: n,
		Verified:        true,
	}
	if err := writeManifest(dir, name, m); err != nil {
		return backupOutcome{status: BackupFailed, err: err.Error()}
	}

	// ⑥ 轮换 —— **只在校验通过之后**（5.12：否则一次失败会把最后一个好备份挤掉，
	// 用户在同一时刻失去全部恢复点）
	if err := rotate(env.BackupDir, prefInt(ctx, d, "backup_retain_count", 7)); err != nil {
		// 轮换失败不影响本次备份成功，但要让用户看见
		fmt.Printf("WARN: 备份轮换失败: %v\n", err)
	}
	return backupOutcome{status: BackupDone, dirName: name}
}

// newBackupDir 按用户时区时间戳生成一个新的备份目录（SQLite 不会覆盖已存在的
// 目标文件，因此每次备份都必须生成新目录名）。
func newBackupDir(backupDir, now string) (string, string, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	base := BackupPrefix + tsToName(now)
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(backupDir, name)
		if _, err := os.Stat(filepath.Join(dir, db.DBFileName)); err == nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
		return dir, name, nil
	}
}

// tsToName 把时间戳串格式化成 20060102-150405。
//
// 时间戳按**用户时区**取（与 5.8.1 一致），秒级精度保证同一小时内多次备份不冲突。
func tsToName(now string) string {
	t := parseTS(now)
	return t.Format("20060102-150405")
}

// vacuumInto 执行 VACUUM INTO（5.12.1）。
//
// **VACUUM INTO 不接受绑定参数**，只能拼进 SQL 字面量，因此路径必须先做白名单
// 校验（必须落在 backupDir 内）再转义单引号。
func vacuumInto(ctx context.Context, d *sql.DB, target, backupDir string) error {
	abs := filepath.Clean(target)
	prefix := filepath.Clean(backupDir) + string(os.PathSeparator)
	if !strings.HasPrefix(abs, prefix) {
		return fmt.Errorf("非法的备份目标路径: %q（必须在 %q 内）", abs, backupDir)
	}
	escaped := strings.ReplaceAll(abs, "'", "''")
	if _, err := d.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return fmt.Errorf("VACUUM INTO 失败: %w", err)
	}
	return nil
}

// copyUploads 复制附件目录，返回复制的文件数。
//
// 写死的策略（5.12.2）：
//  1. **优先硬链接**：同分区时几乎零耗时、零额外空间 —— 备份 7 份附件不会占 7 倍
//     空间，这与个人自部署的磁盘现实直接相关；
//  2. **硬链接失败则退化为复制**：此时**必须先做磁盘预检**（可用 > uploads 总大小
//     + 256 MB），不足则**备份整体失败**并提示，而不是产出一份"只有一半附件"的备份；
//  3. **不做增量 / 不做去重**：附件本身已按 sha256 去重，硬链接下重复数据成本已
//     被吸收。增量备份需要维护备份链，是个人场景下典型的过度设计。
func copyUploads(src, dst string) (int, error) {
	if _, err := os.Stat(src); err != nil {
		// 没有 uploads/ 是合法的（用户还没上传过任何附件）
		return 0, nil
	}
	var files []string
	var total int64
	err := filepath.WalkDir(src, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			return nil
		}
		fi, err := de.Info()
		if err != nil {
			return err
		}
		files = append(files, p)
		total += fi.Size()
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, nil
	}

	// 第一轮：全部尝试硬链接
	if n, err := linkAll(src, dst, files); err == nil {
		return n, nil
	}
	// 退化为复制：清掉半成品，先做磁盘预检
	_ = os.RemoveAll(dst)
	free, ferr := util.FreeBytes(dstParent(dst))
	if ferr == nil && uint64(total+backupReserveBytes) > free {
		return 0, fmt.Errorf("磁盘空间不足，无法复制附件（需要 %d 字节 + 256 MB 余量，可用 %d）",
			total, free)
	}
	return copyAll(src, dst, files)
}

// dstParent 取一个尚不存在的目标目录的父目录（磁盘余量查询需要已存在的路径）。
func dstParent(dst string) string {
	return filepath.Dir(filepath.Clean(dst))
}

func linkAll(src, dst string, files []string) (int, error) {
	n := 0
	for _, p := range files {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return n, err
		}
		target := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return n, err
		}
		if err := os.Link(p, target); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func copyAll(src, dst string, files []string) (int, error) {
	n := 0
	for _, p := range files {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return n, err
		}
		target := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return n, err
		}
		if err := copyFile(p, target); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ── 清单 ──────────────────────────────────────────────────────────────

func writeManifest(dir, name string, m Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, manifestName), b, 0o644)
}

func readManifest(dir string) (Manifest, bool) {
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return Manifest{}, false
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, false
	}
	return m, true
}

func countNotes(ctx context.Context, d *sql.DB) int {
	var n int
	_ = d.QueryRowContext(ctx, `SELECT count(*) FROM notes`).Scan(&n)
	return n
}

func schemaVersion(ctx context.Context, d *sql.DB) int {
	var n int
	_ = d.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&n)
	return n
}

func sqliteVersion(ctx context.Context, d *sql.DB) string {
	var s string
	_ = d.QueryRowContext(ctx, `SELECT sqlite_version()`).Scan(&s)
	return s
}

// ── 列表 / 删除 / 轮换（5.12）────────────────────────────────────────

// ListBackups 列出备份目录（按目录时间倒序，最新的在前）。
func ListBackups(backupDir string) ([]BackupInfo, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupInfo{}, nil
		}
		return nil, err
	}
	out := []BackupInfo{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(backupDir, name)
		info := BackupInfo{Name: name}
		if m, ok := readManifest(full); ok {
			info.CreatedAt = m.CreatedAt
			info.NoteCount = m.NoteCount
			info.AttachmentCount = m.AttachmentCount
			info.Verified = m.Verified
			info.DBSize = m.DBSize
		} else {
			// 没有 manifest（旧布局或手工放的目录）：verified 必须为 false。
			// **不能因为 manifest 缺失就猜测它是好的** —— 那正是
			// "没演练过的备份是猜测，不是安全网"要避免的情形。
			info.CreatedAt = createdAtOf(full)
		}
		if info.DBSize == 0 {
			if fi, err := os.Stat(filepath.Join(full, db.DBFileName)); err == nil {
				info.DBSize = fi.Size()
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name > out[b].Name })
	return out, nil
}

// createdAtOf 取目录的修改时间作为兜底 createdAt。
func createdAtOf(dir string) string {
	fi, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	return fi.ModTime().UTC().Format(time.RFC3339)
}

// ── 归档下载（第八十轮：迁移能力）────────────────────────────────────
//
// 【为什么必须有这个端点】
//
// 备份一直是"服务端目录里的一份快照"：用户要把数据搬到另一台机器，只能
// 通过 SSH / 文件管理器去 `{DATA_DIR}/backups/` 里拷 —— 而本产品的部署形态
// 是"解压双击单个二进制、用浏览器操作"，很多用户根本没有一条命令行通道。
// 于是"我有备份"和"我能把它带走"是两件事，这正是迁移时最容易卡住的地方。
//
// 行业口径（Trilium 的 Backup 面板、Vaultwarden 的 `backup` 命令、Memos 的
// 数据库+资源目录说明）一致：**一份自包含的归档**（库 + 附件 + 版本清单），
// 能下载、能拷走、能在新机器上还原。
//
// 这里刻意**不新建一种归档格式**：直接打包已有的 `backup-<时间戳>/` 目录。
// 备份目录本来就是自包含的（notes.db + uploads/ + manifest.json），再发明
// 一个"导出包"只会让"备份"和"可迁移"变成两套需要各自验证的东西。

// ArchivableBackupDir 校验备份名并返回它的绝对目录。写响应头之前调用它，
// 这样"名字不合法 / 目录不存在"还能返回 400 / 404，而不是写了一半 zip 才失败。
func ArchivableBackupDir(backupDir, name string) (string, *apierr.Error) {
	if !backupNameRe.MatchString(name) {
		return "", apierr.New(apierr.InvalidArgument, "备份名不合白名单")
	}
	full := filepath.Clean(filepath.Join(backupDir, name))
	prefix := filepath.Clean(backupDir) + string(os.PathSeparator)
	if !strings.HasPrefix(full, prefix) {
		return "", apierr.New(apierr.InvalidArgument, "备份名不合白名单")
	}
	fi, err := os.Stat(full)
	if err != nil || !fi.IsDir() {
		return "", apierr.New(apierr.NotFound, "备份不存在")
	}
	return full, nil
}

// WriteBackupArchive 把一个备份目录打成 zip 写入 w（流式，不落临时文件）。
//
// 流式而不是"先打包到磁盘再发送"：备份可能有几 GB（附件是大头），再复制一份
// 就要额外占同样多的磁盘 —— 而磁盘紧张恰恰是用户来备份的常见原因。
//
// zip 条目保留原始修改时间（`zip.FileInfoHeader`）：否则解压出来全是 1980 年，
// 用户无法在文件管理器里判断这批附件是哪次备份的。
func WriteBackupArchive(dir string, w io.Writer) error {
	zw := zip.NewWriter(w)
	// 出错时也要 Close：它会把中央目录写完，让已经流出去的部分仍是合法 zip
	// （用户至少能看到一个可打开、只是缺末尾文件的包，而不是一堆无意义的字节）。
	defer func() { _ = zw.Close() }()

	return filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir || de.IsDir() {
			return nil
		}
		info, ierr := de.Info()
		if ierr != nil {
			return ierr
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return rerr
		}
		hdr, herr := zip.FileInfoHeader(info)
		if herr != nil {
			return herr
		}
		// 必须转成 `/`：zip 规范只认正斜杠，Windows 的反斜杠解压出来是一个
		// 名字里带反斜杠的单文件，不是目录结构。
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		dw, derr := zw.CreateHeader(hdr)
		if derr != nil {
			return derr
		}
		f, oerr := os.Open(p)
		if oerr != nil {
			return oerr
		}
		defer func() { _ = f.Close() }()
		_, cerr := io.Copy(dw, f)
		return cerr
	})
}

// backupNameRe 是备份**目录名**白名单（5.12 / 5.12.1）。
//
// 删除端点接受用户输入的 name，必须校验：① 不含分隔符（否则 `../data` 能删到
// 备份目录之外）；② 只含安全字符；③ 解析后仍落在 backupDir 内。
var backupNameRe = regexp.MustCompile(`^backup-[A-Za-z0-9._-]{1,64}$`)

// DeleteBackup 删除单个备份目录。
func DeleteBackup(backupDir, name string) *apierr.Error {
	if !backupNameRe.MatchString(name) {
		return apierr.New(apierr.InvalidArgument, "备份名不合白名单")
	}
	full := filepath.Clean(filepath.Join(backupDir, name))
	prefix := filepath.Clean(backupDir) + string(os.PathSeparator)
	if !strings.HasPrefix(full, prefix) {
		return apierr.New(apierr.InvalidArgument, "备份名不合白名单")
	}
	if _, err := os.Stat(full); err != nil {
		return apierr.New(apierr.NotFound, "备份不存在")
	}
	if err := os.RemoveAll(full); err != nil {
		return apierr.New(apierr.InvalidArgument, "删除备份失败: "+err.Error())
	}
	return nil
}

// rotate 按 backup_retain_count 淘汰多余的备份（**按目录时间，不按名字解析**）。
//
// 【第 31 轮 · 修 B31-4】**失败目录不得挤掉好备份**。
//
// 旧实现把所有 `backup-*` 目录一视同仁，按 mtime 从旧到新删到只剩 `retain` 个。
// 而失败时是**故意保留**目录的（留给用户看现场，`verified=false`），于是一条
// 很容易命中的路径就会出现：磁盘快满 → 每 24 h 自动备份连续失败 N 次 →
// 攒下 N 个失败目录 → 下一次（哪怕成功了）轮换按时间删掉最旧的 N 个，
// **把仅存的好备份删了**。用户以为"我在轮换里保留了 7 份"，实际一份可恢复的
// 都没剩下 —— 这与 5.12 写明的"一次失败不得让用户失去已有的东西"直接冲突。
//
// 现在的取舍：
//
//	· 通过校验的（verified）按 `retain` 保留最新的若干份；
//	· 未通过校验的最多保留**最新 1 份**（现场可查即可），且**不占** retain 名额；
//	· 其余删除。
//
// 这条规则下"失败"永远是加法（多一个可查的现场），代价只由失败目录自己承担。
func rotate(backupDir string, retain int) error {
	if retain <= 0 {
		retain = 7
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	type cand struct {
		path     string
		mt       time.Time
		verified bool
	}
	var list []cand
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), BackupPrefix) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(backupDir, e.Name())
		m, ok := readManifest(full)
		list = append(list, cand{path: full, mt: fi.ModTime(), verified: ok && m.Verified})
	}
	// 新的在前：先满足保留名额的都是"最值得留"的那几份。
	sort.Slice(list, func(a, b int) bool { return list[a].mt.After(list[b].mt) })

	keptVerified, keptFailed := 0, 0
	for _, c := range list {
		if c.verified {
			if keptVerified < retain {
				keptVerified++
				continue
			}
		} else if keptFailed < 1 {
			keptFailed++
			continue
		}
		if err := os.RemoveAll(c.path); err != nil {
			return err
		}
	}
	return nil
}

// LastSuccessfulBackup 返回最近一次**校验通过**的备份时间（5.12 调度口径第 2 条：
// "距上次成功备份 ≥ backup_interval_hours"）。
//
// **不额外引入一个持久化字段**，而是从备份目录本身推导：manifest 里 verified=true
// 的最新一个。理由：① 轮换会删目录，若另存一个"上次成功时间"会与实际存在的备份
// 脱节（显示"刚备份过"但目录已被删）；② 用户手动删掉所有备份后，推导结果自动
// 变成"从未备份"，语义正确。目录数量是个位数，扫描代价可忽略。
func LastSuccessfulBackup(backupDir string) (time.Time, bool) {
	infos, err := ListBackups(backupDir)
	if err != nil {
		return time.Time{}, false
	}
	for _, b := range infos { // 已按名字倒序（新在前）
		if !b.Verified {
			continue
		}
		if t, err := time.Parse(time.RFC3339, b.CreatedAt); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
