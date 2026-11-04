// `notes-server restore --from <归档>`：从备份归档还原数据目录（第八十轮）。
//
// ── 为什么是 CLI 而不是一个 HTTP 端点 ──────────────────────────────────
//
// "把整个数据库换掉"这件事在服务**运行中**做是不安全的：连接池里还有活跃事务、
// WAL 与 `-shm` 正被 mmap、后台还有备份/清理任务在写。要在线上做，就得先让
// 所有写入停下、关池、替换、重开 —— 一旦中途失败，用户面对的是一个既不能读
// 也不能写的服务。
//
// 行业口径一致是**停服恢复**：Trilium 的 `--restore`、Vaultwarden 的备份文档、
// Memos 的"替换 db 文件"全是"先停服务，再换文件，再启动"。命令行子命令还有一个
// 额外好处：它不需要先登录 Web 界面 —— 而"密码忘了/库坏了打不开"恰恰是恢复
// 最常见的两个场景。
//
// ── 安全约束 ──────────────────────────────────────────────────────────
//
//  1. **先解包到临时目录并校验**（quick_check + foreign_key_check + schema 版本），
//     校验不过就什么都不动；
//  2. **原文件只改名、不删除**（`*.pre-restore-<时间戳>`），失败或反悔都可以一条
//     `mv` 换回来，命令结束时会把回滚路径打出来；
//  3. 删除 `-wal` / `-shm`：它们属于被替换的那个库，留着会让新库读到旧库的
//     未提交帧（SQLite 会把它当成自己的 WAL 重放）；
//  4. 必须显式 `--yes`：这是本项目唯一一个"不需要登录就能覆盖全部数据"的操作。
package main

import (
	"archive/zip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"notes/internal/config"
	"notes/internal/db"
)

// restoreStamp 用**本地时间**命名回滚副本：用户是在自己的机器上找回文件，
// 用他看到的时钟才对得上（备份目录名同样是本地时间，口径一致）。
func restoreStamp() string {
	return time.Now().Format("20060102-150405")
}

func restoreCommand(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	from := fs.String("from", "", "备份归档（.zip）或已解开的备份目录")
	dataDirFlag := fs.String("data-dir", "", "数据目录（覆盖配置文件与环境变量）")
	yes := fs.Bool("yes", false, "跳过确认，直接执行")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*from) == "" {
		return errors.New("用法: notes-server restore --from <备份.zip|备份目录> [--data-dir <目录>] [--yes]")
	}

	cfg, err := config.Load("", *dataDirFlag)
	if err != nil {
		return err
	}
	target := cfg.DataDir
	fmt.Printf("数据目录 DATA_DIR = %s\n", target)
	fmt.Printf("还原来源         = %s\n", *from)

	// ── ① 准备：解包到临时目录（目录来源则直接用）────────────────────
	src, cleanup, err := stageSource(*from)
	if err != nil {
		return err
	}
	defer cleanup()

	srcDB := filepath.Join(src, db.DBFileName)
	if _, err := os.Stat(srcDB); err != nil {
		return fmt.Errorf("来源里没有 %s —— 这不像一份备份归档（备份目录应含 %s + uploads/ + manifest.json）",
			db.DBFileName, db.DBFileName)
	}

	// ── ② 校验：库能不能用、版本认不认识 ────────────────────────────
	ctx := context.Background()
	if err := db.VerifyBackupCopy(ctx, srcDB); err != nil {
		return fmt.Errorf("归档校验未通过，未改动任何文件: %w", err)
	}
	gotVer, err := db.SchemaVersionOf(srcDB)
	if err != nil {
		return err
	}
	migs, err := db.LoadMigrations()
	if err != nil {
		return err
	}
	maxVer := 0
	for _, m := range migs {
		if m.Version > maxVer {
			maxVer = m.Version
		}
	}
	if gotVer > maxVer {
		return fmt.Errorf("归档的 schema 版本是 %d，本程序最高支持 %d。"+
			"这是「用旧程序打开新库」，请先升级服务端（强行还原会让服务起不来）", gotVer, maxVer)
	}
	uploadCount := countFiles(filepath.Join(src, "uploads"))
	fmt.Printf("校验通过：schema v%d（本程序支持至 v%d），附件 %d 个\n", gotVer, maxVer, uploadCount)

	// ── ③ 确认 ──────────────────────────────────────────────────────
	if !*yes {
		fmt.Printf("\n将要执行：\n"+
			"  1. 把现有 %s 改名为 %s.pre-restore-%s（**不删除**）\n"+
			"  2. 把现有 uploads/ 改名为 uploads.pre-restore-%s\n"+
			"  3. 用归档里的库与附件替换\n"+
			"  4. 删除 -wal / -shm（它们属于被替换的那个库）\n\n"+
			"请确认服务已经停止。加 --yes 才会真正执行。\n",
			db.DBFileName, db.DBFileName, restoreStamp(), restoreStamp())
		return nil
	}

	// ── ④ 停写检查：库文件被占用就拒绝（Windows 上 rename 会直接失败，
	//     但先提示一句比抛 ERROR_SHARING_VIOLATION 好读）──────────────
	if err := ensureNotInUse(target); err != nil {
		return err
	}

	// ── ⑤ 替换（全部用改名，失败可整体回滚）──────────────────────────
	stamp := restoreStamp()
	var renamed []renamedPath
	rollback := func() {
		for i := len(renamed) - 1; i >= 0; i-- {
			_ = os.Rename(renamed[i].to, renamed[i].from)
		}
	}

	curDB := filepath.Join(target, db.DBFileName)
	if _, err := os.Stat(curDB); err == nil {
		to := curDB + ".pre-restore-" + stamp
		if err := os.Rename(curDB, to); err != nil {
			return fmt.Errorf("改名现有数据库失败（服务可能仍在运行）: %w", err)
		}
		renamed = append(renamed, renamedPath{from: curDB, to: to})
	}
	curUploads := filepath.Join(target, "uploads")
	if _, err := os.Stat(curUploads); err == nil {
		to := curUploads + ".pre-restore-" + stamp
		if err := os.Rename(curUploads, to); err != nil {
			rollback()
			return fmt.Errorf("改名现有 uploads 失败: %w", err)
		}
		renamed = append(renamed, renamedPath{from: curUploads, to: to})
	}

	if err := copyFileSimple(srcDB, curDB); err != nil {
		rollback()
		return fmt.Errorf("写入数据库失败: %w", err)
	}
	if err := copyTree(filepath.Join(src, "uploads"), curUploads); err != nil {
		_ = os.Remove(curDB)
		rollback()
		return fmt.Errorf("复制附件失败: %w", err)
	}

	// 被替换的库可能留下 WAL / SHM：它们记录的是**旧库**的帧，新库再加上
	// 同名文件会被 SQLite 当作自己的 WAL 重放（轻则报错，重则写出混合内容）。
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(curDB + suffix)
	}

	fmt.Printf("\n还原完成。\n")
	for _, r := range renamed {
		fmt.Printf("  旧文件保留在：%s\n", r.to)
	}
	// 全新目录（换机器）时 renamed 为空：这时**不能**先打一句"如需回滚"
	// 再什么都不列 —— 用户会以为回滚命令打印失败了。没有旧文件可回滚是
	// 正常情况，如实说明。
	if len(renamed) == 0 {
		fmt.Printf("\n这是一次「全新数据目录」的还原，没有旧文件需要保留。\n")
	} else {
		fmt.Printf("\n如需回滚（先停服务）：\n")
		for _, r := range renamed {
			fmt.Printf("  rename \"%s\" \"%s\"\n", r.to, r.from)
		}
	}
	fmt.Printf("\n现在可以启动服务了。\n")
	return nil
}

