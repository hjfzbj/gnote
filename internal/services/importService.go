package services

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 导入（5.11.2 / 5.11.3 / 5.11.4 / 5.11.5 / 5.11.6）。
//
// 导入是**异步任务**：状态机见 5.11.3.5，任务状态**只存内存**（不落库、不建表）。
// 后果必须写明：进程重启后内存状态全部丢失，轮询会得到 404 JOB_NOT_FOUND。

// ── 状态机（5.11.3.5）────────────────────────────────────────────────

const (
	ImportQueued    = "queued"
	ImportParsing   = "parsing"
	ImportImporting = "importing"
	ImportAssets    = "assets"
	ImportLinking   = "linking"
	ImportIndexing  = "indexing"
	ImportDone      = "done"
	ImportFailed    = "failed"
	ImportCancelled = "cancelled"
)

// importTerminal 判断状态是否终态（终态不可再取消）。
func importTerminal(s string) bool {
	return s == ImportDone || s == ImportFailed || s == ImportCancelled
}

// MaxImportFiles 单次导入的文件数上限（3.3 硬上限）。
const MaxImportFiles = 2000

// MaxImportAssets 单次导入的资源数上限（3.3 / 5.11.3.4）。
const MaxImportAssets = 2000

// ── 报告结构（5.11.3.6）──────────────────────────────────────────────

// ImportProgress 是进度表达（5.11.3.5）。
type ImportProgress struct {
	Phase   string `json:"phase"`
	Current *int   `json:"current"`
	Total   *int   `json:"total"`
	Percent *int   `json:"percent"`
}

// ImportNoteStats 是笔记维度的统计。
type ImportNoteStats struct {
	Total   int `json:"total"`
	Created int `json:"created"`
	Skipped int `json:"skipped"`
}

// ImportAssetFailure 是一个失败资源。
type ImportAssetFailure struct {
	Note   string `json:"note"`
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

// ImportAssetStats 是资源维度的统计（5.11.3.6）。
type ImportAssetStats struct {
	Total        int                  `json:"total"`
	Downloaded   int                  `json:"downloaded"`
	FromPackage  int                  `json:"fromPackage"`
	FromDataUri  int                  `json:"fromDataUri"`
	Deduped      int                  `json:"deduped"`
	KeptOriginal int                  `json:"keptOriginal"`
	Failed       []ImportAssetFailure `json:"failed"`
}

// ImportReport 是 GET /api/import/:jobId 在 done 状态下返回的完整报告。
//
// 比 5.11.3.6 的示例多两个字段，均为该节正文**要求**但示例 schema 里没列的：
//   - `warnings`：5.11.6 要求 cleanup=off 时"导入报告**必须显式警告**"；
//     5.11.3.4 要求资源超限时"在报告中提示分批"。没有承载字段就无法落地这两条。
//   - `uidConflicts`：5.11.2 要求 uid 冲突"必须在导入报告中列为 uid 冲突项"。
type ImportReport struct {
	Status       string            `json:"status"`
	Progress     ImportProgress    `json:"progress"`
	Error        string            `json:"error,omitempty"`
	Notes        *ImportNoteStats  `json:"notes"`
	Assets       *ImportAssetStats `json:"assets"`
	UIDConflicts int               `json:"uidConflicts"`
	Warnings     []string          `json:"warnings,omitempty"`
}

// ── 任务对象 ─────────────────────────────────────────────────────────

// ImportJob 是一个导入任务。
//
// 导出给 HTTP 的字段直接由 JSON tag 决定；带小写字段的均为内部状态。
type ImportJob struct {
	ID           string            `json:"id"`
	Status       string            `json:"status"`
	Progress     ImportProgress    `json:"progress"`
	Error        string            `json:"error,omitempty"`
	Notes        *ImportNoteStats  `json:"notes"`
	Assets       *ImportAssetStats `json:"assets"`
	UIDConflicts int               `json:"uidConflicts"`
	Warnings     []string          `json:"warnings,omitempty"`

	cancelFlag int32 // atomic：用户请求取消
	doneCh     chan struct{}
	seq        int64 // 创建序号：**淘汰旧任务时按它排序**，不能按 jobId 字符串排
}

var (
	importMu   sync.RWMutex
	importJobs = map[string]*ImportJob{}
	importSeq  int64
)

// importJobKeep 保留最近多少个任务（超出即淘汰，防止无界增长）。
const importJobKeep = 20

// ── 参数 ─────────────────────────────────────────────────────────────

// ImportFileRef 是一个已落盘的上传文件。
type ImportFileRef struct {
	Name    string    // 原始文件名
	Path    string    // 临时目录内的落盘路径
	ModTime time.Time // 文件 mtime，散装 .md 的 created_at 最佳猜测（5.11.2）
}

// ImportParams 是一次导入的全部输入。
type ImportParams struct {
	DataDir     string
	AssetPolicy string // import / local / keep
	Cleanup     bool   // 5.11.6 的第三方语法转换开关
	TempDir     string // 本次导入的临时目录（上传物与下载物都在此）
	Files       []ImportFileRef
}

// ParseAssetPolicy 解析 assetPolicy（5.11.3）。空串按 import 处理。
func ParseAssetPolicy(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "import":
		return "import", nil
	case "local":
		return "local", nil
	case "keep":
		return "keep", nil
	}
	return "", apierr.New(apierr.InvalidArgument, "assetPolicy 只能是 import / local / keep")
}

// ParseCleanup 解析 cleanup（5.11.6）。空串按 on 处理。
func ParseCleanup(raw string) (bool, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, apierr.New(apierr.InvalidArgument, "cleanup 只能是 on / off")
}

