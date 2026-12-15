package services

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	xunicode "golang.org/x/text/encoding/unicode"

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

// 【第十七轮 · B3】导入条目的体积 / 数量上限。
//
// handlers 包的 MaxImportBytes 只约束**压缩后**的上传体：ZIP 内单个 .md
// 解压后可能是压缩体的几十倍（解压炸弹），散装 .md 的 os.ReadFile 同样无上限。
// 两处都改成"多读 1 字节判定超限"——恰好等于上限不算超限，超限则整篇跳过，
// 绝不静默截断成半篇笔记。
const maxImportEntryBytes = 8 << 20 // 单个 .md / metadata.json 解压或读取上限 8 MiB

// maxImportZipEntries 限制 ZIP 总条目数：MaxImportFiles 只数成功解析的 .md，
// 海量非 .md 条目会造成 loadImportSource 的无界遍历，以及 Open / openByBase
// 的全包 O(n) 扫描。超过直接报错终止整包，不静默跳过。
const maxImportZipEntries = 20000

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
	Total        int `json:"total"`
	Downloaded   int `json:"downloaded"`
	FromPackage  int `json:"fromPackage"`
	FromDataUri  int `json:"fromDataUri"`
	Deduped      int `json:"deduped"`
	KeptOriginal int `json:"keptOriginal"`
	// SkippedExternal 是**因策略未下载的外链数**（不等于失败）。
	//
	// 第四十三轮加：`assetPolicy=local/keep` 时外链按用户的选择保持原样，
	// 这既不是错误也不需要处理 —— 但它得能从报告里读出来，否则用户不知道
	// "为什么图片还是 http 地址"。与 `failed` 分开是为了让失败清单保持可信：
	// 一屏"策略性跳过"会让真正的失败淹没在里面。
	SkippedExternal int                  `json:"skippedExternal"`
	Failed          []ImportAssetFailure `json:"failed"`
}

// ImportOptionsEcho 回显本次导入**实际生效**的附加选项（第四十二轮）。
//
// 导入是异步任务：用户提交后可能切页、刷新，或者隔一会儿才回来看结果 ——
// 面板上的勾选状态那时已经没了。"这次到底下没下载外链 / 转没转第三方语法 /
// 有没有从正文认标签"必须能从报告里读出来，否则报告里那些「保留原链接」
// 「N 处非 GFM 语法」就无从解读（用户会以为是 bug）。
type ImportOptionsEcho struct {
	Source      string `json:"source"`
	AssetPolicy string `json:"assetPolicy"`
	Cleanup     bool   `json:"cleanup"`
	InlineTags  bool   `json:"inlineTags"`
	// FolderID 是提交时选定的落点（null = 收件箱 / 顶层）。
	//
	// 报告里的落点必须用**提交时的值**，不能用前端当前的下拉状态：用户看完
	// 报告顺手改一下「导入到」，报告就会改口说"导入到工作"—— 那是假话。
	FolderID *int64 `json:"folderId"`
}

// ImportReport 是 GET /api/import/:jobId 在 done 状态下返回的完整报告。
//
// 比 5.11.3.6 的示例多两个字段，均为该节正文**要求**但示例 schema 里没列的：
//   - `warnings`：5.11.6 要求 cleanup=off 时"导入报告**必须显式警告**"；
//     5.11.3.4 要求资源超限时"在报告中提示分批"。没有承载字段就无法落地这两条。
//   - `uidConflicts`：5.11.2 要求 uid 冲突"必须在导入报告中列为 uid 冲突项"。
type ImportReport struct {
	Status       string             `json:"status"`
	Progress     ImportProgress     `json:"progress"`
	Error        string             `json:"error,omitempty"`
	Notes        *ImportNoteStats   `json:"notes"`
	Assets       *ImportAssetStats  `json:"assets"`
	Options      *ImportOptionsEcho `json:"options,omitempty"`
	UIDConflicts int                `json:"uidConflicts"`
	Warnings     []string           `json:"warnings,omitempty"`
}

// ── 任务对象 ─────────────────────────────────────────────────────────

// ImportJob 是一个导入任务。
//
// 导出给 HTTP 的字段直接由 JSON tag 决定；带小写字段的均为内部状态。
// ImportJob 是一次导入任务的内存状态。
//
// 并发约定（B1）：后台 run 侧在 importMu 写锁下**只整体替换** Notes / Assets /
// Options 指针与 Warnings 切片，不原地改写指针对象或切片底层数组；读取侧因此
// 可以在同一把读锁内做浅拷贝 + 指针/切片复制，复制完成后不再持有共享引用。
type ImportJob struct {
	ID           string             `json:"id"`
	Status       string             `json:"status"`
	Progress     ImportProgress     `json:"progress"`
	Error        string             `json:"error,omitempty"`
	Notes        *ImportNoteStats   `json:"notes"`
	Assets       *ImportAssetStats  `json:"assets"`
	Options      *ImportOptionsEcho `json:"options,omitempty"`
	UIDConflicts int                `json:"uidConflicts"`
	Warnings     []string           `json:"warnings,omitempty"`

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
	// TargetFolderID 是**用户显式选择的落点**（收件箱 = 收件箱文件夹的 id）。
	//
	// 语义（第四十一轮）：**散装 .md 落这里**；ZIP 备份包仍按包内 metadata 的
	// 文件夹路径还原结构 —— 否则"导出 → 导回"不再是等价往返（5.11.2 验收 B②）。
	// 也就是说包内已有归属时以包内为准，包内没有归属（散装、或包内就是顶层笔记）
	// 时才用这个显式落点。
	//
	// nil = 没指定（散装笔记落顶层，也就是收件箱里的"无归属"那一档）。
	TargetFolderID *int64
	// InlineTags 是否从正文提取 `#tag` 当标签（默认 **false**，第四十一轮改的）。
	//
	// 为什么默认关：正文里的 `#` 极容易与正常文本撞车 —— 实测一份中文技术文档
	// 导入后建了 34 个垃圾标签（`#1：原实现打开瞬间是`、`#17/`、`#3）`），
	// 而且是**先把匹配到的文字从正文里删掉再建标签**，属于静默破坏正文。
	// 行业口径：Obsidian / Joplin / Apple Notes 的导入器都只搬**元数据**里的标签
	// （frontmatter tags / notebook / ENEX tags），从不从正文猜；Want 从正文提取
	// 是 Bear / Obsidian 的编辑期语法，不是导入期的行为。
	InlineTags bool
	// Source 是**来源笔记软件**（第四十三轮）：plain / obsidian / joplin / notion。
	//
	// 它不改变"导入 = 搬正文"的语义，只改两件客观事实层面的东西：
	//   1. **资源链接的写法**（各家导出格式不同，见 normalizeAssetURL）；
	//   2. 报告里怎么称呼这次导入（`options.source`）。
	//
	// 不把它做成"另一套导入器"：解析 .md 的规则全库只有一套，来源只是
	// 一层**链接归一化 + 缺省选项预设**。多一套解析器就多一条会漂移的真相。
	Source string
	// KeepFrontmatter 为 true 时**正文里的 YAML 整段原样保留**（`frontmatter=keep`）。
	//
	// 缺省 false = 剥离正文、但把整段原文存进 `metadata.frontmatterRaw`，
	// 同时 title / tags / aliases / icon 进结构化字段。两条路径**都不丢信息**：
	//  - 剥离的理由是 1.2「正文纯净性」——每篇开头挂一段 `---…---` 会让渲染
	//    多出一条分隔线 + 一片键值文本，而它不是正文；
	//  - keep 留给"要跟 Obsidian / Jekyll 往返"的用户，勾了正文就一个字不动。
	KeepFrontmatter bool
}

// ParseKeepFrontmatter 解析 frontmatter（第四十三轮）。空串按 strip 处理。
//
// `strip`（缺省）：从正文剥离，原文整段存进 metadata.frontmatterRaw；
// `keep`：正文里一个字都不动（YAML 留在正文）。
func ParseKeepFrontmatter(raw string) (bool, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "strip":
		return false, nil
	case "keep":
		return true, nil
	}
	return false, apierr.New(apierr.InvalidArgument, "frontmatter 只能是 strip / keep")
}

// ParseImportSource 解析 source（第四十三轮）。空串按 plain 处理。
//
// 白名单是**封闭**的：UI 上列出的每一款来源都对应一段真实的归一化逻辑
// （见 normalizeAssetURL）。不接受"任意字符串"—— 否则前端加个选项、后端
// 不认识，用户选完发现行为与普通导入一样，却以为"专门适配"生效了。
func ParseImportSource(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "plain":
		return "plain", nil
	case "obsidian":
		return "obsidian", nil
	case "joplin":
		return "joplin", nil
	case "notion":
		return "notion", nil
	}
	return "", apierr.New(apierr.InvalidArgument,
		"source 只能是 plain / obsidian / joplin / notion")
}

// ParseAssetPolicy 解析 assetPolicy（5.11.3）。
//
// 【第四十二轮】缺省从 `import` 改成 **`local`**。
//
// 口径："最简单的导入就是把笔记正文原封不动地搬进来，其它全是附加动作"。
// 三档按**干预强度**递增：
//
//	local （缺省）只落盘随包 / 随选的本地资源，**不联网**
//	import        另外把正文里的 http(s) 外链与 data: URI 也抓下来
//	keep          什么都不落盘，正文连 URL 都不改写
//
// 缺省取 local 而不是 keep：随包 / 随选的图片是**内容本身**，不落盘正文就会
// 指向不存在的文件（内容是空的）；而下载外链是**联网抓取**，属于附加动作，
// 按"默认不替用户做决定"的原则必须显式勾选。要完全一字不动就选 keep。
func ParseAssetPolicy(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "local":
		return "local", nil
	case "import":
		return "import", nil
	case "keep":
		return "keep", nil
	}
	return "", apierr.New(apierr.InvalidArgument, "assetPolicy 只能是 import / local / keep")
}

// ParseCleanup 解析 cleanup（5.11.6）。
//
// 【第四十二轮】缺省从 `on` 改成 **`off`**。
//
// 这条转换**不是等价的**：`[[笔记名]]` 未命中时会被降级成纯文本（`[[A|显示]]`
// → `显示`），也就是**丢掉了原始语法**。用户口径说得很清楚："格式有错误或者
// 与现有系统不兼容，也应当原样保留；若需要转化的，应当提供转化选项"。
// 所以缺省必须是"不转"，转换由用户勾选。
//
// 代价是缺省下 `[[wiki]]` 在正文里不渲染成链接 —— 报告里会显式警告处数，
// 用户看到警告可以去重导一次并勾上转换。
func ParseCleanup(raw string) (bool, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "off":
		return false, nil
	case "on":
		return true, nil
	}
	return false, apierr.New(apierr.InvalidArgument, "cleanup 只能是 on / off")
}

