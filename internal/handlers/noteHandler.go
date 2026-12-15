package handlers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// NoteHandler 是 6.2 的笔记端点。
type NoteHandler struct {
	db *sql.DB
}

// NewNoteHandler 构造处理器。
func NewNoteHandler(d *sql.DB) *NoteHandler { return &NoteHandler{db: d} }

// maxNoteUpdateBytes 是 PUT /api/notes/:uid 请求体的服务端上界（B6）。
//
// 前端虽有 512 KiB/篇的限制，但那是客户端校验、可绕过；没有服务端上限时，
// 超大正文会一次性写 notes + note_versions + FTS + tasks，成倍放大写入压力。
// 取 8 MiB，与导入包单条目解压上限（services.maxImportEntryBytes）同量级，
// 便于统一口径；超限让 ShouldBindJSON 自然失败、复用现有 400 响应。
const maxNoteUpdateBytes = 8 << 20

// ── 路由注册顺序（不要调换）─────────────────────────────────────────
//
// 6.2 的路径表里 /api/notes/ 这一层同时有静态段与参数段：
// `trash` / `batch` / `merge` 与 `:uid` 并列。gin 的路由树要求**静态子节点先于
// 通配子节点注册**（反之会 panic "conflicts with existing wildcard"），
// 因此 router.go 里这几个静态路由必须排在 `notes.GET("/:uid", ...)` 之前。
//
// 这一点已由 M2.0/M2.1 实测验证：`/api/folders/tree`（静态）与
// `/api/folders/:id/path`（参数）就是同样的混排，运行正常。

// List 是 GET /api/notes（游标分页）。
// listParamsFromQuery 从查询参数构造 ListParams。
//
// 【第四十轮】提取为独立函数：手动排序端点要用**同一套收窄条件**推导视图标识并
// 校验邻居是否属于当前视图，与 List 各解析一份必然漂移。
func listParamsFromQuery(c *gin.Context) (services.ListParams, *apierr.Error) {
	sortKey, ae := services.ParseSort(c.Query("sort"))
	if ae != nil {
		return services.ListParams{}, ae
	}
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		return services.ListParams{}, ae
	}
	p := services.ListParams{
		Cursor: c.Query("cursor"),
		Limit:  limit,
		Sort:   sortKey,
		Desc:   services.ParseOrder(c.Query("order")),
		Filter: c.Query("filter"),
		From:   c.Query("from"),
		To:     c.Query("to"),
		// 【第三十七轮】`daily=1`：只要每日笔记（侧边栏「今日笔记」的列表上下文）。
		// 只认 `1`：避免 `daily=false` 被当成 true（Go 里非空字符串即真，是这类
		// 布尔查询参数的经典踩点）。
		Daily: c.Query("daily") == "1",
	}
	if v := c.Query("folderId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return services.ListParams{}, apierr.New(apierr.InvalidArgument, "folderId 必须是整数")
		}
		p.FolderID = &id
	}
	if v := c.Query("tagId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return services.ListParams{}, apierr.New(apierr.InvalidArgument, "tagId 必须是整数")
		}
		p.TagID = &id
	}
	// 【M3 第 4 批 · UI 修复】层级标签的子树命中（5.15.2）。
	// 传的是标签**完整名**（如 `工作/会议`），命中它及其全部子标签。
	if v := strings.TrimSpace(c.Query("tagPrefix")); v != "" {
		p.TagPrefix = v
	}
	// 【第四十轮】视图标识由服务端从收窄条件推导，客户端不传。
	p.ViewKey = services.DeriveViewKey(p)
	return p, nil
}

// List 是 GET /api/notes。
func (h *NoteHandler) List(c *gin.Context) {
	p, ae := listParamsFromQuery(c)
	if ae != nil {
		WriteError(c, ae)
		return
	}
	items, cursor, err := services.ListNotes(c.Request.Context(), h.db, p)
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, cursor))
}