// ── 启动与查询 ───────────────────────────────────────────────────────

// StartImport 触发一次导入，返回 jobId。
//
// 导入在**后台**跑：2,000 篇 + 2,000 个资源的导入可能持续数十秒，
// 同步返回会让请求挂住并被代理超时切断。
func StartImport(ctx context.Context, d *sql.DB, p ImportParams) string {
	importMu.Lock()
	importSeq++
	id := fmt.Sprintf("imp-%d-%d", importSeq, time.Now().Unix())
	j := &ImportJob{
		ID:       id,
		Status:   ImportQueued,
		Progress: ImportProgress{Phase: ImportQueued},
		doneCh:   make(chan struct{}),
		seq:      importSeq,
	}
	importJobs[id] = j
	trimImportJobs()
	importMu.Unlock()

	go func() {
		// 用 Background：导入不属于任何一个 HTTP 请求，请求被取消不应让它半途而废。
		j.run(context.Background(), d, p)
	}()
	return id
}

// trimImportJobs 丢弃旧任务，只保留最近 importJobKeep 个（调用方持写锁）。
func trimImportJobs() {
	if len(importJobs) <= importJobKeep {
		return
	}
	keys := make([]string, 0, len(importJobs))
	for k := range importJobs {
		keys = append(keys, k)
	}
	// **必须按创建序号（数值）排序，不能按 jobId 字符串排序**：
	// jobId 形如 `imp-<seq>-<unix>`，字符串序下 "imp-10-…" 排在 "imp-9-…" 前面，
	// 一旦 seq 越过 9，淘汰的就是**较新**的任务 —— 正在跑的那个可能被直接踢出表，
	// 前端轮询立刻得到 404 JOB_NOT_FOUND，表现为"导入任务凭空消失"。
	sort.Slice(keys, func(i, j int) bool {
		return importJobs[keys[i]].seq < importJobs[keys[j]].seq
	})
	for _, k := range keys[:len(keys)-importJobKeep] {
		delete(importJobs, k)
	}
}

// GetImportJob 查一个导入任务。不存在 → 404 JOB_NOT_FOUND。
//
// 返回**副本**：直接把内部对象交给 HTTP 层会让并发的后台 goroutine 改写它时
// 产生数据竞争（`-race` 下必挂）。
func GetImportJob(id string) (*ImportJob, *apierr.Error) {
	importMu.RLock()
	j, ok := importJobs[id]
	importMu.RUnlock()
	if !ok {
		return nil, apierr.New(apierr.JobNotFound, "导入任务不存在（可能服务已重启）")
	}
	cp := *j
	cp.Warnings = append([]string(nil), j.Warnings...)
	if j.Assets != nil {
		a := *j.Assets
		a.Failed = append([]ImportAssetFailure(nil), j.Assets.Failed...)
		cp.Assets = &a
	}
	if j.Notes != nil {
		n := *j.Notes
		cp.Notes = &n
	}
	cp.doneCh = nil
	return &cp, nil
}

// RequestCancel 请求取消（DELETE /api/import/:jobId）。
//
// 仅**非终态**可调；已终态返回 409（6.5 明文规定）。
// 204 **只表示取消请求已被接受**，不代表任务已终止 —— indexing 阶段不立即中断。
func RequestCancel(id string) *apierr.Error {
	importMu.RLock()
	j, ok := importJobs[id]
	importMu.RUnlock()
	if !ok {
		return apierr.New(apierr.JobNotFound, "导入任务不存在（可能服务已重启）")
	}
	importMu.RLock()
	terminal := importTerminal(j.Status)
	importMu.RUnlock()
	if terminal {
		return apierr.New(apierr.JobNotCancellable, "任务已结束，无法取消")
	}
	atomic.StoreInt32(&j.cancelFlag, 1)
	return nil
}

// ── 任务主流程 ───────────────────────────────────────────────────────

func (j *ImportJob) setStatus(s string) {
	importMu.Lock()
	j.Status = s
	j.Progress.Phase = s
	importMu.Unlock()
}

func (j *ImportJob) setProgress(cur, total int) {
	importMu.Lock()
	j.Progress.Current = &cur
	if total > 0 {
		j.Progress.Total = &total
		p := cur * 100 / total
		j.Progress.Percent = &p
	} else {
		j.Progress.Total = nil
		j.Progress.Percent = nil
	}
	importMu.Unlock()
}

// setIndeterminate 把进度置为不确定（parsing / indexing 阶段）。
func (j *ImportJob) setIndeterminate() {
	importMu.Lock()
	j.Progress.Current = nil
	j.Progress.Total = nil
	j.Progress.Percent = nil
	importMu.Unlock()
}

func (j *ImportJob) cancelled() bool {
	return atomic.LoadInt32(&j.cancelFlag) == 1
}

