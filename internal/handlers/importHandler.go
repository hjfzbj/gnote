package handlers

import (
	"database/sql"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// MaxImportBytes 是单次导入的请求体上界。
//
// 方案书 3.3 只定了"文件数 ≤ 2000 / 资源数 ≤ 2000"，**没有**定导入包的字节上限。
// 但 multipart 解析必须有一个上界，否则一个几十 GB 的上传会直接把磁盘写满
// （导入包先落盘再解析，这是 5.11.3.4 的既定流程）。512 MB 对"含附件的全量导出包"
// 有充足余量，同时把异常输入挡在外面。
//
// 【第十七轮 · B3】注意它只约束**压缩后 / 上传体**的字节：ZIP 内单个 .md
// 解压后可以是压缩体的几十倍（解压炸弹），散装 .md 读进内存也无单文件上限。
// 解压后的单条目 8 MiB 上限与 ZIP 总条目数上限由 services 包在解析阶段兜底
// （见 importService.go 的 maxImportEntryBytes / maxImportZipEntries），
// 不要把这里当成"解压后也有界"。
const MaxImportBytes = 512 << 20

// ImportHandler 是 5.11 的导入端点。
type ImportHandler struct {
	db      *sql.DB
	dataDir string
}

// NewImportHandler 构造导入 handler。
func NewImportHandler(d *sql.DB, dataDir string) *ImportHandler {
	return &ImportHandler{db: d, dataDir: dataDir}
}

// Create 是 POST /api/import（6.5）。
//
// 接受 **ZIP 或若干 .md**（散装上传）。散装时还可以同时上传正文引用的资源文件
// （图片等），由 services.loadImportSource 登记为可引用资源，与 ZIP 内资源走
// 同一套落盘 / 去重 / 改写逻辑（第四十轮）。
// 字段名不限 —— 前端可能用 `file` 也可能用 `files`，逐个遍历 form.File 比绑定
// 固定字段名更稳，且不需要为此约定一套名字。
func (h *ImportHandler) Create(c *gin.Context) {
	policyRaw := firstNonEmpty(c.Query("assetPolicy"), c.PostForm("assetPolicy"))
	cleanupRaw := firstNonEmpty(c.Query("cleanup"), c.PostForm("cleanup"))
	policy, ae := services.ParseAssetPolicy(policyRaw)
	if ae != nil {
		WriteError(c, ae)
		return
	}
	cleanup, ae := services.ParseCleanup(cleanupRaw)
	if ae != nil {
		WriteError(c, ae)
		return
	}
	// 第四十一轮：导入落点与"正文 #标签"开关。
	//
	// folderId：散装 .md 导入到哪个文件夹（空 = 落顶层，即收件箱里"无归属"那档）。
	// 行业口径：Apple Notes 先选文件夹再 File → Import，Joplin 导入到当前选中笔记本；
	// 本系统原来**只有收件箱一个可能**，且界面上不提示，用户只能事后一辆辆搬。
	inlineTags, ae := services.ParseInlineTags(firstNonEmpty(c.Query("inlineTags"), c.PostForm("inlineTags")))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	targetFolder, ae := services.ParseTargetFolderID(c.Request.Context(), h.db,
		firstNonEmpty(c.Query("folderId"), c.PostForm("folderId")))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	// 【第四十三轮】来源笔记软件 + frontmatter 处置方式。
	//
	// source 不改变解析规则，只做**资源链接归一化 + 报告回显**（Joplin 的
	// `:/<id>.png`、Notion 的 `Untitled%20Page/…`）。frontmatter=keep 时正文里
	// 的 YAML 一个字不动；缺省 strip：剥离正文但整段原文存进 metadata.frontmatterRaw。
	src, ae := services.ParseImportSource(firstNonEmpty(c.Query("source"), c.PostForm("source")))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	keepFM, ae := services.ParseKeepFrontmatter(
		firstNonEmpty(c.Query("frontmatter"), c.PostForm("frontmatter")))
	if ae != nil {
		WriteError(c, ae)
		return
	}

	form, err := c.MultipartForm()
	if err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求必须是 multipart/form-data"))
		return
	}
	// RemoveAll 清理 Go 自己spool 出来的临时文件（> 32 MB 的文件会落系统临时目录）。
	//
	// 用闭包包一层而不是 `defer form.RemoveAll()`：后者的返回值会被 errcheck 判为
	// 未检查。全项目对 Close / RemoveAll 一律用 `defer func() { _ = x() }()`
	// （见 attachmentService.go、db/verify.go），保持一致。
	defer func() { _ = form.RemoveAll() }()

	// total 由 spoolUploads 内部按 MaxImportBytes 逐段判定，此处无需再用。
	refs, _, ferr := spoolUploads(form)
	if ferr != nil {
		WriteError(c, ferr)
		return
	}
	if len(refs) == 0 {
		WriteError(c, apierr.New(apierr.InvalidArgument, "没有上传任何文件"))
		return
	}

	tmpDir, err := os.MkdirTemp("", "notes-import-")
	if err != nil {
		WriteError(c, apierr.New(apierr.Internal, "无法创建临时目录"))
		return
	}
	// 把上传物挪进本次导入专属的临时目录：导入结束后**由任务自己**统一清理，
	// 避免出现"任务还在跑、文件已被删"或"任务异常退出、文件永远留着"。
	moved := make([]services.ImportFileRef, 0, len(refs))
	for _, r := range refs {
		dst := filepath.Join(tmpDir, sanitizeTempName(r.Name))
		/*
		 * 【第五十九轮】同名上传物不再互相覆盖。
		 *
		 * dst 原先只按**文件基本名**拼：同时拖入 `a/note.md` 与 `b/note.md`
		 * 时（浏览器只给文件名，两者都叫 note.md），第二次 os.Rename 会直接
		 * 覆盖第一次已经挪好的文件 —— 两篇笔记只剩一篇，而报告里的数目
		 * 完全正常，没有任何异常可查。这是"因为一个普通操作就少一篇"的典型。
		 * 重名时加序号后缀，**逻辑名 Name 保持原样**，报告里仍能认出是哪一篇。
		 */
		if _, statErr := os.Stat(dst); statErr == nil {
			ext := filepath.Ext(dst)
			stem := strings.TrimSuffix(dst, ext)
			for i := 2; ; i++ {
				cand := fmt.Sprintf("%s-%d%s", stem, i, ext)
				if _, e := os.Stat(cand); e != nil {
					dst = cand
					break
				}
			}
		}
		if err := os.Rename(r.Path, dst); err != nil {
			continue
		}
		moved = append(moved, services.ImportFileRef{
			Name: r.Name, Path: dst, ModTime: r.ModTime})
	}
	if len(moved) == 0 {
		_ = os.RemoveAll(tmpDir)
		WriteError(c, apierr.New(apierr.Internal, "无法处理上传文件"))
		return
	}

	jobID, startErr := services.StartImport(c.Request.Context(), h.db, services.ImportParams{
		DataDir:         h.dataDir,
		AssetPolicy:     policy,
		Cleanup:         cleanup,
		TempDir:         tmpDir,
		Files:           moved,
		TargetFolderID:  targetFolder,
		InlineTags:      inlineTags,
		Source:          src,
		KeepFrontmatter: keepFM,
	})
	if startErr != nil {
		// 互斥拒绝时上传物已落盘：必须清掉本次专属临时目录，否则每次被拒都会
		// 在系统临时目录留下一份完整上传包。
		_ = os.RemoveAll(tmpDir)
		WriteError(c, startErr)
		return
	}
	c.JSON(http.StatusAccepted, apierr.DataBody(gin.H{"jobId": jobID}))
}