// ParseInlineTags 解析 inlineTags（第四十一轮）。空串按 off 处理。
//
// 默认 **off**：正文 `#xxx` 与中文文档里的编号引用（`#1：…`）无法可靠区分，
// 猜错的代价是"正文被删掉一段 + 多出一堆垃圾标签"，猜对只是省一次手动打标。
// 详见 ImportParams.InlineTags 的注释。
func ParseInlineTags(raw string) (bool, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "off":
		return false, nil
	case "on":
		return true, nil
	}
	return false, apierr.New(apierr.InvalidArgument, "inlineTags 只能是 on / off")
}

// ParseTargetFolderID 解析 folderId（第四十一轮）：把散装笔记导入到指定文件夹。
//
// 空串 = 未指定（nil），散装笔记落顶层（= 收件箱里"无归属"那一档）。
// 给了就必须是**存在的文件夹**：静默忽略一个打错的 id 会让用户以为导入到了
// 那个文件夹，实际却落在收件箱 —— 导入是批量动作，事后一辆辆搬的成本很高。
func ParseTargetFolderID(ctx context.Context, d *sql.DB, raw string) (*int64, *apierr.Error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return nil, apierr.New(apierr.InvalidArgument, "folderId 必须是正整数")
	}
	var one int
	if err := d.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id = ?`, id).Scan(&one); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "目标文件夹不存在")
		}
		return nil, apierr.New(apierr.Internal, "查询目标文件夹失败")
	}
	return &id, nil
}

// ── 启动与查询 ───────────────────────────────────────────────────────

// StartImport 触发一次导入，返回 jobId。
//
// 导入在**后台**跑：2,000 篇 + 2,000 个资源的导入可能持续数十秒，
// 同步返回会让请求挂住并被代理超时切断。
//
// B2：同一进程内**同时只允许一个非终态导入任务**。导入期会关闭全库 FTS 开关并
// 做一次全量 rebuild，两个任务并发会让开关状态交错、重复重建，还会让后一个任务
// 的写入重新触发 FTS 触发器。互斥判定与 importJobs 表同锁，不使用独立布尔标记。
func StartImport(ctx context.Context, d *sql.DB, p ImportParams) (string, *apierr.Error) {
	importMu.Lock()
	for _, existing := range importJobs {
		if !importTerminal(existing.Status) {
			importMu.Unlock()
			return "", apierr.New(apierr.ImportInProgress, "已有导入任务正在运行，请等待完成后再试")
		}
	}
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
		//
		// 【第十七轮 · B1】后台 goroutine 不受 gin.Recovery() 保护（后者只护住
		// HTTP handler 的 goroutine）。畸形 ZIP / 编码转换 / 异常输入一旦 panic，
		// 逃出这个 goroutine 就会终止整个进程。这里在 goroutine 顶层兜底 recover，
		// 把 panic 转成"导入失败"终态 + 一条含 panic 摘要的告警，绝不让 panic 逃逸。
		// run 内的 defer（FTS 恢复、临时目录清理）在展开过程中先执行，再轮到本 recover。
		defer func() {
			if r := recover(); r != nil {
				// 完整堆栈只进日志（报告里的告警保持简短可读，不回显内部细节）。
				log.Printf("[import] 后台任务 panic，jobId=%s：%v\n%s", j.ID, r, debug.Stack())
				j.fail(fmt.Sprintf("导入任务内部错误（panic）：%v", r))
				j.warn(fmt.Sprintf(
					"导入任务因内部错误中断（panic 摘要：%v）：已写入的笔记不会回滚，请检查源文件（如畸形 ZIP、异常编码）后重试", r))
			}
		}()
		j.run(context.Background(), d, p)
	}()
	return id, nil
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
	// 只淘汰**终态**任务：正在跑的任务被移出表会让轮询立刻 404 JOB_NOT_FOUND，
	// 表现为"导入任务凭空消失"（B2）。淘汰顺序仍按创建序号从旧到新。
	excess := len(importJobs) - importJobKeep
	for _, k := range keys {
		if excess <= 0 {
			break
		}
		if importTerminal(importJobs[k].Status) {
			delete(importJobs, k)
			excess--
		}
	}
}

// GetImportJob 查一个导入任务。不存在 → 404 JOB_NOT_FOUND。
//
// 返回**副本**：直接把内部对象交给 HTTP 层会让并发的后台 goroutine 改写它时
// 产生数据竞争（`-race` 下必挂）。
func GetImportJob(id string) (*ImportJob, *apierr.Error) {
	// B1：查表与复制必须在**同一个读锁区间**内完成。
	//
	// 原实现的锁只包住 importJobs[id]，随后的 cp := *j 与 Warnings / Assets /
	// Notes 复制都在锁外；而后台 run 的 setStatus / setProgress / warn 等会并发
	// 改写这些字段，轮询端点与导入执行并发时属必然发生的竞态（-race 必现）。
	importMu.RLock()
	defer importMu.RUnlock()
	j, ok := importJobs[id]
	if !ok {
		return nil, apierr.New(apierr.JobNotFound, "导入任务不存在（可能服务已重启）")
	}
	cp := *j
	// **必须用空切片而不是 `append([]T(nil), …)`**：后者在源为空时返回 nil，
	// JSON 编码成 `null`，前端 `assets.failed.length` 直接抛 TypeError ——
	// 表现是"导入成功后整页变白、连报告都看不见"（实测过）。
	// 空切片编码成 `[]`，前端可以无条件 `.length`。
	cp.Warnings = append([]string{}, j.Warnings...)
	if j.Assets != nil {
		a := *j.Assets
		a.Failed = append([]ImportAssetFailure{}, j.Assets.Failed...)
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
	// 【第十七轮 · B2】用 defer 兜底恢复 FTS 开关。
	//
	// 只靠 finish() 显式恢复时，run 中途 panic 或提前 return 都会让 fts_enabled
	// 永久停在 0 —— 之后所有新建笔记都搜不到、且毫无表面征兆。defer 在 panic
	// 展开过程中也会执行（早于外层 goroutine 的 recover），保证任何出口都恢复。
	// 正常路径由 finish() 先恢复并把 ftsOff 置 false，本兜底随之变成空操作。
	defer func() {
		if !ftsOff {
			return
		}
		// 先无条件打开开关：即使下面的 RebuildFTS 异常，fts_enabled 也绝不停在 0。
		_ = db.SetFTSEnabled(ctx, d, true)
		ftsOff = false
		_ = db.RebuildFTS(ctx, d)
	}()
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
		// P6：导入写入大量 notes，搜索缓存必须全部失效。
		InvalidateSearchCache()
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
	// 必须持写锁写 Options：GetImportJob 在另一 goroutine 里读它（`-race` 会报）。
	importMu.Lock()
	j.Options = &ImportOptionsEcho{
		Source:      p.Source,
		AssetPolicy: p.AssetPolicy, Cleanup: p.Cleanup, InlineTags: p.InlineTags,
		FolderID: p.TargetFolderID}
	importMu.Unlock()

	src, err := loadImportSource(p)
	if err != nil {
		finish(ImportFailed, err.Error())
		return
	}
	defer src.Close()

	// 【第四十二轮】散装导入里"看着像笔记但不是 Markdown"的文件，不许静默吞掉。
	//
	// `.txt` 之类被选中后既不成为笔记、报告里也不提一句，用户只会看到
	// "导入成功，但我的笔记没多" —— 这是最难自查的一类失败。本系统笔记正文
	// 以 Markdown 存储，不替用户做格式转换（那是另一个选项维度，见 5.11.6），
	// 但**必须说清楚发生了什么**。
	if src.zr == nil {
		var noteLike []string
		for _, f := range p.Files {
			switch strings.ToLower(filepath.Ext(f.Name)) {
			case ".txt", ".text", ".html", ".htm", ".rtf", ".docx", ".pdf":
				noteLike = append(noteLike, f.Name)
			}
		}
		if len(noteLike) > 0 {
			j.warn(fmt.Sprintf(
				"有 %d 个文件不是 Markdown（%s），未作为笔记导入：本系统笔记正文以 Markdown 存储，不自动转换格式。需要的话请先在源工具里导出为 .md",
				len(noteLike), strings.Join(noteLike, "、")))
		}
	}

	/*
	 * 【第五十九轮】解析阶段就读不出来的条目，必须单独汇总。
	 *
	 * notes 里只有**解析成功**的条目，`Notes.Total = len(notes)` 因此天然
	 * 把它们排除在外：用户放了 12 篇、其中 2 篇的 ZIP 条目 CRC 坏掉，
	 * 报告会显示"总数 10、成功 10"—— 100% 成功，而内容少了 16%。
	 * 这一条告警是这些文件唯一的可见落点，必须带名字。
	 */
	if len(src.unreadable) > 0 {
		j.warn(fmt.Sprintf(
			"有 %d 个文件无法读取，未计入本次导入（%s）：可能已损坏或读取中断，请检查源文件后单独重试",
			len(src.unreadable), strings.Join(src.unreadable, "、")))
	}
	// 【第十七轮 · B3】超限被跳过的条目单独汇总：它们不是损坏，而是为避免
	// 超大正文耗尽内存被主动限流。必须点名并给出"拆分后重导"的下一步。
	if len(src.oversized) > 0 {
		j.warn(fmt.Sprintf(
			"有 %d 个文件解压/读取后超过单文件 %d MiB 上限，已整篇跳过、未导入（%s）：为避免超大正文耗尽内存，请拆分后分别重导（不会静默截断成半篇）",
			len(src.oversized), maxImportEntryBytes>>20, strings.Join(src.oversized, "、")))
	}
	// metadata.json 坏掉丢的是**结构**不是正文，所以更要明说丢了什么，
	// 否则用户看到"全部导入成功"却发现自己精心整理的目录树变成了平铺。
	if src.metaBroken {
		j.warn("metadata.json 无法解析：笔记正文已全部导入，但目录结构、时间戳、置顶/收藏/归档状态与 uid 复用均已丢失（笔记会平铺到收件箱）")
	}

	if len(src.notes) > MaxImportFiles {
		finish(ImportFailed, fmt.Sprintf("单次导入不得超过 %d 个文件，请分批导入", MaxImportFiles))
		return
	}

	// uid 分配：包内 uid 优先，散装则新生成。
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
	}
	j.UIDConflicts = conflicts

	// 两个**互相独立**的附加转换（5.11.6）：语法转换（cleanup）与行内标签
	// 识别（inlineTags）。
	//
	// 【第四十二轮】原来这两件事挤在一个 `if !p.Cleanup { continue }` 之后 ——
	// 关掉语法转换就会连标签识别一起跳过。于是"只开标签识别、不开语法转换"
	// 这种完全合理的组合**静默失效**（用户勾了复选框，一个标签都没建，报告也不提）。
	// 拆成两个独立判断后，四种组合都能各自生效。
	wikiUsed := 0
	for _, n := range src.notes {
		body := n.body
		if p.Cleanup {
			var used int
			body, used = convertWiki(body, true)
			wikiUsed += used
		} else {
			wikiUsed += countWikiSyntax(body)
		}
		// 【第四十一轮】行内 #tag **默认不识别**（p.InlineTags 默认 false）。
		//
		// 这一步原先无条件执行，代价被实测出来了：一份中文技术文档导入后
		// 建了 34 个垃圾标签（`#1：原实现打开瞬间是`、`#17/`、`#3）`），
		// 而且它**先把命中的文字从正文删掉**再加标签 —— 表格里的 `#1：…`
		// 编号引用直接消失，属于静默破坏正文。行业口径（Obsidian / Joplin /
		// Apple Notes 的导入器）都只搬元数据标签，正文 #tag 是编辑期语法。
		// 想要的用户可以在导入面板显式勾选。
		//
		// 【第四十二轮】即使勾选，也**只建标签、不动正文**（collectInlineTags）。
		// 用户口径："正文一个字都不能少" —— 识别是附加动作，改正文不是。
		if p.InlineTags {
			n.tags = append(n.tags, collectInlineTags(body)...)
		}
		n.body = body
	}
	if !p.Cleanup && wikiUsed > 0 {
		/*
		 * 【第五十九轮】告警必须点出**代价最重的一件**：图片不显示。
		 *
		 * 原文只说"部分功能可能不生效"，用户不会把它和"我的图全变成一行
		 * 源码"联系起来。而 `![[img.png]]` 在 cleanup=off 下既不转成
		 * `![]()`，资源收集那一步也就看不到它 —— 附件**根本没被本地化**。
		 * 这不是"样式没对上"，是导入后打开发现图没了。所以单独讲清楚，
		 * 并给出可操作的下一步。
		 *
		 * 【第六十九轮】`[[标题]]` 已是本系统主语（原生 wiki 链接，导入后照常
		 * 渲染成链接），所以**不再计入**"非 GFM 语法"，也不在告警里提。
		 * 需要警告的只剩 `![[嵌入]]`：它是非 GFM 的嵌入形态，cleanup=off 时
		 * 图片/附件不会被本地化。
		 */
		j.warn(fmt.Sprintf(
			"cleanup=off：保留了 %d 处 ![[嵌入]] 语法。这些 ![[图片/附件]] 不会被本地化（打开后显示为源码、图片不显示）；若来源是 Obsidian，请勾选「第三方语法转换」后重试",
			wikiUsed))
	}

	// ── 第一趟：创建笔记 / 文件夹 / 标签（5.11.2 第 2 步）─────────────
	j.setStatus(ImportImporting)
	// 5.11.2 第 2 步：metadata.json 里的目录树与标签颜色都要还原。
	// 正文永远比结构重要，这一步失败只告警、不阻断导入。
	if err := restoreExportStructure(ctx, d, src.exportMeta, NowISO()); err != nil {
		j.warn(fmt.Sprintf("导出包里的文件夹 / 标签颜色未能完整还原：%v（笔记正文不受影响）", err))
	}
	created := 0
	imported := []*pendingNote{}
	for i, n := range src.notes {
		if j.cancelled() {
			break
		}
		j.setProgress(i+1, len(src.notes))
		ok, err := createImportedNote(ctx, d, n, p.DataDir, p.TargetFolderID)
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
	/*
	 * 【第十七轮】报告里 Total/Created/Skipped 三个数字已经在，但 status=done
	 * 时用户仍容易当成"全量成功"。部分成功时补一条**人话汇总**：写没写全、
	 * 失败几篇、以及怎么处理（已写入的不回滚、只重导失败那几篇即可）。
	 * 逐篇失败原因已由上面的告警给出，这里不重复罗列。
	 */
	if !j.cancelled() && created > 0 && created < len(src.notes) {
		j.warn(fmt.Sprintf(
			"部分成功：共 %d 篇，已写入 %d 篇、失败 %d 篇（逐篇原因见其它告警）。已写入的笔记不会回滚；请按告警里的原因修正源文件后，单独重导失败的那几篇即可，无需整包重来",
			len(src.notes), created, len(src.notes)-created))
	}

	if j.cancelled() {
		/*
		 * 【第五十九轮】第一阶段（逐篇建行）被取消时也要说清楚留下了什么。
		 *
		 * 取消的语义是「停止继续做」，不是「回滚已做的」—— 已建好的笔记留在库里。
		 * 不说明的话，用户看到"已取消"会以为一篇都没进来，于是再导一次，
		 * 结果是重复。明确给出篇数与"不会回滚"，才能让他知道要不要重试。
		 */
		if created > 0 {
			j.warn(fmt.Sprintf(
				"已取消：%d 篇笔记已写入且不会回滚（其余未处理；资源与链接重建未执行）", created))
		}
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
	// 【第四十二轮】keep = **什么都不动**，包内的 attachments 也不例外。
	//
	// 原来这一段不受策略约束：用户选「什么都不动」，包内附件照样落盘、正文
	// 照样被改写成 /api/attachments/…（第二趟的 resRelative 分支认了 keep，
	// 这里没认）。选项名与行为相反，正是用户报"资源策略看不懂"的一半原因 ——
	// 看不看得懂倒是其次，**选了不算数**才是真问题。
	if p.AssetPolicy == "keep" {
		assetStats.KeptOriginal += len(src.attachments)
	}
	// 【第 29 轮】`noteUid` 为空表示「附件归属笔记不在导出范围」—— 导出侧
	// 为跨笔记引用打包时就是这么写的（loadExportAttachments）。旧实现
	// `resolveMapped("")` 直接返回 false ⇒ continue，于是**包里明明有这个文件，
	// 库里却一行都不落**：把这样的归档包迁到新库时，正文里的
	// `/api/attachments/<旧uid>/content` 全部裂图，且报告一片绿。
	// 归属挂到本次导入的第一篇笔记；正文链接由第三趟的 uidMap 统一改号。
	fallbackNoteUID := ""
	if len(imported) > 0 {
		fallbackNoteUID = imported[0].uid
	}
	for _, am := range src.attachments {
		if p.AssetPolicy == "keep" {
			break
		}
		if j.cancelled() {
			break
		}
		noteUID, ok := attachmentOwnerUID(am.NoteUID, uidMap, fallbackNoteUID)
		if !ok {
			assetStats.KeptOriginal++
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
	res := collectResources(imported, src, p.Source)
	// B4：HTML 资源引用的本地化范围与 html:false 渲染限制写入报告，不再静默。
	for _, w := range htmlResourceWarnings(imported) {
		j.warn(w)
	}
	// total 必须把「包内 metadata 声明的附件」一并计入：它们同样走
	// FromPackage / KeptOriginal 分支，只统计正文资源会出现
	// "total=1, fromPackage=2" 这种自相矛盾的报告（5.11.3.6 的守恒口径）。
	assetStats.Total = len(res) + len(src.attachments)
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
		// 外链与 data URI：并发下载（含 SSRF 防护）。
		// 【第 29 轮】local / keep 档**绝不联网**：旧实现无条件把所有外链塞进
		// downloadAll，rewriteNoteAssets 里虽然按策略跳过了改写，但 HTTP 请求
		// 早已发出 —— 既违背 5.11.3「local：不联网」的承诺，也白白消耗带宽、
		// 把一次离线导入拖成 N 个 15 s 超时。
		got := downloadAll(ctx, p.TempDir, collectRemoteURLs(res, p.AssetPolicy))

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
	// P2：第三趟的 RebuildLinks 会用进程内标题索引解析 `[[标题]]`。导入的笔记在
	// 第一趟才写入，索引若仍是导入前的快照，同批笔记之间的 wiki 链接会全部悬空
	// （SQL 时代能看见未提交/新写入的行，索引不能）。故先做一次全量重建，
	// 让本批标题/别名可解析；导入结束的 finish() 仍会再重建一次兜底。
	if len(imported) > 0 {
		if err := RebuildMentionIndex(ctx, d); err != nil {
			j.warn(fmt.Sprintf("导入期重建标题索引失败：%v（同批笔记之间的 [[链接]] 可能显示为悬空）", err))
		}
	}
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
	/*
	 * 【第五十九轮】取消语义必须诚实。
	 *
	 * 这里原来无条件 `finish(ImportDone, "")`：用户在「资源本地化」或
	 * 「链接重建」阶段点取消，界面照样报「导入完成」—— 没人知道后半程被截断，
	 * 一部分图片仍指向原始地址、一部分 `[[链接]]` 还没改成 `/note/<uid>`。
	 * 「报成功但少做了一半」比「报失败」更难自查，所以按真实状态收尾。
	 * 同时明确告知**已导入的正文不会回滚**（这是用户点取消时最关心的事）。
	 */
	if j.cancelled() {
		j.warn(fmt.Sprintf(
			"已取消：%d 篇笔记正文已导入且不会回滚；资源本地化与链接重建在中途停止，部分图片与内部链接仍指向原始地址",
			created))
		finish(ImportCancelled, "")
		return
	}
	finish(ImportDone, "")
}

// warn 追加一条报告告警（并发安全）。
func (j *ImportJob) warn(s string) {
	importMu.Lock()
	j.Warnings = append(j.Warnings, s)
	importMu.Unlock()
}

// fail 把任务置为失败终态（并发安全，B1 的 panic 兜底用）。
//
// 状态 / 进度 / Error 的写法与 run 内 finish() 收尾保持一致，复用现有的
// ImportFailed 终态与字段，不新造状态机。
func (j *ImportJob) fail(errMsg string) {
	importMu.Lock()
	j.Status = ImportFailed
	j.Error = errMsg
	j.Progress.Phase = ImportFailed
	j.Progress.Current = nil
	j.Progress.Total = nil
	j.Progress.Percent = nil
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

// attachmentOwnerUID 决定包内附件落库时绑定到哪篇笔记（5.11.2 第 2 步）。
//
// `noteUID` 为空是**合法形态**：导出侧为「被引用但归属笔记不在导出范围」的
// 附件刻意留空（跨笔记引用打包）。旧实现把它交给 resolveMapped → false →
// 整条跳过，归档包迁到新库时附件文件在包里、库里却一行都没有。现在回落到
// 本次导入的第一篇笔记；正文链接仍由第三趟的 uidMap 统一改号。
func attachmentOwnerUID(noteUID string, uidMap map[string]string, fallback string) (string, bool) {
	if noteUID == "" {
		return fallback, fallback != ""
	}
	return resolveMapped(uidMap, noteUID)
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
	// exportMeta 是包内 metadata.json 的完整解析结果（散装导入为 nil）。
	//
	// 【第 29 轮】旧实现只把 m.Notes / m.Attachments 摘出来就丢掉了整个对象，
	// 于是 schema 里的 folders（空文件夹）与 tags[].color 在导入侧**完全没有
	// 消费方**：导出包能写出这些字段，回导却静默丢失。5.11.2 第 2 步明文要求
	// "读取 metadata.json → 创建/复用 folders 与 tags"，这里把它留到第一趟用。
	exportMeta *ExportMeta
	zr         *zip.Reader
	zf         *os.File
	// loose 是【第四十轮】散装上传时的**附带资源**索引：条目名（`/` 归一化、
	// path.Clean 之后）→ 磁盘临时路径。
	//
	// 背景：用户多选 `note.md + img.png`（或整个文件夹里的图片一起选中）时，
	// 浏览器只给文件名、不给目录结构，而正文里的引用可能写作 `img.png`、
	// `images/img.png`、甚至 `./img.png`。ZIP 分支靠包内完整路径精确匹配，
	// 散装分支没有包内目录这回事，只能靠文件名索引。
	//
	// 见 appendLooseFiles 的散装分支：每个附带文件按**完整名**与**基名**各登记
	// 一次（后者仅在无冲突时），resolveLoose 再按"完整名 → 基名"两级回落。
	loose map[string]string

	// unreadable 是**解析阶段就读不出来**的条目名（ZIP 条目 CRC 错、散装文件
	// 读取失败）。它们不进 notes，因此 `Notes.Total = len(notes)` 天然看不见
	// 它们 —— 报告会显示 100% 成功，而用户少了几篇。run() 必须把它们单独
	// 汇总成一条告警，让"少掉的篇数"有一个可见的落点。
	unreadable []string

	// oversized 是【第十七轮 · B3】解压 / 读取后超过单条目上限、被主动跳过的
	// 条目名。与 unreadable 分开：它们不是损坏，而是限流，告警文案要说清
	// "为避免超大正文耗尽内存"，不能并进"文件已损坏"里误导用户。
	oversized []string

	// metaBroken 表示 metadata.json **存在但不可用**（读中断或 JSON 解析失败）。
	//
	// 它丢失的是结构而不是正文：目录树、时间戳、置顶/收藏/归档、uid 复用
	// 全部拿不到，笔记会平铺进收件箱。不报的话用户以为"结构也都导进来了"。
	metaBroken bool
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
		// 【第四十轮】散装导入（无 ZIP）：只在附带资源索引里找。
		return s.openLoose(name)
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
	// 包里没有：可能是"ZIP 里的 md + 同时散装上传的图片"，回落到散装索引。
	// 反过来不成立（散装源没有 zr，上面就返回了）。
	return s.openLoose(name)
}

// openLoose 从散装附带资源里开一个文件。
//
// 两级回落：先按**规范化全名**（`images/a.png`），再按**基名**（`a.png`）。
// 后者是为散装上传的现实服务的：浏览器给的文件名不带目录，而正文里的引用
// 通常带目录前缀；不回落的话"多选一堆图片"这个最自然的操作会全部失败。
// 基名只在**无冲突**时才登记（见 loadImportSource），所以回落不会张冠李戴。
func (s *importSource) openLoose(name string) (io.ReadCloser, int64, error) {
	if len(s.loose) == 0 {
		return nil, 0, fmt.Errorf("包内未找到")
	}
	want, err := safeZipName(name)
	if err != nil {
		return nil, 0, err
	}
	p, ok := s.loose[want]
	if !ok {
		p, ok = s.loose[path.Base(want)]
	}
	if !ok {
		return nil, 0, fmt.Errorf("包内未找到")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, fmt.Errorf("读取附带资源失败")
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("读取附带资源失败")
	}
	return f, st.Size(), nil
}

// openByBase 按**基名**在全包（含散装）里找资源（第七十轮，Obsidian 语义）。
//
// Obsidian 的 `![[img.png]]` 是全库按文件名解析的 —— 正文里不写路径，附件
// 常集中在 attachments/ 子目录。只按"笔记目录 + 路径"精确匹配会让这类导入
// 的图片**全部落空**（正文链接一个都改写不了，报告一屏"未找到"）。
//
// 歧义处理与 openLoose 的基名登记口径一致：**唯一命中才用**。同名多义
// （两个目录下各有一个 a.png）时宁可报"无法确定"，也绝不猜错资源 ——
// 猜错比缺失更糟：正文会指向另一张图，且毫无提示。
func (s *importSource) openByBase(base string) (io.ReadCloser, int64, error) {
	if base == "" || base == "." || base == "/" {
		return nil, 0, fmt.Errorf("未找到该资源（ZIP 包内与同时上传的文件中都没有）")
	}
	// 候选：ZIP 条目按 safeZipName 归一后比基名；散装索引同名回落已在
	// appendLooseFiles 按"无冲突"登记，这里只认精确基名键。
	var zf *zip.File
	nHit := 0
	if s.zr != nil {
		for _, f := range s.zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			got, err := safeZipName(f.Name)
			if err != nil {
				continue
			}
			if path.Base(got) == base {
				zf = f
				nHit++
			}
		}
	}
	var loosePath string
	if p, ok := s.loose[base]; ok {
		loosePath = p
		nHit++
	}
	if nHit == 0 {
		// 文案要点出**两种可能**：ZIP 里没有 / 散装导入时没一起选上。
		// 只写"包内未找到"会让散装用户以为程序把文件弄丢了。
		return nil, 0, fmt.Errorf("未找到该资源（ZIP 包内与同时上传的文件中都没有）")
	}
	if nHit > 1 {
		return nil, 0, fmt.Errorf("找到多个同名资源 %q，无法确定引用的是哪一个（请改用带目录的相对路径）", base)
	}
	if zf != nil {
		rc, err := zf.Open()
		return rc, int64(zf.UncompressedSize64), err
	}
	f, err := os.Open(loosePath)
	if err != nil {
		return nil, 0, fmt.Errorf("读取附带资源失败")
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("读取附带资源失败")
	}
	return f, st.Size(), nil
}

func (s *importSource) Close() {
	if s.zf != nil {
		_ = s.zf.Close()
	}
}

var mdHeadingRe = regexp.MustCompile(`(?m)^#\s+(.+?)\s*$`)

// loadImportSource 解析上传物：ZIP 或散装 .md。
// isMarkdownName 判定文件名是否属于 Markdown 家族。
//
// 【第四十二轮】原来只认 `.md`：`.markdown` / `.mdown` / `.mkd` 同样是
// Markdown（Obsidian / Joplin / Typora 都按同一族处理），拖进来时却被当成
// 非笔记文件 —— 散装导入里被登记成"资源"，ZIP 里被直接跳过，正文根本没进库。
// 用户看到的是"导入成功，但一篇笔记都没多"。口径是"正文不能遗漏"，
// 那就不该按扩展名的写法把人挡在外面。
func isMarkdownName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

// trimMarkdownExt 去掉 Markdown 家族的扩展名。
//
// 【第五十九轮】`strings.TrimSuffix(name, ".md")` 对 `.markdown` / `.mdown` /
// `.mkd` **不生效**：`日记.markdown` 导入后标题就是「日记.markdown」。这不是
// 观感问题 —— 标题同时是 `[[标题]]` 的解析键与内部链接的显示文本，文件名混进
// 标题会让「正文里链到刚导入的这篇」全部落空。isMarkdownName 已经认这一族，
// 剥扩展名就必须用同一份口径，否则两者迟早再次错位。
func trimMarkdownExt(name string) string {
	lower := strings.ToLower(name)
	// 长的在前：虽然 `.markdown` 并不以 `.md` 结尾，但排序一旦被改错，
	// `.md` 先匹配会切出 `.markd` 这种残尾，代价是静默的。
	for _, ext := range []string{".markdown", ".mdown", ".mkd", ".md"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

// noImportableNotesError 区分「压根没有文本文件」与「有文件但全被跳过」。
//
// 【第 28 轮】二进制误命名为 .md 时会在 decodeTextOK 处整篇跳过并记入
// unreadable。若仍只回一句「没有找到可导入的 .md 文件」，用户会以为自己选错了
// 文件，而真相是内容无法识别为文本 —— 诊断方向完全错了。
func noImportableNotesError(src *importSource) *apierr.Error {
	if len(src.unreadable) > 0 || len(src.oversized) > 0 {
		return apierr.New(apierr.InvalidArgument, fmt.Sprintf(
			"没有可导入的文本文件：%d 个条目无法识别为文本（可能是二进制文件伪装的 .md，或已损坏），%d 个条目超过单文件大小上限",
			len(src.unreadable), len(src.oversized)))
	}
	return apierr.New(apierr.InvalidArgument, "没有找到可导入的 .md 文件")
}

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
		// B3：ZIP 总条目数上限。MaxImportFiles 只数成功解析的 .md，海量非 .md
		// 条目会让下面的遍历、Open / openByBase 的全包 O(n) 扫描无界增长。
		// 超过直接报错终止整包（不是静默跳过），错误由 run 写入报告 Error。
		if len(zr.File) > maxImportZipEntries {
			_ = f.Close()
			return nil, apierr.New(apierr.InvalidArgument,
				fmt.Sprintf("导入包条目数 %d 超过上限 %d，请精简后分批导入",
					len(zr.File), maxImportZipEntries))
		}

		var meta *ExportMeta
		if mrc, _, err := src.Open("metadata.json"); err == nil {
			// B3：metadata.json 同样是解压炸弹入口，走同一个 8 MiB 上限。
			raw, over, rerr := readLimitedEntry(mrc)
			_ = mrc.Close()
			if rerr != nil || over {
				// 【第五十九轮】读得开但读不完（或超限）：目录结构、时间戳、
				// 置顶/收藏/归档、uid 复用全部拿不到。**必须报出来**，否则报告
				// 全绿而结果是"结构全丢"。
				src.metaBroken = true
			} else {
				var m ExportMeta
				if json.Unmarshal(raw, &m) == nil {
					meta = &m
					src.attachments = m.Attachments
					src.exportMeta = meta
				} else {
					src.metaBroken = true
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
			if !isMarkdownName(nm) {
				continue
			}
			names = append(names, nm)
		}
		sort.Strings(names)
		for _, name := range names {
			pn, err := buildPendingFromZip(zr, name, metaByUID, p.KeepFrontmatter)
			if err != nil {
				/*
				 * 【第五十九轮】不再 `continue` 了事。
				 *
				 * ZIP 条目 CRC 错误、读取中断都会走到这里，而 `Notes.Total` 只统计
				 * `len(src.notes)` —— 跳过的条目**根本不在报告里**，于是
				 * `total == created`，用户看到 100% 成功，实际少了几篇。
				 * 记入 unreadable，由 run 汇总成一条明确的告警。
				 *
				 * 【第十七轮 · B3】解压后超限是可区分的另一种跳过：记入 oversized，
				 * 由 run 给出"为避免 OOM 主动跳过、请拆分"的专门告警。
				 */
				if errors.Is(err, errImportEntryTooLarge) {
					src.oversized = append(src.oversized, name)
				} else {
					src.unreadable = append(src.unreadable, name)
				}
				continue
			}
			src.notes = append(src.notes, pn)
		}
		/*
		 * 【第五十九轮 · P0】**ZIP 模式下同时上传的散装文件不再被静默丢弃。**
		 *
		 * 原实现只要发现一个 `.zip` 就 `return src, nil`，第 941 行收集的 `loose`
		 * 再未被使用。用户拖入"备份.zip + 几篇 .md"（很自然的操作）时，后者
		 * 既没成为笔记、也没有任何提示 —— 报告全绿，内容消失。
		 * 现在两条路都登记进同一个 src。
		 */
		appendLooseFiles(src, loose, p.KeepFrontmatter)
		if len(src.notes) == 0 {
			return nil, noImportableNotesError(src)
		}
		return src, nil
	}

	appendLooseFiles(src, loose, p.KeepFrontmatter)
	if len(src.notes) == 0 {
		return nil, noImportableNotesError(src)
	}
	return src, nil
}

/*
 * appendLooseFiles 把"散装上传物"登记进 src：`.md` 成为笔记，其余成为可引用资源。
 *
 * 【第四十轮】原先非 .md 的上传物被**静默忽略**：用户把 `note.md` 和几张图片
 * 一起选中上传，正文里的 `![x](img.png)` 全部退化为"包内未找到"，报告里只写一句
 * 失败原因，用户不知道是自己少传了什么还是功能不支持。
 *
 * 只登记**非 .md** 文件到资源索引：.md 是笔记本身，重复登记会让两篇笔记抢同一个
 * 条目。顺序固定（按文件名排序）：同名文件以先登记者为准，行为可复现。
 */
func appendLooseFiles(src *importSource, loose []ImportFileRef, keepFM bool) {
	sort.Slice(loose, func(a, b int) bool { return loose[a].Name < loose[b].Name })
	for _, f := range loose {
		if !isMarkdownName(f.Name) {
			continue
		}
		// B3：散装 .md 的 os.ReadFile 同样无单文件上限，改走 8 MiB 带上限读法。
		fh, err := os.Open(f.Path)
		if err != nil {
			// 读不出来也是"静默少一篇"，同样要报。
			src.unreadable = append(src.unreadable, f.Name)
			continue
		}
		raw, over, rerr := readLimitedEntry(fh)
		_ = fh.Close()
		if rerr != nil {
			src.unreadable = append(src.unreadable, f.Name)
			continue
		}
		if over {
			// 超限整篇跳过、不静默截断，由 run 汇总进报告 warnings。
			src.oversized = append(src.oversized, f.Name)
			continue
		}
		// decodeTextOK：GBK/UTF-16 的 .md 归一成 UTF-8（第七十轮，与 ZIP 分支同源）；
		// 识别不出文本的二进制文件整篇跳过并记入报告，不造乱码笔记。
		text, sane := decodeTextOK(raw)
		if !sane {
			src.unreadable = append(src.unreadable, f.Name)
			continue
		}
		pn := buildPendingLoose(f.Name, text, f.ModTime, keepFM)
		src.notes = append(src.notes, pn)
	}
	for _, f := range loose {
		if isMarkdownName(f.Name) {
			continue
		}
		if classified := classifyURL(f.Name); classified != resRelative {
			// 极少数情况（文件名长得像 URL / 绝对路径）不入索引，避免误命中。
			continue
		}
		safe, serr := safeZipName(f.Name)
		if serr != nil {
			continue
		}
		if src.loose == nil {
			src.loose = map[string]string{}
		}
		if _, dup := src.loose[safe]; !dup {
			src.loose[safe] = f.Path
		}
		// 基名别名：正文常写 `images/a.png` 或 `./a.png`，而上传文件名只有
		// `a.png`。**只在无冲突时**登记（两个目录下同名文件时，基名回落会
		// 张冠李戴，宁可让那几处引用报"未找到"由用户自己带目录重传）。
		if base := path.Base(safe); base != safe {
			if _, dup := src.loose[base]; !dup {
				src.loose[base] = f.Path
			}
		}
	}
}

// errImportEntryTooLarge 标记"解压后超过单条目上限"这一可区分的跳过原因
// （B3）：它不是读取错误，调用方据此把条目记入 oversized 而非 unreadable。
var errImportEntryTooLarge = errors.New("导入条目解压后超过单文件大小上限")

// errImportBinaryFile：正文条目既非 UTF-8、也非带 BOM 的 UTF-16，GB18030 解码结果
// 又满是控制字符/替换符 —— 几乎必然是把二进制文件误命名为 .md。整篇跳过，
// 由 loadImportSource 记入 unreadable，避免写入一篇乱码笔记却报告成功。
var errImportBinaryFile = errors.New("条目不是可识别的文本文件（疑似二进制）")

// readLimitedEntry 以 maxImportEntryBytes 为上限读取一个导入条目（B3）。
//
// 多读 1 字节判定超限：恰好等于上限时 LimitReader 先遇到 EOF、返回 len==上限，
// 不算超限；超过上限才会读满 上限+1 字节，返回 over=true。这样能明确区分
// "恰好等于上限"与"超限"，超限一律整篇跳过、绝不静默截断成半篇笔记。
func readLimitedEntry(r io.Reader) (data []byte, over bool, err error) {
	data, err = io.ReadAll(io.LimitReader(r, maxImportEntryBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxImportEntryBytes {
		return nil, true, nil
	}
	return data, false, nil
}

func buildPendingFromZip(zr *zip.Reader, name string, metaByUID map[string]ExportNoteMeta,
	keepFM bool) (*pendingNote, error) {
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
	// B3：解压后字节上限，超限整篇跳过（由 loadImportSource 记入 oversized）。
	raw, over, err := readLimitedEntry(rc)
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	if over {
		return nil, errImportEntryTooLarge
	}
	// 包内 uid = notes/<uid>.md 的文件名主干
	base := trimMarkdownExt(path.Base(name))
	n := &pendingNote{path: name, uidMap: map[string]string{}, meta: map[string]interface{}{}}
	// decodeTextOK：GBK/UTF-16 的 .md 归一成 UTF-8，避免整篇乱码入库（第七十轮）。
	// 识别不出文本时返回可区分的 error，由 loadImportSource 记入 unreadable 并跳过，
	// 报告不会谎报「创建成功」。
	text, sane := decodeTextOK(raw)
	if !sane {
		return nil, errImportBinaryFile
	}
	body := stripBOM(text)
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
		// 【第四十三轮】YAML 原文整段留档：`custom` 只是"便利副本"（同名多值
		// 列表会被覆盖成最后一个），**所有键的完整形态只在 RawBlock 里**。
		// 剥离正文不等于丢信息 —— 这条保证"以后想还原成 Obsidian 的 frontmatter
		// 也拿得回来"。
		if fm.RawBlock != "" {
			n.meta["frontmatterRaw"] = fm.RawBlock
		}
		if !keepFM {
			body = rest
		}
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
		n.title = trimMarkdownExt(path.Base(name))
	}
	if n.created == "" {
		n.created = e.Modified.UTC().Format("2006-01-02T15:04:05Z")
	}
	if n.updated == "" {
		n.updated = n.created
	}
	return n, nil
}

func buildPendingLoose(name, body string, mtime time.Time, keepFM bool) *pendingNote {
	n := &pendingNote{path: name, uidMap: map[string]string{}, meta: map[string]interface{}{}}
	body = stripBOM(body)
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
		if fm.RawBlock != "" {
			n.meta["frontmatterRaw"] = fm.RawBlock
		}
		if !keepFM {
			body = rest
		}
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

// titleFromBody 取正文**开头**的一级标题作为笔记标题。
//
// 顺序口径（第四十一轮核对过行业做法）：frontmatter 的 `title` → 正文开头的一级
// 标题 → 文件名。三者都取不到才用「未命名」，与 Obsidian（文件名优先）和
// Joplin / Evernote（导出包自带标题字段）的次序一致 —— 本系统标题与正文分离，
// 所以「正文里的 H1」是比文件名更好的语义来源。
//
// **只在开头找**：原先用 `(?m)^#\s+` 在**全文**里找第一个 H1，一篇以表格 / 引言
// 开头、中间才出现 `##`/`#` 的文档会取到正文中部的小标题当标题。改成只看开头
// 连续的非空块（最多 frontmatter 之后的 30 行），够覆盖"标题写在最上面"这个
// 真实用法，又不会被正文中部带偏。
//
// **保留在 content 中**：正文本身就该有这个标题行（用户写的时候就有），
// 抽出来只是填 notes.title 字段，删掉它反而破坏正文。
func titleFromBody(body string) string {
	lines := strings.Split(body, "\n")
	limit := len(lines)
	if limit > titleScanLines {
		limit = titleScanLines
	}
	for i := 0; i < limit; i++ {
		line := strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
		if m := mdHeadingRe.FindStringSubmatch(line); m != nil {
			return compactSpace(m[1])
		}
	}
	return ""
}

// titleScanLines 是 titleFromBody 的扫描窗口（行）。
//
// 30 行：frontmatter 最多几行、空行与引用块几行，标题通常就在这个范围内。
const titleScanLines = 30

// stripBOM 去掉 UTF-8 BOM。
//
// 为什么必须剥：带 BOM 的文件首字符是 U+FEFF，`^#\s+` 这个行首锚点匹配不上
// 「BOM + # 标题」的第一行 —— 于是标题退化成了文件名。实测一份 Windows 上
// 保存的文档（`\ufeff# M3 第 5 批 验证步骤…`）导入后标题是那段又长又没信息量的
// 文件名，用户报的"标题是乱取的"就是这个。BOM 只该出现在文件头部，故只在
// 解析入口剥一次，正文内部不动。
func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\ufeff")
}

// decodeText 把 .md 原始字节归一成 UTF-8 字符串（第七十轮）。
//
// 用户口径："导入必须可靠且正确，稳定……不能乱码"。而 `string(raw)` 是按
// UTF-8 解读的：GBK/GB18030 编码的 .md（中文 Windows 记事本/老编辑器的
// 默认落盘编码）导入后**整篇乱码** —— 不是"个别字不对"，是全文不可读。
//
// 归一顺序（判定保守，绝不把正确 UTF-8 改坏）：
//   - 合法 UTF-8 → 原样返回（BOM 交给 stripBOM，不做二次处理）；
//   - UTF-16 LE/BE（带 BOM）→ 按 BOM 解码（Windows"Unicode"保存的文档）；
//   - 其余（非法 UTF-8）→ 按 GB18030（GBK/GB2312 的超集）转 UTF-8；
//     结果仍不像文本则**判为二进制、跳过该文件**并记入导入报告。
//
// 【第 28 轮修复】原兜底是 `return string(raw)`。GB18030 解码器对任意字节几乎
// 都返回 err == nil，把 .png/.exe 误当成 .md 拖进来时会解出一片控制字符与
// 替换符，写入一篇**乱码笔记**，报告却显示「创建 1 篇、全部成功」。行业口径
// （Obsidian / Joplin / Notion 导入）是识别不出文本就跳过并明确告知，不留假笔记。
//
// 只作用于**正文文件**（.md）；附件是二进制，不经这里。
func decodeTextOK(raw []byte) (string, bool) {
	if utf8.Valid(raw) {
		return string(raw), true
	}
	// UTF-16 带 BOM：FF FE / FE FF 开头，且整体多半不是合法 UTF-8。
	if len(raw) >= 2 {
		var enc encoding.Encoding
		switch {
		case raw[0] == 0xFF && raw[1] == 0xFE:
			enc = xunicode.UTF16(xunicode.LittleEndian, xunicode.UseBOM)
		case raw[0] == 0xFE && raw[1] == 0xFF:
			enc = xunicode.UTF16(xunicode.BigEndian, xunicode.UseBOM)
		}
		if enc != nil {
			if out, err := enc.NewDecoder().Bytes(raw); err == nil && textLooksSane(string(out)) {
				return string(out), true
			}
		}
	}
	// GB18030 是 GBK/GB2312 的超集：中文 Windows 的"ANSI"文档基本都在其内。
	if out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && textLooksSane(string(out)) {
		return string(out), true
	}
	return "", false
}

// textLooksSane 判定解码结果是否像人写的文本：NUL / 替换符 / 非换行控制符
// 占比超过 5% 就认为这是二进制被误解码。合法 UTF-8 分支不走这里，绝不会把
// 用户正文里偶发的 U+FFFD 当成二进制。
func textLooksSane(s string) bool {
	if s == "" {
		return true
	}
	bad, total := 0, 0
	for _, r := range s {
		total++
		if r == 0 || r == utf8.RuneError || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			bad++
		}
	}
	return bad*20 <= total+1
}

// decodeText 保留单测与内部调用的字符串形态；**导入正文一律改用 decodeTextOK**，
// 以便把「识别不出文本」与「空笔记」区分开。
func decodeText(raw []byte) string {
	s, _ := decodeTextOK(raw)
	return s
}

// compactSpace 把连续空白压成一个空格并去掉首尾空白。
func compactSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
//
// target 是用户显式选择的落点（第四十一轮）：**包内已有文件夹归属时以包内为准**
// （保证"导出 → 导回"等价往返），包内没有归属时（散装 .md、或包内本来就是顶层
// 笔记）才落到 target；target 为 nil 则落顶层。
func createImportedNote(ctx context.Context, d *sql.DB, n *pendingNote, dataDir string,
	target *int64) (bool, error) {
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
		// 第四十一轮：包内没有归属 → 用用户显式选定的落点。
		if fid == nil && target != nil {
			fid = target
		}
		// 显式转 interface{}：typed nil 指针交给 driver 虽也能被转成 NULL，
		// 但依赖驱动内部行为，写出来更明确。
		var folderID interface{}
		if fid != nil {
			folderID = *fid
		}
		// 【第四十轮】手动排序改为视图级：导入的笔记同样不占位置，位置只在
		// 用户显式排序时写入。
		res, err := conn.ExecContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
			                   is_pinned, is_favorite, is_archived,
			                   word_count, created_at, updated_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.uid, n.title, n.body, strings.Join(n.aliases, " "), string(metaJSON),
			folderID, boolInt(n.isPinned), boolInt(n.isFav), boolInt(n.isArch),
			codePoints(n.body), n.created, n.updated)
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
				res, err = conn.ExecContext(ctx,
					`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
					                   is_pinned, is_favorite, is_archived,
					                   word_count, created_at, updated_at)
					 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					n.uid, n.title, n.body, strings.Join(n.aliases, " "), string(metaJSON),
					folderID, boolInt(n.isPinned), boolInt(n.isFav), boolInt(n.isArch),
					codePoints(n.body), n.created, n.updated)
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

// restoreExportStructure 按 metadata.json 补齐目录树与标签颜色（5.11.2 第 2 步）。
//
// 导出侧 5.11.1 会把**全部**文件夹（含空文件夹）与标签颜色写进包，导入侧旧实现
// 却只按每篇笔记的 folder 路径逐级建夹、ensureTag 一律写 NULL 颜色 —— 于是
// 「没有笔记的空文件夹」与「标签颜色」在导出 → 回导往返里静默消失。
//
// 颜色只补空值：本地用户手工设过的颜色优先，不被导入包覆盖（个人软件里
// 本地偏好应当胜过来历不明的旧包）。整个过程一个短事务，与 fts 开关无关。
func restoreExportStructure(ctx context.Context, d *sql.DB, meta *ExportMeta, now string) error {
	if meta == nil {
		return nil
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		for _, f := range meta.Folders {
			if strings.TrimSpace(f.Path) == "" {
				continue
			}
			if _, err := ensureFolderPath(ctx, conn, f.Path, now); err != nil {
				return err
			}
		}
		for _, t := range meta.Tags {
			name := strings.TrimSpace(t.Name)
			if name == "" || t.Color == "" {
				continue
			}
			id, err := ensureTag(ctx, conn, name, now)
			if err != nil {
				continue
			}
			if _, err := conn.ExecContext(ctx,
				`UPDATE tags SET color = ? WHERE id = ? AND (color IS NULL OR color = '')`,
				t.Color, id); err != nil {
				return err
			}
		}
		return nil
	})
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
	url      string // 正文里的原始写法（报告与失败清单用）
	openPath string // 归一化后的包内路径（来源差异在这里收口，仅 resRelative 有意义）
	kind     resKind
	embedded bool // 是否嵌入语法 `![]()`（决定"普通超链接算不算资源"）
	urlStart int
	urlEnd   int
}

// mdURL 是正文中一个 Markdown 链接的 URL 段位置。
type mdURL struct {
	start, end int
	url        string
	embedded   bool
}

// scanMarkdownURLs 扫描正文里的 Markdown 链接 URL 段（**先剔除代码**）。
//
// 只返回 URL 段的偏移：改写只替换 URL，语法形态（![]()、title）一律不动（5.11.3）。
//
// 【第四十三轮】同时判定 **`![]()` 嵌入** 与 **`[]()` 普通链接**。
//
// 原来不区分，导致 `[参考文档](https://example.com)` 这种**网页超链接**在
// `assetPolicy=import` 下被下载成附件、正文 URL 被改写成 /api/attachments/…：
// 链接从"可以点的网页"变成"一个网页文件"，既改正文又改变语义。行业口径
// （Obsidian / Joplin / Notion 的导入器）只把**附件引用**搬进来，普通超链接
// 一律原样保留 —— 那是内容的一部分。
func scanMarkdownURLs(content string) []mdURL {
	scan := stripCode(content)
	var out []mdURL
	for i := 0; i < len(scan)-1; i++ {
		if scan[i] != ']' || scan[i+1] != '(' {
			continue
		}
		embedded := isEmbedPrefix(scan, i)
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
			out = append(out, mdURL{start, j, scan[start:j], embedded})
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
		out = append(out, mdURL{start, j, scan[start:j], embedded})
		i = j
	}
	return out
}

// 【第十七轮 · B4】HTML 资源引用扫描。
//
// scanMarkdownURLs 只认 GFM ](...)；而前端渲染 html:false，正文里的
// <img src> / <a href> 既不本地化、也不渲染，只剩一行源码文本且报告不提示。
// 这里把 HTML 里的 URL 段找出来，交给 collectResources 走与 ![]() 相同的
// classifyURL → 本地化 → 改写为 /api/attachments/<uid>/content 路径。
// 改写只替换 URL 本身（偏移指向属性值内部），其余 HTML 结构原样保留。
var htmlTagRe = regexp.MustCompile(`(?i)<(?:img|a)\b[^>]*>`)

// htmlAttrRe 在标签内找 src= / href= 的值：引号可单可双、也可不带引号，
// 属性顺序任意。捕获组用于定位"值"的字节偏移（而非整段标签）。
var htmlAttrRe = regexp.MustCompile(`(?i)(?:^|\s)(src|href)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// scanHTMLURLs 提取 HTML <img src> / <a href> 的资源 URL 段（**先剔除代码**）。
//
// 与 scanMarkdownURLs 同口径：src 视为嵌入（同 ![]()，一律尝试本地化），
// href 视为普通链接（同 []()，只有指向包内资源文件的才落盘）—— 网页超链接
// 是正文、原样保留，避免被改成附件文件。stripCode 的 blankOut 是等长替换，
// 因此这里得到的偏移与原正文一致，可直接用于只替换 URL 的回写。
func scanHTMLURLs(content string) []mdURL {
	scan := stripCode(content)
	var out []mdURL
	for _, tag := range htmlTagRe.FindAllStringIndex(scan, -1) {
		tagBody := scan[tag[0]:tag[1]]
		base := tag[0]
		for _, a := range htmlAttrRe.FindAllStringSubmatchIndex(tagBody, -1) {
			name := strings.ToLower(tagBody[a[2]:a[3]])
			var vs, ve int
			switch {
			case a[4] >= 0: // 双引号值
				vs, ve = a[4], a[5]
			case a[6] >= 0: // 单引号值
				vs, ve = a[6], a[7]
			case a[8] >= 0: // 无引号值
				vs, ve = a[8], a[9]
			default:
				continue
			}
			if ve <= vs {
				continue
			}
			out = append(out, mdURL{
				start: base + vs, end: base + ve,
				url: tagBody[vs:ve], embedded: name == "src",
			})
		}
	}
	return out
}

// 【第 29 轮】GFM 参考式链接定义的 URL 段。
//
// `[pic]: ../attachments/<uid>.png` + `![图][pic]` 是标准 GFM，本系统 portable
// 导出会把内联链接改写成 ../attachments/…，但旧扫描器只认 `](`，于是：
//
//	· 导出侧：定义行里的 /api/attachments/<uid>/content 原样带进包 → 离线必裂；
//	· 导入侧：包内 ../attachments/<uid>.png 也不本地化 → 回导必裂。
//
// 两端必须共用同一个扫描器，口径与 scanMarkdownURLs / scanHTMLURLs 一致：
// 先剔代码、只返回 URL 段的等长偏移，由调用方决定改写或本地化。
//
// 保守边界：定义行一律按「普通链接」处理（embedded=false），因此 collectResources
// 只搬带资源扩展名的包内相对路径；网页超链接、/api/… 内部端点都不碰。
var refDefRe = regexp.MustCompile(`(?m)^[ \t]{0,3}\[([^\]\n]+)\]:[ \t]*(<[^>\n]*>|[^\s]+)`)

func scanRefDefURLs(content string) []mdURL {
	scan := stripCode(content)
	var out []mdURL
	for _, m := range refDefRe.FindAllStringSubmatchIndex(scan, -1) {
		if strings.TrimSpace(scan[m[2]:m[3]]) == "" {
			continue
		}
		vs, ve := m[4], m[5]
		raw := scan[vs:ve]
		if len(raw) >= 2 && raw[0] == '<' && raw[len(raw)-1] == '>' {
			vs, ve = vs+1, ve-1
			raw = raw[1 : len(raw)-1]
		}
		if ve <= vs {
			continue
		}
		out = append(out, mdURL{start: vs, end: ve, url: raw, embedded: false})
	}
	return out
}

// isEmbedPrefix 判断 `]` 前的链接是否带 `!`（即 `![alt](url)` 嵌入语法）。
//
// 往前找最近的 `[`：若它前面紧邻 `!` 就是嵌入。找不到对应 `[` 时按普通链接处理
// （保守方向：宁可少搬一个资源，也不要把正文里的超链接改成附件）。
func isEmbedPrefix(scan string, close int) bool {
	for k := close - 1; k >= 0; k-- {
		switch scan[k] {
		case '[':
			return k > 0 && scan[k-1] == '!'
		case ']', '(', ')', '\n':
			return false
		}
	}
	return false
}

// assetExts 是「普通链接也要当资源搬」的扩展名白名单。
//
// 只在**非嵌入**语法上用它：`[说明书](files/a.pdf)` 是资源引用（不落盘就 404），
// 而 `[另一篇笔记](./b.md)` 是笔记间链接，不是资源。md 故意不在表里。
var assetExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true,
	"avif": true, "bmp": true, "ico": true, "tiff": true,
	"pdf": true, "txt": true, "csv": true,
	"mp3": true, "wav": true, "ogg": true, "m4a": true, "flac": true,
	"mp4": true, "webm": true, "mov": true,
	"doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true,
	"zip": true, "7z": true, "rar": true, "epub": true, "json": true,
}

// hasAssetExt 看 URL 的扩展名是否属于资源白名单（忽略 query / fragment）。
func hasAssetExt(u string) bool {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(u), "."))
	return assetExts[ext]
}

var winAbsRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// schemeRe 匹配 URI scheme（`mailto:`、`tel:` 等单冒号形式）。
//
// 【第六十轮】用于 classifyURL 把"协议前缀"与"相对资源路径"分开。限定首字符
// 必须是字母，避免把 `a:b.png` 之外的普通相对路径误判（相对路径里出现冒号
// 本就是歧义写法，保守归为"非资源"）。
var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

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
		return resOther // ftp:// 等，不处理
	}
	// 【第六十轮】单冒号 scheme（`mailto:`、`tel:`、`git:`）同样不是资源路径。
	//
	// 原判断只认 `://`，`mailto:a@b.c` 会落到 resRelative —— 注释里写
	// "mailto 等不处理"却没真拦住。它在 `[]()` 普通链接里因无资源扩展名而被
	// 跳过，尚不致命；但分类本身错了，且 `![x](mailto:…)` 这类畸形嵌入会去
	// 按相对路径找文件。`C:/x` 已由前面的 winAbsRe 拦下，不会误入这里。
	if schemeRe.MatchString(u) {
		return resOther
	}
	return resRelative
}

// normalizeAssetPath 把**来源软件的链接写法**归一化成包内路径。
//
// 各家的导出格式差异是客观事实，不是口味问题（第四十三轮）：
//
//	· Joplin 的 Markdown 导出把附件放在 `resources/`，正文里写成 `:/<32位id>.png`
//	  —— 直接拿去 Open 必然"包内未找到"；
//	· Notion 导出的图片是 `Untitled%20Page/image.png`（URL 编码 + 带空格的目录）；
//	· Obsidian / Typora 多用相对路径，但 `%20` 同样会出现。
//
// 只做**路径层面的解码与前缀映射**，不改内容、不猜语义。
func normalizeAssetPath(u, source string) string {
	// 查询串 / 锚点不属于文件名（`a.png?v=2` 直接 Open 会找不到）。
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if source == "joplin" && strings.HasPrefix(u, ":/") {
		u = "resources/" + strings.TrimPrefix(u, ":/")
	}
	if dec, err := url.PathUnescape(u); err == nil {
		u = dec
	}
	// Notion 有时写 `./a/b.png`，与包内 `a/b.png` 是同一条。
	u = strings.TrimPrefix(u, "./")
	return u
}

// collectResources 扫描全部导入笔记的正文，收集待处理资源。
//
// 【第四十三轮】两条新规则（都是为了"少改正文、别改错东西"）：
//  1. **非嵌入语法只搬本地资源文件**：`[参考文档](https://…)` 是超链接，不是资源，
//     原样保留；`[说明书](files/a.pdf)` 扩展名在资源白名单内才搬。
//  2. 路径按来源归一化（见 normalizeAssetPath）。
func collectResources(notes []*pendingNote, src *importSource, source string) []resource {
	var out []resource
	for _, n := range notes {
		// B4：Markdown 与 HTML 两类资源引用一并扫描，共用下面同一套分类 / 本地化。
		urls := scanMarkdownURLs(n.body)
		urls = append(urls, scanHTMLURLs(n.body)...)
		// 第 29 轮：参考式定义 `[pic]: ../attachments/<uid>.png` 也是链接 URL 段，
		// portable 包回导时必须和内联链接一样本地化，否则留下一条死链。
		urls = append(urls, scanRefDefURLs(n.body)...)
		for _, u := range urls {
			k := classifyURL(u.url)
			if k == resOther || k == resInternal {
				continue
			}
			openPath := ""
			if k == resRelative {
				openPath = normalizeAssetPath(u.url, source)
			}
			if !u.embedded {
				// 普通链接（无 `!`）：只有"指向包内资源文件"的才算附件。
				// 外链、绝对路径、笔记间链接一律**不碰**——它们本来就是正文。
				if k != resRelative || !hasAssetExt(openPath) {
					continue
				}
			}
			out = append(out, resource{note: n, url: u.url, openPath: openPath, kind: k,
				embedded: u.embedded, urlStart: u.start, urlEnd: u.end})
		}
	}
	return out
}

// collectRemoteURLs 挑出需要**联网下载或解码**的资源 URL（5.11.3）。
//
// 策略语义是三档干预强度的阶梯：`local` 只处理随包 / 随选资源与 `data:` URI，
// **外链保持不动、不联网**；只有 `import` 才额外下载外链。旧实现把 resHTTP
// 无条件塞给 downloadAll，于是选了「不联网」的用户仍会发出 N 个 HTTP 请求
// （每项最长 15 s），而报告里完全看不出来。过滤放在**编排入口**，让
// "不联网"成为可单测断言的客观事实，而不是靠下游分支碰巧跳过。
func collectRemoteURLs(res []resource, policy string) []string {
	out := make([]string, 0)
	for _, r := range res {
		switch r.kind {
		case resData:
			out = append(out, r.url)
		case resHTTP:
			if policy == "import" {
				out = append(out, r.url)
			}
		}
	}
	return out
}

// 【第十七轮 · B4 / 第 29 轮修订】未能本地化的资源引用告警。
//
// srcset 仍不纳入本地化；参考式 `[a]: url` 自第 29 轮起已由 scanRefDefURLs
// 交给 collectResources 按普通链接规则处理（指向包内资源文件才搬）。
// 这里只统计**最终正文里仍然指向资源文件**的残留，绝不静默。
var (
	htmlSrcsetRe = regexp.MustCompile(`(?i)\bsrcset\s*=`)
	htmlRefDefRe = regexp.MustCompile(`(?im)^[ \t]{0,3}\[[^\]\n]+\]:[ \t]*(\S+)`)
)

// htmlResourceWarnings 汇总正文里 HTML 资源引用相关的告警，由 run 写入报告。
//
// 两条口径刻意都保守、不夸大效果：
//  1. <img src>/<a href> 已按 ![]() 同一套规则**尝试**本地化，能本地化的附件
//     已吸入、URL 改写为 /api/attachments/…；但前端 html:false，<img> 仍不
//     会渲染成图片（呈现为源码文本）—— 数据不丢、但不承诺"图片显示正常"。
//  2. srcset，以及因策略 / 包内缺文件而未能本地化的参考式链接：URL 保持原样，
//     需手动改写后重导。
func htmlResourceWarnings(notes []*pendingNote) []string {
	localized, leftover := 0, 0
	for _, n := range notes {
		scan := stripCode(n.body)
		localized += len(scanHTMLURLs(n.body))
		leftover += len(htmlSrcsetRe.FindAllStringIndex(scan, -1))
		// 统计最终正文里**仍指向资源文件**的参考式定义：本地化成功后它已变成
		// /api/attachments/<uid>/content（无资源扩展名），不应再告警。
		// 也避免把 [ref]: https://… 这类普通网页链接误报成"资源引用"。
		for _, m := range htmlRefDefRe.FindAllStringSubmatch(scan, -1) {
			if hasAssetExt(strings.Trim(m[1], "<>")) {
				leftover++
			}
		}
	}
	var warnings []string
	if localized > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"检测到 %d 处 HTML 资源引用（<img src> / <a href>）：已按与 ![]() 相同的规则尝试本地化，能本地化的附件已吸入、URL 改写为 /api/attachments/…；注意前端渲染 html:false，这些 <img> 仍不会显示为图片（以源码文本呈现），数据未丢失但不要期待图片直接显示。需要正常显示请改写为 Markdown 图片语法 ![]()",
			localized))
	}
	if leftover > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"检测到 %d 处未能本地化的资源引用（srcset / 参考式 [a]: url 等）：这些引用仍保持原 URL，可能无法正常访问，请手动改为 ![]() 或 <img src=\"…\"> 后重导",
			leftover))
	}
	return warnings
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
			rel, err := resolveRelative(base, r.openPath)
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = err.Error()
				continue
			}
			/*
			 * 【第七十轮】相对引用的解析是**三级回落**，而不是只认"笔记目录 + 路径"。
			 *
			 * 原实现只做 `resolveRelative(笔记目录, 路径)` 一次精确匹配。对 GFM
			 * （Typora / 本系统导出）够用，但两家行业来源的语义不是这样：
			 *   · Obsidian 的 `![[img.png]]` 是**全库按文件名**解析（附件通常集中在
			 *     attachments/ 子目录，正文里不写路径）—— 只按笔记目录找，图片
			 *     全部"未找到"，正文链接一个都改写不了；
			 *   · Obsidian 的 `![[folder/img.png]]` 又是**库根相对**，不是笔记相对。
			 * Joplin 的 `:/id` 与 Notion 的 `%20` 路径已在 normalizeAssetPath 映射好，
			 * 不受影响。
			 *
			 * 回落顺序（前一级命中即停，绝不越过"精确"去猜）：
			 *   ① 笔记目录相对（GFM 标准语义）；
			 *   ② 包根相对（Obsidian 带目录的写法）；
			 *   ③ 唯一基名全包查找（Obsidian 只写文件名的写法；同名多义**不猜**，
			 *      报"无法确定"，与 openLoose 的基名无歧义口径一致）。
			 */
			rc, size, err := src.Open(rel)
			if err != nil && r.openPath != rel {
				rc, size, err = src.Open(r.openPath)
			}
			if err != nil {
				rc, size, err = src.openByBase(path.Base(r.openPath))
			}
			if err != nil {
				st.KeptOriginal++
				failed[r.url] = err.Error()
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
				// 【第四十三轮】**策略性跳过不是失败**。
				//
				// 原来这里往 failed 里塞「assetPolicy=local，外链保持不动」，
				// 于是用户在"只收录本地资源"档下会看到一屏"失败清单"，
				// 而实际上一切按他选的做了。失败清单只应装**真出问题**的条目，
				// 否则它就不值得读。
				st.KeptOriginal++
				st.SkippedExternal++
				continue
			}
			res, ok := got[r.url]
			if !ok {
				// B10：HTTP 侧同样有前缀去重键的问题（短 URL 前 64 字符相同）。
				st.KeptOriginal++
				failed[r.url] = "资源下载结果缺失（去重键冲突）"
				continue
			}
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
			res, ok := got[r.url]
			if !ok {
				// B10：去重键撞车 / 结果缺失时不能拿零值 assetResult 去 os.Open("")，
				// 否则报出误导性的「读取解码结果失败」。
				st.KeptOriginal++
				failed[r.url] = "资源下载结果缺失（去重键冲突）"
				continue
			}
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
	// 【第二十四轮】导入是**后台任务**，笔记在第一趟就已可见。客户端此刻打开
	// 编辑器拿到旧 version，一次普通 PUT 会把资源本地化 / uid 改号后的正文
	// 静默覆盖（CAS 通过、UI 还显示"已保存"）。与项目里其余旁路写同口径：
	// 改 content 就必须递增 version；updated_at 仍保留导入包内的原时间。
	if _, err := d.ExecContext(ctx,
		`UPDATE notes SET content = ?, word_count = ?, version = version + 1 WHERE id = ?`,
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
		// 【第二十四轮】附件链接两种形态统一走共用出口：只认 /api/… 时，
		// 包内正文里的 attachment://<旧uid> 在 uid 冲突改号后仍指向旧附件
		// （可能是别的笔记的图，或根本不存在）—— 重复导入同一导出包时必现。
		body = rewriteBodyAttachmentLinks(body, uidMap)
		for old, neu := range uidMap {
			if old == "" || neu == "" || old == neu {
				continue
			}
			body = strings.ReplaceAll(body, "/note/"+old, "/note/"+neu)
		}
	}
	now := NowISO()
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if body != n.body {
			// 同 rewriteNoteAssets：旁路写必须递增 version（防跨设备静默覆盖）。
			if _, err := conn.ExecContext(ctx,
				`UPDATE notes SET content = ?, word_count = ?, version = version + 1 WHERE id = ?`,
				body, codePoints(body), n.noteID); err != nil {
				return err
			}
			n.body = body
		}
		// 【第十七轮 · B5】uid 冲突改号时，同一事务里同步重映射 metadata：
		// cover 存裸附件 uid、imageSizes 以附件 uid 为键，只改 content 会让
		// 封面与尺寸偏好失效。uidMap（本函数参数）同时含笔记与附件 uid 映射。
		if err := remapImportedNoteMetadata(ctx, conn, n.noteID, uidMap); err != nil {
			return err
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

// remapImportedNoteMetadata 在链接重写事务内读取并按需回写 metadata（B5）。
//
// 只有 remapImportMetadata 判定"确实发生变化"时才 UPDATE，避免每篇都做一次
// 无谓写；解析失败 / 无映射一律不动，未知字段不丢失。
func remapImportedNoteMetadata(ctx context.Context, conn *sql.Conn, noteID int64,
	uidMap map[string]string) error {
	if len(uidMap) == 0 {
		return nil
	}
	var meta string
	if err := conn.QueryRowContext(ctx,
		`SELECT COALESCE(metadata, '{}') FROM notes WHERE id = ?`, noteID).
		Scan(&meta); err != nil {
		return err
	}
	next, changed := remapImportMetadata(meta, uidMap)
	if !changed {
		return nil
	}
	// 【第二十四轮】改的是 metadata（cover / imageSizes 的 uid 重映射），
	// 同样属于"只改旁路字段"的写 —— 不递增 version 会让旧 version 的 PUT
	// 把封面 / 尺寸偏好静默改回去（第 17 轮 A7 已把其余端点统一过口径）。
	_, err := conn.ExecContext(ctx,
		`UPDATE notes SET metadata = ?, version = version + 1 WHERE id = ?`, next, noteID)
	return err
}

// remapImportMetadata 按 uidMap 重映射 metadata 里的附件 uid（B5）：
//   - cover：字符串标量，存**裸 uid**（兼容历史整条路径写法），换成新 uid；
//   - imageSizes：以附件 uid 为**键**，键换成新 uid、值不动。
//
// 用 map[string]any 解码，保证 icon / frontmatterRaw / 自定义字段等未知字段
// 不丢失；changed=false 时不回写，避免全表无谓写。解析失败一律原样返回，
// metadata 非法不应让整篇链接重写失败。
func remapImportMetadata(meta string, uidMap map[string]string) (string, bool) {
	if len(uidMap) == 0 {
		return meta, false
	}
	if s := strings.TrimSpace(meta); s == "" || s == "null" {
		return meta, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		return meta, false
	}
	changed := false
	// cover：取其中的附件 uid 再替换，保持值原有的形态（裸 uid 或整条路径）。
	if s, ok := m["cover"].(string); ok && s != "" {
		old := s
		if i := strings.Index(s, "/api/attachments/"); i >= 0 {
			rest := s[i+len("/api/attachments/"):]
			if j := strings.IndexByte(rest, '/'); j >= 0 {
				rest = rest[:j]
			}
			old = rest
		}
		// 外链 / 带结构的值不是附件 uid，不动（与 coverService 的判定一致）。
		if !strings.ContainsAny(old, "/:?#") {
			if nu, exists := uidMap[old]; exists && nu != old {
				m["cover"] = strings.ReplaceAll(s, old, nu)
				changed = true
			}
		}
	}
	// imageSizes：以附件 uid 为键，键改新 uid、值原样搬。
	if obj, ok := m["imageSizes"].(map[string]any); ok {
		next := make(map[string]any, len(obj))
		sizeChanged := false
		for k, v := range obj {
			if nu, exists := uidMap[k]; exists && nu != k {
				next[nu] = v
				sizeChanged = true
			} else {
				next[k] = v
			}
		}
		if sizeChanged {
			m["imageSizes"] = next
			changed = true
		}
	}
	if !changed {
		return meta, false
	}
	out, err := json.Marshal(m)
	if err != nil {
		return meta, false
	}
	return string(out), true
}