// run 是任务的全部生命周期。
func (j *ImportJob) run(ctx context.Context, d *sql.DB, p ImportParams) {
	defer close(j.doneCh)
	// 临时目录必须清理：上传的 ZIP 与下载的资源都在这里，
	// 泄漏会让 DATA_DIR 随每次导入增长。
	defer func() { _ = os.RemoveAll(p.TempDir) }()

	// 5.11.5：导入期**切 fts_enabled 开关**（禁止 DROP TRIGGER）。
	// 关掉后逐行同步停止，索引只在最后的 indexing 阶段全量 rebuild 一次。
	//
	// ftsOff 必须在**任何出口**都恢复，否则库会永久停在"不再维护 FTS"的状态 ——
	// 后续所有新建笔记都搜不到，且这个故障没有任何表面征兆。
	ftsOff := false
	if err := db.SetFTSEnabled(ctx, d, false); err == nil {
		ftsOff = true
	}
	finish := func(status, errMsg string) {
		if ftsOff {
			j.setStatus(ImportIndexing)
			j.setIndeterminate()
			// rebuild 无法安全中断：取消请求在 indexing 阶段到达时不立即停止，
			// 而是跑完 rebuild 再转入 cancelled（5.11.3.5）。
			_ = db.RebuildFTS(ctx, d)
			_ = db.SetFTSEnabled(ctx, d, true)
			ftsOff = false
		}
		// 5.11 验收 C②：导入完成后重建内存倒排表。
		_ = RebuildMentionIndex(ctx, d)
		ClearGraphCache()
		importMu.Lock()
		j.Status = status
		j.Error = errMsg
		j.Progress.Phase = status
		j.Progress.Current = nil
		j.Progress.Total = nil
		j.Progress.Percent = nil
		importMu.Unlock()
	}

	j.setStatus(ImportParsing)
	j.setIndeterminate()

	src, err := loadImportSource(p)
	if err != nil {
		finish(ImportFailed, err.Error())
		return
	}
	defer src.Close()

	if len(src.notes) > MaxImportFiles {
		finish(ImportFailed, fmt.Sprintf("单次导入不得超过 %d 个文件，请分批导入", MaxImportFiles))
		return
	}

	// uid 分配：包内 uid 优先，散装则新生成。必须在 wiki 转换**之前**定下来
	// —— 5.11.6 要求 [[标题]] 命中时直接写成 /note/<uid>，转换期就要知道 uid。
	uidByTitle := map[string]string{}
	conflicts := 0
	for _, n := range src.notes {
		if n.srcUID != "" {
			var cnt int
			if err := d.QueryRowContext(ctx,
				`SELECT count(*) FROM notes WHERE uid = ?`, n.srcUID).Scan(&cnt); err == nil && cnt > 0 {
				// 该 uid 已被本地占用 → 生成新 uid 并记录映射（5.11.2 第 2 步）
				nu, err := NewUID()
				if err != nil {
					finish(ImportFailed, "生成 uid 失败")
					return
				}
				n.uidMap[n.srcUID] = nu
				n.uid = nu
				conflicts++
			} else {
				n.uid = n.srcUID
			}
		} else {
			nu, err := NewUID()
			if err != nil {
				finish(ImportFailed, "生成 uid 失败")
				return
			}
			n.uid = nu
		}
		uidByTitle[n.title] = n.uid
		for _, a := range n.aliases {
			if a != "" {
				uidByTitle[a] = n.uid
			}
		}
	}
	j.UIDConflicts = conflicts

	// 转换：wiki 链接 → /note/<uid>；行内 #tag 提取并移除（5.11.6）
	wikiUsed := 0
	for _, n := range src.notes {
		body := n.body
		if !p.Cleanup {
			wikiUsed += countWikiSyntax(body)
			continue
		}
		{
			var used int
			body, used = convertWiki(body, uidByTitle, true)
			wikiUsed += used
			var inline []string
			body, inline = extractInlineTags(body)
			n.tags = append(n.tags, inline...)
		}
		n.body = body
	}
	if !p.Cleanup && wikiUsed > 0 {
		j.warn(fmt.Sprintf(
			"cleanup=off：保留了 %d 处非 GFM 语法，部分功能（链接跳转、标签筛选、提及识别）可能不生效",
			wikiUsed))
	}

	// ── 第一趟：创建笔记 / 文件夹 / 标签（5.11.2 第 2 步）─────────────
	j.setStatus(ImportImporting)
	created := 0
	imported := []*pendingNote{}
	for i, n := range src.notes {
		if j.cancelled() {
			break
		}
		j.setProgress(i+1, len(src.notes))
		ok, err := createImportedNote(ctx, d, n, p.DataDir)
		if err != nil {
			j.warn(fmt.Sprintf("%s 导入失败：%v", n.path, err))
			continue
		}
		if !ok {
			continue
		}
		created++
		imported = append(imported, n)
	}
	j.Notes = &ImportNoteStats{Total: len(src.notes), Created: created,
		Skipped: len(src.notes) - created}

	if j.cancelled() {
		finish(ImportCancelled, "")
		return
	}

	// ── 包内 attachments（5.11.2 第 2 步 / 5.11.3.3）──────────────────
	assetStats := &ImportAssetStats{Failed: []ImportAssetFailure{}}
	uidMap := map[string]string{} // 老 uid → 新 uid（笔记 + 附件共用一套映射表）
	for _, n := range src.notes {
		for k, v := range n.uidMap {
			uidMap[k] = v
		}
	}
	for _, am := range src.attachments {
		if j.cancelled() {
			break
		}
		noteUID, ok := resolveMapped(uidMap, am.NoteUID)
		if !ok {
			continue
		}
		rc, size, err := src.Open(am.File)
		if err != nil {
			assetStats.Failed = append(assetStats.Failed, ImportAssetFailure{
				Note: am.File, URL: am.File, Reason: "包内未找到"})
			assetStats.KeptOriginal++
			continue
		}
		a, err := saveImportAsset(ctx, d, p.DataDir, p.TempDir, rc, size, am.Filename, noteUID, am.UID)
		_ = rc.Close()
		if err != nil {
			assetStats.Failed = append(assetStats.Failed, ImportAssetFailure{
				Note: am.File, URL: am.File, Reason: err.Error()})
			assetStats.KeptOriginal++
			continue
		}
		uidMap[am.UID] = a.UID
		assetStats.FromPackage++
	}

	// ── 第二趟：正文资源（5.11.3）─────────────────────────────────────
	j.setStatus(ImportAssets)
	res := collectResources(imported, src)
	assetStats.Total = len(res)
	if len(res) > MaxImportAssets {
		// 先导入笔记正文（已完成），资源保留原链接并提示分批（5.11.3.4）
		j.warn(fmt.Sprintf("资源数 %d 超过单次上限 %d，本次未导入任何资源，请分批导入",
			len(res), MaxImportAssets))
		assetStats.KeptOriginal += len(res)
		res = nil
	}
	if p.AssetPolicy == "keep" && len(res) > 0 {
		assetStats.KeptOriginal += len(res)
		res = nil
	}

	if len(res) > 0 {
		// 外链与 data URI：并发下载（含 SSRF 防护）
		var remote []string
		for _, r := range res {
			if r.kind == resHTTP || r.kind == resData {
				remote = append(remote, r.url)
			}
		}
		got := downloadAll(ctx, p.TempDir, remote)

		byNote := map[*pendingNote][]resource{}
		for _, r := range res {
			byNote[r.note] = append(byNote[r.note], r)
		}
		done := 0
		for n, list := range byNote {
			if j.cancelled() {
				break
			}
			done++
			j.setProgress(done, len(byNote))
			rewriteNoteAssets(ctx, d, p, n, list, src, got, assetStats, uidMap)
		}
	}

	// ── 第三趟：笔记链接重写 + 索引重建（5.11.4 / 5.11.5）──────────────
	j.setStatus(ImportLinking)
	for i, n := range imported {
		if j.cancelled() {
			break
		}
		j.setProgress(i+1, len(imported))
		if err := rewriteNoteLinks(ctx, d, n, uidMap); err != nil {
			j.warn(fmt.Sprintf("%s 链接重建失败：%v", n.path, err))
		}
	}
	j.Assets = assetStats
	finish(ImportDone, "")
}