// Status 是 GET /api/import/:jobId（6.5）。
//
// 进行中时 notes / assets 为 null，只返回 status 与 progress（5.11.3.6）。
func (h *ImportHandler) Status(c *gin.Context) {
	j, ae := services.GetImportJob(c.Param("jobId"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	WriteData(c, j)
}

// Cancel 是 DELETE /api/import/:jobId（6.5）。
//
// **204 只表示取消请求已被接受**，不代表任务已终止：indexing 阶段的 rebuild
// 无法安全中断。前端必须继续轮询直到 status === 'cancelled'。
func (h *ImportHandler) Cancel(c *gin.Context) {
	if ae := services.RequestCancel(c.Param("jobId")); ae != nil {
		WriteError(c, ae)
		return
	}
	WriteNoContent(c)
}

// ── 落盘 ─────────────────────────────────────────────────────────────

// spoolUploads 把 form 里的文件段逐个复制到系统临时目录。
//
// **为什么不直接把 fh.Open() 交给导入任务**：form.RemoveAll() 在本函数返回后
// 就会把 Go 自己 spool 出来的临时文件删掉，而导入是异步的 ——
// 等任务去读时文件已经没了（表现为"导入包不是合法的 ZIP"）。
func spoolUploads(form *multipart.Form) ([]services.ImportFileRef, int64, *apierr.Error) {
	var out []services.ImportFileRef
	var total int64
	for _, files := range form.File {
		for _, fh := range files {
			remaining := MaxImportBytes - total
			src, err := fh.Open()
			if err != nil {
				return nil, 0, apierr.New(apierr.InvalidArgument, "读取上传文件失败")
			}
			tmp, err := os.CreateTemp("", "notes-upload-")
			if err != nil {
				_ = src.Close()
				cleanupRefs(out)
				return nil, 0, apierr.New(apierr.Internal, "无法创建临时文件")
			}
			// 多读 1 字节用于判定超限：读满即说明后面还有内容。
			written, cerr := io.CopyN(tmp, src, remaining+1)
			_ = src.Close()
			_ = tmp.Close()
			if cerr != nil && cerr != io.EOF {
				_ = os.Remove(tmp.Name())
				cleanupRefs(out)
				return nil, 0, apierr.New(apierr.InvalidArgument, "读取上传文件失败")
			}
			if written > remaining {
				_ = os.Remove(tmp.Name())
				cleanupRefs(out)
				return nil, 0, apierr.New(apierr.InvalidArgument, "导入包过大，请分批导入")
			}
			total += written
			out = append(out, services.ImportFileRef{
				Name: filepath.Base(fh.Filename),
				Path: tmp.Name(),
				// 浏览器上传**不会**可靠地带上文件 mtime（multipart 没有该字段），
				// 因此散装 .md 的 created_at 只能用上传时刻作为最佳猜测（5.11.2）。
				ModTime: time.Now(),
			})
		}
	}
	return out, total, nil
}

func cleanupRefs(refs []services.ImportFileRef) {
	for _, r := range refs {
		_ = os.Remove(r.Path)
	}
}

// sanitizeTempName 只保留文件名主干，避免把客户端给的路径带进临时目录。
func sanitizeTempName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." {
		return "upload"
	}
	return name
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