type renamedPath struct{ from, to string }

// stageSource 把来源整理成一个"含 notes.db 的目录"。
//
// zip 里可能带一层顶级目录（本项目备份目录本身叫 `backup-<时间戳>/`），
// 所以解包后要**往下探一层**：顶端只有一个目录且它里面有 notes.db，就用它。
func stageSource(from string) (string, func(), error) {
	noop := func() {}
	fi, err := os.Stat(from)
	if err != nil {
		return "", noop, fmt.Errorf("来源不存在: %w", err)
	}
	if fi.IsDir() {
		return from, noop, nil
	}
	tmp, err := os.MkdirTemp("", "gnote-restore-")
	if err != nil {
		return "", noop, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	if err := unzipTo(from, tmp); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("解包失败: %w", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		cleanup()
		return "", noop, err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		inner := filepath.Join(tmp, entries[0].Name())
		if _, err := os.Stat(filepath.Join(inner, db.DBFileName)); err == nil {
			return inner, cleanup, nil
		}
	}
	return tmp, cleanup, nil
}

// unzipTo 解压到 dst，拒绝越出目标目录的条目（zip-slip）。
func unzipTo(src, dst string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	clean := filepath.Clean(dst) + string(os.PathSeparator)
	for _, f := range r.File {
		target := filepath.Join(dst, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), clean) &&
			filepath.Clean(target) != filepath.Clean(dst) {
			return fmt.Errorf("归档里含越界路径 %q，拒绝解包", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			_ = rc.Close()
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			_ = out.Close()
			_ = rc.Close()
			return err
		}
		_ = rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
		// 保留原始修改时间：附件按时间辨认，不该全变成"现在"。
		_ = os.Chtimes(target, f.Modified, f.Modified)
	}
	return nil
}

// ensureNotInUse 检查目标库是否被占用。
//
// 不用"尝试独占打开"（Windows 与 Unix 语义不同，且可能干扰用户正在跑的服务），
// 而是检查 `-wal` 旁是否有一个仍被 mmap 的迹象：这里退一步，只做"数据库文件
// 存在但没有写权限"这类粗检 —— 真正的占用会在 rename 时暴露，rename 失败即回滚。
// 因此本函数只负责把"数据目录不可写"这种必然失败提前说清楚。
func ensureNotInUse(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("数据目录不可用: %w", err)
	}
	probe := filepath.Join(dir, ".restore-write-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return fmt.Errorf("数据目录不可写（请检查权限，或先停止服务）: %w", err)
	}
	_ = os.Remove(probe)
	return nil
}

func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func copyFileSimple(src, dst string) error {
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

func copyTree(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		// 没有 uploads/ 是合法的：用户可能从没传过附件。
		return nil
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFileSimple(p, target)
	})
}