// warn 追加一条报告告警（并发安全）。
func (j *ImportJob) warn(s string) {
	importMu.Lock()
	j.Warnings = append(j.Warnings, s)
	importMu.Unlock()
}

// resolveMapped 按映射表解析最终 uid。
func resolveMapped(m map[string]string, uid string) (string, bool) {
	if uid == "" {
		return "", false
	}
	if v, ok := m[uid]; ok {
		return v, true
	}
	return uid, true
}

// ── 来源解析 ─────────────────────────────────────────────────────────

// pendingNote 是一篇待导入的笔记。
type pendingNote struct {
	srcUID   string            // 包内记录的原始 uid（散装为空）
	uid      string            // 最终落库 uid
	uidMap   map[string]string // 老 uid → 新 uid（uid 冲突时才有内容）
	path     string            // 包内路径 / 原始文件名，用于报告与相对路径基准
	title    string
	body     string
	folder   string
	tags     []string
	aliases  []string
	meta     map[string]interface{}
	created  string
	updated  string
	isPinned bool
	isFav    bool
	isArch   bool
	noteID   int64
}

// importSource 是解析后的导入源。
type importSource struct {
	notes       []*pendingNote
	attachments []ExportAttachMeta
	zr          *zip.Reader
	zf          *os.File
}

// safeZipName 校验导入包内条目名的合法性（5.11.3.3 + 第 10 章「路径穿越」）。
//
// 口径与 `importAssets.resolveRelative` 完全一致：**判定「规范化后是否越出包根」，
// 而不是禁止 `..` 这个字符序列**。后者会把 `notes/a.md` 里合法上跳的
// `../attachments/x.png` 一并拒掉 —— 而 5.11.1 的 portable 模式正是把附件链接
// 写成 `../attachments/<uid>.<ext>`，按字面拒绝会让**本系统自己导出的包回不了导**
// （图片全部退化成"包内未找到"）。判定"是否越出"而非"是否含 `..`"也是 OWASP
// 路径穿越防护的通行做法：后者既误伤合法相对路径，也挡不住符号链接等其它逃逸手段。
//
// 拒绝三类：空名、绝对路径（`/` 开头或含 Windows 盘符）、规范化后仍以 `..` 开头的逃逸名。
func safeZipName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", errors.New("空条目名")
	}
	// ZIP 规范规定条目名用 `/`；Windows 产出的包可能带 `\`，先归一化。
	if strings.Contains(n, "\\") {
		n = strings.ReplaceAll(n, "\\", "/")
	}
	if strings.HasPrefix(n, "/") {
		return "", errors.New("条目名不允许越出包内目录")
	}
	// Windows 盘符（`C:/` 或 `C:`）：path.Clean 认不出它是绝对路径。
	if len(n) >= 2 && n[1] == ':' {
		return "", errors.New("条目名不允许越出包内目录")
	}
	clean := path.Clean(n)
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "/" {
		return "", errors.New("条目名不允许越出包内目录")
	}
	return clean, nil
}

func (s *importSource) Open(name string) (io.ReadCloser, int64, error) {
	if s.zr == nil {
		return nil, 0, fmt.Errorf("不是 ZIP 包")
	}
	// 5.11.3.3：先规范化再匹配。非法名一律拒绝，绝不让未校验的名字进到 f.Open()。
	want, err := safeZipName(name)
	if err != nil {
		return nil, 0, err
	}
	for _, f := range s.zr.File {
		got, err := safeZipName(f.Name)
		if err != nil {
			continue // 跳过包内的非法条目
		}
		if got == want {
			rc, err := f.Open()
			return rc, int64(f.UncompressedSize64), err
		}
	}
	return nil, 0, fmt.Errorf("包内未找到")
}

func (s *importSource) Close() {
	if s.zf != nil {
		_ = s.zf.Close()
	}
}

// Has 判断包内是否存在某条目。
func (s *importSource) Has(name string) bool {
	if s.zr == nil {
		return false
	}
	for _, f := range s.zr.File {
		if f.Name == name {
			return true
		}
	}
	return false
}