// Create 是 POST /api/notes。
func (h *NoteHandler) Create(c *gin.Context) {
	var req struct {
		Title      string `json:"title"`
		Content    string `json:"content"`
		FolderID   *int64 `json:"folderId"`
		TemplateID *int64 `json:"templateId"`
		UID        string `json:"uid"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	n, err := services.CreateNote(c.Request.Context(), h.db, services.CreateNoteInput{
		Title: req.Title, Content: req.Content, FolderID: req.FolderID,
		TemplateID: req.TemplateID, UID: req.UID,
	}, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteCreated(c, n)
}

// Get 是 GET /api/notes/:uid（响应必须含 deletedAt，6.2）。
func (h *NoteHandler) Get(c *gin.Context) {
	uid := c.Param("uid")
	n, err := services.GetNote(c.Request.Context(), h.db, uid)
	if err != nil {
		WriteError(c, err)
		return
	}
	// ?fields=excerpt 时只返回摘要（4.x 的悬停预览）
	if c.Query("fields") == "excerpt" {
		WriteData(c, gin.H{"uid": n.UID, "title": n.Title,
			"excerpt": services.ExcerptOf(n.Content), "version": n.Version})
		return
	}
	WriteData(c, n)
}

// ListTrash 是 GET /api/notes/trash（5.2.2）。
func (h *NoteHandler) ListTrash(c *gin.Context) {
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	items, cursor, err := services.ListTrash(c.Request.Context(), h.db, limit, c.Query("cursor"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, cursor))
}

// CountTrash 返回回收站总篇数（4.12：清空确认框要写准确数字）。
//
// 独立端点而不是塞进 ListTrash 的响应体：后者走 apierr.NewListBody，
// 前端按 `data` 是数组来解；往里加字段会破坏既有分页契约。
func (h *NoteHandler) CountTrash(c *gin.Context) {
	n, err := services.CountTrash(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, gin.H{"total": n})
}

// Update 是 PUT /api/notes/:uid（乐观锁，3.1）。
func (h *NoteHandler) Update(c *gin.Context) {
	uid := c.Param("uid")
	var req struct {
		Title    string          `json:"title"`
		Content  string          `json:"content"`
		Metadata json.RawMessage `json:"metadata"`
		Version  int             `json:"version"`
	}
	// B6：绑定前包裹请求体大小上限。超限由 MaxBytesReader 报错，ShouldBindJSON
	// 自然失败并走下面现有的 400 响应，不 panic、不吞错。
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxNoteUpdateBytes)
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	/*
	 * 【第五十七轮】1.0 实现红线：改 title / content / metadata 的写接口**必须带
	 * version**。此前只靠"缺省 0 ≠ 库里的 ≥1"间接挡住（结果是 409 版本冲突），
	 * 语义上是反的：客户端漏传字段收到的是"笔记已在其他设备被修改"，会引导用户
	 * 去点冲突弹窗，而不是去修请求。
	 *
	 * 与 `PUT /api/notes/:uid/task-status` 同一口径（那里早已校验 version ≥ 1）。
	 * notes.version 建表默认 1（001_init.sql），故任何真实笔记的 version 都 ≥ 1，
	 * 这条校验不会误伤"版本号恰好是 0"的正常场景 —— 那种版本根本不存在。
	 */
	if req.Version < 1 {
		WriteError(c, apierr.New(apierr.InvalidArgument, "version 必须大于等于 1（1.0 乐观锁红线）"))
		return
	}
	// B8：metadata 必须是 JSON 对象。缺失（nil）表示不更新；显式提交非对象
	// （字符串 / 数字 / 数组 / null）必须拒绝，否则 SetMentionTruncated 会把
	// 反序列化失败的输入归一成 `{}`，表现为"静默清空整篇属性"且 version 照常推进。
	if req.Metadata != nil && !isJSONObject(req.Metadata) {
		WriteError(c, apierr.New(apierr.InvalidArgument, "metadata 必须是 JSON 对象"))
		return
	}
	n, conflict, err := services.UpdateNote(c.Request.Context(), h.db, uid,
		services.UpdateNoteInput{Title: req.Title, Content: req.Content,
			Metadata: req.Metadata, Version: req.Version}, services.NowISO())
	if err != nil {
		if conflict != nil {
			WriteConflict(c, apierr.VersionConflict, "笔记已在其他设备被修改", conflict)
			return
		}
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// isJSONObject 判断原始请求体是否为合法 JSON 对象（首非空白字符为 `{`）。
//
// 只做入口校验，不替代 services.SetMentionTruncated 的读侧兜底：后者防御库里
// 已存在的脏数据，删掉会让 json.Unmarshal 错误冒泡成 500。
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// Trash / Restore 是软删除与恢复。
func (h *NoteHandler) Trash(c *gin.Context) {
	if err := services.TrashNote(c.Request.Context(), h.db, c.Param("uid"), services.NowISO()); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Restore 从回收站恢复。
func (h *NoteHandler) Restore(c *gin.Context) {
	if err := services.RestoreNote(c.Request.Context(), h.db, c.Param("uid")); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// EmptyTrash 是 DELETE /api/notes/trash（5.2.2：清空回收站）。
//
// **必须独立成端点，不得用 batch 代替**：batch 有 ≤ 200 条硬上限，而"清空"语义
// 是"全部"，用 batch 会在超限时静默截断。
func (h *NoteHandler) EmptyTrash(c *gin.Context) {
	n, err := services.EmptyTrash(c.Request.Context(), h.db, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, gin.H{"deleted": n})
}

// DeletePermanent 是 DELETE /api/notes/:uid/permanent。
func (h *NoteHandler) DeletePermanent(c *gin.Context) {
	if err := services.DeletePermanent(c.Request.Context(), h.db, c.Param("uid"), services.NowISO()); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Duplicate 是 POST /api/notes/:uid/duplicate。
func (h *NoteHandler) Duplicate(c *gin.Context) {
	n, err := services.DuplicateNote(c.Request.Context(), h.db, c.Param("uid"), services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteCreated(c, n)
}

// Merge 是 POST /api/notes/merge。
func (h *NoteHandler) Merge(c *gin.Context) {
	var req services.MergeInput
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	n, conflict, err := services.MergeNotes(c.Request.Context(), h.db, req, services.NowISO())
	if err != nil {
		if conflict != nil {
			WriteConflict(c, apierr.VersionConflict, "笔记已在其他设备被修改", conflict)
			return
		}
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// Batch 是 POST /api/notes/batch。
func (h *NoteHandler) Batch(c *gin.Context) {
	var req services.BatchInput
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	res, err := services.BatchNotes(c.Request.Context(), h.db, req, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, res)
}

// SetFlag 是三个开关端点（置顶 / 收藏 / 归档）的共用实现。
//
// body 带 `value` 时是**幂等的设值**；不带时取反（UI 的开关按钮语义）。
func (h *NoteHandler) SetFlag(c *gin.Context, column string) {
	var req struct {
		Value *bool `json:"value"`
	}
	// body 允许为空（取反语义），故解析失败不报错，只忽略
	_ = c.ShouldBindJSON(&req)
	n, err := services.SetFlag(c.Request.Context(), h.db, c.Param("uid"), column, req.Value, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// Pin 置顶。
func (h *NoteHandler) Pin(c *gin.Context) {
	h.SetFlag(c, "is_pinned")
}

// Favorite 收藏。
func (h *NoteHandler) Favorite(c *gin.Context) {
	h.SetFlag(c, "is_favorite")
}

// Archive 归档。
func (h *NoteHandler) Archive(c *gin.Context) {
	h.SetFlag(c, "is_archived")
}

// SetTags 是 PUT /api/notes/:uid/tags（全量覆盖）。
func (h *NoteHandler) SetTags(c *gin.Context) {
	var req struct {
		TagIDs []int64 `json:"tagIds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	id, ok := h.noteID(c)
	if !ok {
		return
	}
	if err := services.SetNoteTags(c.Request.Context(), h.db, id, req.TagIDs); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Move 是 PUT /api/notes/:uid/move。
func (h *NoteHandler) Move(c *gin.Context) {
	var req struct {
		FolderID *int64 `json:"folderId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	n, err := services.MoveNote(c.Request.Context(), h.db, c.Param("uid"), req.FolderID, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// RemoveCover 是 DELETE /api/notes/:uid/cover（第六十八轮）。
//
// 一件事在服务端做完：清 `metadata.cover` + 把不再被正文引用的封面附件标记为
// 待清理。分两个请求做的话，中间失败会停在"封面没了、附件还在"或者更糟的
// "附件没了、正文里的图 404"（判据与理由见 services.RemoveNoteCover）。
func (h *NoteHandler) RemoveCover(c *gin.Context) {
	n, err := services.RemoveNoteCover(c.Request.Context(), h.db, c.Param("uid"), services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// Suggest 是 GET /api/notes/suggest（链接补全，第六十九轮）。
//
// 【为什么不复用 GET /api/notes】那个端点做的是"某个集合的投影"（文件夹 / 标签 /
// 收件箱 + 排序 + 游标分页），补全要的是"全库按标题检索"。用列表端点凑合就是
// 之前那版的做法（拉第一页、本地过滤）—— 第 51 篇之后的笔记永远搜不到。
//
// 也不复用 /api/search：那是 FTS5 全文检索（带 BM25 排序与摘要高亮），对
// "打了两个字就要出候选"来说太重，且分词器对中文子串的行为不是补全要的语义。
func (h *NoteHandler) Suggest(c *gin.Context) {
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	list, err := services.SuggestNotes(c.Request.Context(), h.db, c.Query("q"), limit)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, list)
}

// PropertyKeys 是 GET /api/notes/property-keys（第七十二轮）。
//
// 看板"分组依据"下拉的候选来源。之前那一栏只有写死的 `metadata.status` /
// `metadata.priority` 两项，而属性面板允许加任意键 —— 第三条之后的键在界面上
// **没有任何消费方**（填进去等于扔进黑洞）。候选必须由数据决定，理由与行业
// 对照见 `services.ListPropertyKeys` 的文件头注释。
func (h *NoteHandler) PropertyKeys(c *gin.Context) {
	keys, err := services.ListPropertyKeys(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	// 包一层对象而不是直接返回数组：将来若要加 `truncated`（键太多时截断）
	// 或 `total`，不必改响应形状（数组 → 对象是破坏性变更）。
	WriteData(c, gin.H{"keys": keys})
}

// resolveTitlesBody 是 POST /api/notes/resolve-titles 的请求体。
type resolveTitlesBody struct {
	Titles []string `json:"titles"`
}

// ResolveTitles 是 POST /api/notes/resolve-titles（第六十九轮）。
//
// 预览渲染要把正文里的 `[[标题]]` 变成可点的 `/note/<uid>`，而渲染发生在浏览器、
// 它没有全库标题表。用 POST 而不是 `?titles=a,b,c`：标题里可以有逗号、空格、
// `#`、`&`，拼进 query string 要么被截断要么需要两次编码，是自找的坑。
func (h *NoteHandler) ResolveTitles(c *gin.Context) {
	var body resolveTitlesBody
	if err := c.ShouldBindJSON(&body); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体须为 {\"titles\":[...]}"))
		return
	}
	m, err := services.ResolveTitles(c.Request.Context(), h.db, body.Titles)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, m)
}

// Reorder 是 PUT /api/notes/:uid/reorder（手动排序，第四十轮改为视图级）。
//
// 请求体是**当前列表视图里**目标位置的前后邻居（uid，可空），不是"目标序号"：
// 序号在分页 + 过滤视图下没有稳定含义（"第几篇"会随筛选变化），而"排到 A 和 B
// 之间"是用户在当时屏幕上看到的真实关系。位置由服务端算（中点插入 + 视图内重排），
// 客户端不传位置、也不算位置。
//
// **视图从查询参数推导**（folderId / tagId / filter …，与 GET /api/notes 同一套）：
// 顺序按视图分片存放，在「工作」标签里排的序不会影响「重要」标签。邻居必须属于
// 同一视图，否则 404 —— 宁可报错也不把顺序插到用户看不见的地方。
func (h *NoteHandler) Reorder(c *gin.Context) {
	var req services.ReorderNoteInput
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	p, ae := listParamsFromQuery(c)
	if ae != nil {
		WriteError(c, ae)
		return
	}
	n, err := services.ReorderNoteInView(c.Request.Context(), h.db, p.ViewKey, p, c.Param("uid"), req)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}

// noteID 把 uid 解析成自增 id。
func (h *NoteHandler) noteID(c *gin.Context) (int64, bool) {
	n, err := services.GetNote(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return 0, false
	}
	return n.ID, true
}