var mdHeadingRe = regexp.MustCompile(`(?m)^#\s+(.+?)\s*$`)

// loadImportSource 解析上传物：ZIP 或散装 .md。
func loadImportSource(p ImportParams) (*importSource, error) {
	src := &importSource{}
	// ZIP 判定：恰好一个 .zip 结尾的文件。
	var zf *ImportFileRef
	var loose []ImportFileRef
	for i := range p.Files {
		if strings.EqualFold(filepath.Ext(p.Files[i].Name), ".zip") {
			if zf == nil {
				f := p.Files[i]
				zf = &f
				continue
			}
		}
		loose = append(loose, p.Files[i])
	}
	if zf != nil {
		f, err := os.Open(zf.Path)
		if err != nil {
			return nil, fmt.Errorf("打开导入包失败")
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("读取导入包失败")
		}
		zr, err := zip.NewReader(f, st.Size())
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("导入包不是合法的 ZIP")
		}
		src.zr, src.zf = zr, f

		var meta *ExportMeta
		if mrc, _, err := src.Open("metadata.json"); err == nil {
			raw, rerr := io.ReadAll(mrc)
			_ = mrc.Close()
			if rerr == nil {
				var m ExportMeta
				if json.Unmarshal(raw, &m) == nil {
					meta = &m
					src.attachments = m.Attachments
				}
			}
		}
		metaByUID := map[string]ExportNoteMeta{}
		if meta != nil {
			for _, nm := range meta.Notes {
				metaByUID[nm.UID] = nm
			}
		}
		names := []string{}
		for _, e := range zr.File {
			if e.FileInfo().IsDir() {
				continue
			}
			// 5.11.3.3：条目名先过安全校验，非法条目（绝对路径 / 逃逸出包根）直接跳过，
			// 不进入待导入清单。
			nm, err := safeZipName(e.Name)
			if err != nil {
				continue
			}
			if !strings.EqualFold(filepath.Ext(nm), ".md") {
				continue
			}
			names = append(names, nm)
		}
		sort.Strings(names)
		for _, name := range names {
			pn, err := buildPendingFromZip(zr, name, metaByUID)
			if err != nil {
				continue
			}
			src.notes = append(src.notes, pn)
		}
		return src, nil
	}

	// 散装 .md
	for _, f := range loose {
		if !strings.EqualFold(filepath.Ext(f.Name), ".md") {
			continue
		}
		raw, err := os.ReadFile(f.Path)
		if err != nil {
			continue
		}
		pn := buildPendingLoose(f.Name, string(raw), f.ModTime)
		src.notes = append(src.notes, pn)
	}
	if len(src.notes) == 0 {
		return nil, apierr.New(apierr.InvalidArgument, "没有找到可导入的 .md 文件")
	}
	return src, nil
}

func buildPendingFromZip(zr *zip.Reader, name string, metaByUID map[string]ExportNoteMeta) (*pendingNote, error) {
	var e *zip.File
	for _, f := range zr.File {
		if f.Name == name {
			e = f
			break
		}
	}
	if e == nil {
		return nil, fmt.Errorf("包内未找到")
	}
	rc, err := e.Open()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	// 包内 uid = notes/<uid>.md 的文件名主干
	base := strings.TrimSuffix(path.Base(name), ".md")
	n := &pendingNote{path: name, uidMap: map[string]string{}, meta: map[string]interface{}{}}
	body := string(raw)
	fm, rest := splitFrontmatter(body)
	if fm != nil {
		n.title = fm.Title
		n.aliases = append(n.aliases, fm.Aliases...)
		n.tags = append(n.tags, fm.Tags...)
		if fm.Icon != "" {
			n.meta["icon"] = fm.Icon
		}
		if len(fm.Custom) > 0 {
			n.meta["custom"] = fm.Custom
		}
		body = rest
	}
	n.body = body
	if m, ok := metaByUID[base]; ok {
		n.srcUID = base
		if n.title == "" {
			n.title = m.Title
		}
		n.folder = m.Folder
		n.tags = append(n.tags, m.Tags...)
		n.isPinned, n.isFav, n.isArch = m.IsPinned, m.IsFavorite, m.IsArchived
		n.created, n.updated = m.CreatedAt, m.UpdatedAt
		var mm map[string]interface{}
		if len(m.Metadata) > 0 && json.Unmarshal(m.Metadata, &mm) == nil {
			for k, v := range mm {
				n.meta[k] = v
			}
			if al, ok := mm["aliases"]; ok {
				if arr, ok := al.([]interface{}); ok {
					for _, a := range arr {
						if s, ok := a.(string); ok && s != "" {
							n.aliases = append(n.aliases, s)
						}
					}
				}
			}
		}
	}
	n.aliases = dedupStrings(n.aliases)
	n.tags = dedupStrings(n.tags)
	if n.title == "" {
		n.title = titleFromBody(n.body)
	}
	if n.title == "" {
		n.title = strings.TrimSuffix(path.Base(name), ".md")
	}
	if n.created == "" {
		n.created = e.Modified.UTC().Format("2006-01-02T15:04:05Z")
	}
	if n.updated == "" {
		n.updated = n.created
	}
	return n, nil
}

func buildPendingLoose(name, body string, mtime time.Time) *pendingNote {
	n := &pendingNote{path: name, uidMap: map[string]string{}, meta: map[string]interface{}{}}
	fm, rest := splitFrontmatter(body)
	if fm != nil {
		n.title = fm.Title
		n.aliases = append(n.aliases, fm.Aliases...)
		n.tags = append(n.tags, fm.Tags...)
		if fm.Icon != "" {
			n.meta["icon"] = fm.Icon
		}
		if len(fm.Custom) > 0 {
			n.meta["custom"] = fm.Custom
		}
		body = rest
	}
	n.body = body
	n.aliases = dedupStrings(n.aliases)
	n.tags = dedupStrings(n.tags)
	if n.title == "" {
		n.title = titleFromBody(n.body)
	}
	if n.title == "" {
		n.title = strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	}
	if n.title == "" {
		n.title = "未命名"
	}
	// 散装无 metadata：用文件 mtime 作为 created_at 的最佳猜测（5.11.2）
	if mtime.IsZero() {
		mtime = time.Now()
	}
	n.created = mtime.UTC().Format("2006-01-02T15:04:05Z")
	n.updated = n.created
	return n
}

// titleFromBody 取正文首行 `# 标题`。
//
// **保留在 content 中**：正文本身就该有这个标题行（用户写的时候就有），
// 抽出来只是填 notes.title 字段，删掉它反而破坏正文。
func titleFromBody(body string) string {
	m := mdHeadingRe.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// ── 第一趟：建笔记 ───────────────────────────────────────────────────

// createImportedNote 创建一篇导入笔记（含文件夹与标签的复用/新建）。
func createImportedNote(ctx context.Context, d *sql.DB, n *pendingNote, dataDir string) (bool, error) {
	if n.uid == "" {
		return false, fmt.Errorf("uid 为空")
	}
	now := NowISO()
	if n.created == "" {
		n.created = now
	}
	if n.updated == "" {
		n.updated = n.created
	}
	metaJSON, err := json.Marshal(n.meta)
	if err != nil || string(metaJSON) == "null" {
		metaJSON = []byte(`{}`)
	}
	var ok bool
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		fid, err := ensureFolderPath(ctx, conn, n.folder, now)
		if err != nil {
			return err
		}
		// 显式转 interface{}：typed nil 指针交给 driver 虽也能被转成 NULL，
		// 但依赖驱动内部行为，写出来更明确。
		var folderID interface{}
		if fid != nil {
			folderID = *fid
		}
		// 【第三十九轮】手动排序：导入的笔记同样落全局序末尾（max + 1000）。
		// 逐篇取 max（idx_notes_position，O(log n)）：一批共用同一个 base 会
		// 让整批同 position，虽仍按 id 有序，但后面的手动排序视图里它们会
		// 挤成看不见间隔的一团，第一拖动就触发全批重排。
		pos, err := nextPosition(ctx, conn)
		if err != nil {
			return err
		}
		res, err := conn.ExecContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
			                   is_pinned, is_favorite, is_archived, position,
			                   word_count, created_at, updated_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.uid, n.title, n.body, strings.Join(n.aliases, " "), string(metaJSON),
			folderID, boolInt(n.isPinned), boolInt(n.isFav), boolInt(n.isArch),
			pos, codePoints(n.body), n.created, n.updated)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				// uid 撞车（并发导入同一包）→ 换一个新 uid 而不是整包失败
				nu, uerr := NewUID()
				if uerr != nil {
					return uerr
				}
				if n.srcUID != "" {
					n.uidMap[n.srcUID] = nu
				}
				n.uid = nu
				// 重取一次位置：上一条 INSERT 失败未占位，但取新值更直白。
				if pos, err = nextPosition(ctx, conn); err != nil {
					return err
				}
				res, err = conn.ExecContext(ctx,
					`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
					                   is_pinned, is_favorite, is_archived, position,
					                   word_count, created_at, updated_at)
					 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					n.uid, n.title, n.body, strings.Join(n.aliases, " "), string(metaJSON),
					folderID, boolInt(n.isPinned), boolInt(n.isFav), boolInt(n.isArch),
					pos, codePoints(n.body), n.created, n.updated)
				if err != nil {
					return err
				}
			} else {
				return err
			}
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		n.noteID = id
		for _, t := range n.tags {
			tid, err := ensureTag(ctx, conn, t, now)
			if err != nil {
				continue
			}
			if _, err := conn.ExecContext(ctx,
				`INSERT OR IGNORE INTO note_tags(note_id, tag_id) VALUES(?, ?)`, id, tid); err != nil {
				return err
			}
		}
		ok = true
		return nil
	})
	return ok, err
}

// ensureFolderPath 按完整路径逐级查找或创建文件夹（5.11.2）。
//
// **同级同名直接复用**（不新建）：个人场景下一个名字就是一个文件夹，
// 新建会产生两个"工作"。folders 表仍只有 parent_id 自引用，路径只在导入期由切分重建。
func ensureFolderPath(ctx context.Context, conn *sql.Conn, folder, now string) (*int64, error) {
	folder = strings.Trim(strings.ReplaceAll(folder, "\\", "/"), "/")
	if folder == "" {
		return nil, nil
	}
	var parentID *int64
	for _, seg := range strings.Split(folder, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		var id int64
		if parentID == nil {
			err := conn.QueryRowContext(ctx,
				`SELECT id FROM folders WHERE name = ? AND parent_id IS NULL`, seg).Scan(&id)
			if err == sql.ErrNoRows {
				r, err := conn.ExecContext(ctx,
					`INSERT INTO folders(name, parent_id, is_system, sort_order, created_at)
					 VALUES(?, NULL, 0, 0, ?)`, seg, now)
				if err != nil {
					return nil, err
				}
				id, err = r.LastInsertId()
				if err != nil {
					return nil, err
				}
			} else if err != nil {
				return nil, err
			}
		} else {
			err := conn.QueryRowContext(ctx,
				`SELECT id FROM folders WHERE name = ? AND parent_id = ?`, seg, *parentID).Scan(&id)
			if err == sql.ErrNoRows {
				r, err := conn.ExecContext(ctx,
					`INSERT INTO folders(name, parent_id, is_system, sort_order, created_at)
					 VALUES(?, ?, 0, 0, ?)`, seg, *parentID, now)
				if err != nil {
					return nil, err
				}
				id, err = r.LastInsertId()
				if err != nil {
					return nil, err
				}
			} else if err != nil {
				return nil, err
			}
		}
		pid := id
		parentID = &pid
	}
	return parentID, nil
}

func ensureTag(ctx context.Context, conn *sql.Conn, name, now string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("空标签名")
	}
	var id int64
	err := conn.QueryRowContext(ctx, `SELECT id FROM tags WHERE name = ?`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	r, err := conn.ExecContext(ctx,
		`INSERT INTO tags(name, color, created_at) VALUES(?, NULL, ?)`, name, now)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ── 资源（第二趟）────────────────────────────────────────────────────

type resKind int

const (
	resHTTP resKind = iota
	resData
	resRelative
	resInternal
	resAbsolute
	resOther
)

// resource 是正文里扫到的一个资源引用。
type resource struct {
	note     *pendingNote
	url      string
	kind     resKind
	urlStart int
	urlEnd   int
}

// mdURL 是正文中一个 Markdown 链接的 URL 段位置。
type mdURL struct {
	start, end int
	url        string
}

// scanMarkdownURLs 扫描正文里的 Markdown 链接 URL 段（**先剔除代码**）。
//
// 只返回 URL 段的偏移：改写只替换 URL，语法形态（![]()、title）一律不动（5.11.3）。
func scanMarkdownURLs(content string) []mdURL {
	scan := stripCode(content)
	var out []mdURL
	for i := 0; i < len(scan)-1; i++ {
		if scan[i] != ']' || scan[i+1] != '(' {
			continue
		}
		j := i + 2
		for j < len(scan) && (scan[j] == ' ' || scan[j] == '\t') {
			j++
		}
		start := j
		if j < len(scan) && scan[j] == '<' {
			j++
			start = j
			for j < len(scan) && scan[j] != '>' {
				j++
			}
			out = append(out, mdURL{start, j, scan[start:j]})
			i = j
			continue
		}
		for j < len(scan) && scan[j] != ')' && scan[j] != ' ' && scan[j] != '\t' &&
			scan[j] != '\n' && scan[j] != '\r' {
			j++
		}
		if j == start {
			continue
		}
		out = append(out, mdURL{start, j, scan[start:j]})
		i = j
	}
	return out
}

var winAbsRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// classifyURL 判定资源来源形态（5.11.3 分类表）。
func classifyURL(u string) resKind {
	if u == "" || strings.HasPrefix(u, "#") {
		return resOther
	}
	if strings.HasPrefix(u, "data:") {
		return resData
	}
	if strings.HasPrefix(u, "/api/attachments/") {
		return resInternal
	}
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return resHTTP
	}
	if strings.HasPrefix(u, "file://") || winAbsRe.MatchString(u) {
		return resAbsolute
	}
	if strings.HasPrefix(u, "/") || strings.HasPrefix(u, "\\") {
		return resAbsolute
	}
	if strings.Contains(u, "://") {
		return resOther // ftp:// mailto: 等，不处理
	}
	return resRelative
}

// collectResources 扫描全部导入笔记的正文，收集待处理资源。
func collectResources(notes []*pendingNote, src *importSource) []resource {
	var out []resource
	for _, n := range notes {
		for _, u := range scanMarkdownURLs(n.body) {
			k := classifyURL(u.url)
			if k == resOther || k == resInternal {
				continue
			}
			out = append(out, resource{note: n, url: u.url, kind: k,
				urlStart: u.start, urlEnd: u.end})
		}
	}
	return out
}

// saveImportAsset 把一个已就绪的字节流落盘为附件。
//
// 复用 Upload：sha256 去重、磁盘预检、魔数白名单、临时文件清理全都在它里面，
// 另写一份必然与它漂移。
func saveImportAsset(ctx context.Context, d *sql.DB, dataDir, tmpDir string,
	rc io.Reader, size int64, filename, noteUID, wantedUID string) (*Attachment, error) {
	return Upload(ctx, d, UploadParams{
		DataDir:   dataDir,
		NoteUID:   noteUID,
		Filename:  filename,
		Src:       rc,
		SizeHint:  size,
		Now:       NowISO(),
		WantedUID: wantedUID,
	})
}

// rewriteNoteAssets 处理一篇笔记的全部资源并回写正文。
func rewriteNoteAssets(ctx context.Context, d *sql.DB, p ImportParams, n *pendingNote,
	list []resource, src *importSource, got map[string]assetResult,
	st *ImportAssetStats, uidMap map[string]string) {
	// 去重：同一 URL 在一篇里出现多次只处理一次，但正文里全部替换。
	type repl struct {
		start, end int
		newURL     string
	}
	var reps []repl
	seen := map[string]assetResult{}
	failed := map[string]string{}
	// 下载物的临时文件必须等**整篇笔记处理完**再删：同一个 URL 在正文里出现多次时，
	// 第二次还要再开一次（每处引用各自建行是 5.11.3.3 的要求）。
	// 边处理边删会让第二处引用静默退化成"保留原外链"。
	var tmpPaths []string
	defer func() {
		for _, tp := range tmpPaths {
			_ = os.Remove(tp)
		}
	}()

	for _, r := range list {
		switch r.kind {
		case resAbsolute:
			// 浏览器不可读：保留原链接并记入报告（5.11.3.6）
			st.KeptOriginal++
			failed[r.url] = "本地绝对路径，无法导入"
			continue
		case resRelative:
			if p.AssetPolicy == "keep" {
				st.KeptOriginal++
				continue
			}
			base := path.Dir(n.path)
			rel, err := resolveRelative(base, r.url)
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = err.Error()
				continue
			}
			rc, size, err := src.Open(rel)
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = "包内未找到"
				continue
			}
			a, err := saveImportAsset(ctx, d, p.DataDir, p.TempDir, rc, size,
				baseName(rel), n.uid, "")
			_ = rc.Close()
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = err.Error()
				continue
			}
			st.FromPackage++
			reps = append(reps, repl{r.urlStart, r.urlEnd, "/api/attachments/" + a.UID + "/content"})
			continue
		case resHTTP:
			if p.AssetPolicy != "import" {
				st.KeptOriginal++
				failed[r.url] = "assetPolicy=" + p.AssetPolicy + "，外链保持不动"
				continue
			}
			res := got[r.url]
			if res.Err != nil {
				st.KeptOriginal++
				failed[r.url] = res.Err.Error()
				continue
			}
			ar, ok := seen[r.url]
			if !ok {
				tmpPaths = append(tmpPaths, res.Path)
				f, err := os.Open(res.Path)
				if err != nil {
					st.KeptOriginal++
					failed[r.url] = "读取下载物失败"
					continue
				}
				a, err := saveImportAsset(ctx, d, p.DataDir, p.TempDir, f, res.Size,
					baseName(r.url), n.uid, "")
				_ = f.Close()
				if err != nil {
					st.KeptOriginal++
					failed[r.url] = err.Error()
					continue
				}
				st.Downloaded++
				ar = assetResult{Path: a.UID}
				seen[r.url] = ar
			} else {
				// 同一 URL 第二次出现：新建行（5.11.3.3 的去重准确含义），
				// 但物理文件共用，计一次 deduped。
				f, err := os.Open(res.Path)
				if err == nil {
					if a, err := saveImportAsset(ctx, d, p.DataDir, p.TempDir, f, res.Size,
						baseName(r.url), n.uid, ""); err == nil {
						ar = assetResult{Path: a.UID}
						st.Deduped++
					}
					_ = f.Close()
				}
			}
			if ar.Path != "" {
				reps = append(reps, repl{r.urlStart, r.urlEnd, "/api/attachments/" + ar.Path + "/content"})
			}
			continue
		case resData:
			if p.AssetPolicy == "keep" {
				st.KeptOriginal++
				continue
			}
			res := got[r.url]
			if res.Err != nil {
				st.KeptOriginal++
				failed[r.url] = res.Err.Error()
				continue
			}
			tmpPaths = append(tmpPaths, res.Path)
			f, err := os.Open(res.Path)
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = "读取解码结果失败"
				continue
			}
			a, err := saveImportAsset(ctx, d, p.DataDir, p.TempDir, f, res.Size,
				"data-uri.bin", n.uid, "")
			_ = f.Close()
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = err.Error()
				continue
			}
			st.FromDataUri++
			reps = append(reps, repl{r.urlStart, r.urlEnd, "/api/attachments/" + a.UID + "/content"})
			continue
		}
	}

	for u, reason := range failed {
		st.Failed = append(st.Failed, ImportAssetFailure{
			Note: n.path, URL: truncateForReport(u), Reason: reason})
	}
	if len(reps) == 0 && len(failed) == 0 {
		return
	}
	// 从后往前替换，避免偏移失效
	sort.Slice(reps, func(a, b int) bool { return reps[a].start > reps[b].start })
	body := n.body
	for _, r := range reps {
		if r.start <= len(body) && r.end <= len(body) && r.start < r.end {
			body = body[:r.start] + r.newURL + body[r.end:]
		}
	}
	if body == n.body {
		return
	}
	n.body = body
	if _, err := d.ExecContext(ctx,
		`UPDATE notes SET content = ?, word_count = ? WHERE id = ?`,
		body, codePoints(body), n.noteID); err != nil {
		return
	}
}

// truncateForReport 报告里的超长 URL（data URI）截断，避免报告本身几十 MB。
func truncateForReport(u string) string {
	if len(u) > 200 {
		return u[:200] + "…"
	}
	return u
}

// ── 链接重写（第三趟，5.11.4）────────────────────────────────────────

// rewriteNoteLinks 重写 /note/<oldUid> → /note/<newUid>，并重建索引（5.11.5）。
func rewriteNoteLinks(ctx context.Context, d *sql.DB, n *pendingNote, uidMap map[string]string) error {
	body := n.body
	if len(uidMap) > 0 {
		for old, neu := range uidMap {
			if old == "" || neu == "" || old == neu {
				continue
			}
			body = strings.ReplaceAll(body, "/note/"+old, "/note/"+neu)
			body = strings.ReplaceAll(body, `/api/attachments/`+old+`/content`,
				`/api/attachments/`+neu+`/content`)
		}
	}
	now := NowISO()
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if body != n.body {
			if _, err := conn.ExecContext(ctx,
				`UPDATE notes SET content = ?, word_count = ? WHERE id = ?`,
				body, codePoints(body), n.noteID); err != nil {
				return err
			}
			n.body = body
		}
		// 5.11.5：只对**导入的笔记**逐篇重建，不做全库重扫。
		if err := RebuildLinks(ctx, conn, n.noteID, n.body, now); err != nil {
			return err
		}
		hits, _ := scanMentions(n.body, n.noteID)
		if err := WriteMentions(ctx, conn, n.noteID, hits, now); err != nil {
			return err
		}
		return RebuildTasks(ctx, conn, n.noteID, n.body, now)
	})
}
