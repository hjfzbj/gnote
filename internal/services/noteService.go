package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 本文件是 5.2（笔记核心功能）的 services 层实现。
//
// 覆盖 M2.2：笔记 CRUD、游标分页列表（5.2.1 / 3.3）、回收站（5.2.2）、
// 乐观锁并发（3.1）、复制 / 合并 / 批量操作。

// ── 数据结构 ─────────────────────────────────────────────────────────

// TagRef 是笔记上挂载的标签的轻量引用（列表与详情共用）。
type TagRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// NoteListItem 是 5.2.1 的**四份模板统一字段**。
//
// 只取 metadata 的 icon / cover 两个 key，不返回整个 metadata —— 一页 50 条
// 全部回传会显著放大响应体，而卡片只需要这两项。
type NoteListItem struct {
	ID         int64    `json:"id"`
	UID        string   `json:"uid"`
	Title      string   `json:"title"`
	Excerpt    string   `json:"excerpt"`
	IsPinned   bool     `json:"isPinned"`
	IsFavorite bool     `json:"isFavorite"`
	IsArchived bool     `json:"isArchived"`
	Icon       *string  `json:"icon"`
	Cover      *string  `json:"cover"`
	FolderID   *int64   `json:"folderId"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
	Version    int      `json:"version"`
	Tags       []TagRef `json:"tags"`
	// 【第三十八轮】映射日期（`YYYY-MM-DD`），**只在每日笔记列表里下发**
	// （`?daily=1`，此时 SQL 会多 SELECT 一列）。
	//
	// 为什么需要它：每日笔记的标题**允许用户改**（行业口径，见 5.15.4 第 2 条
	// 的批注），而标题一旦改掉，列表里就再没有任何东西能说明"这是哪一天"——
	// 用户把自己的一篇日记改名成「周报」，时间线上它就成了一篇无名笔记。
	// 日期是映射里的客观事实，与标题无关，故单列一个字段回传。
	//
	// `omitempty`：普通列表根本不 SELECT 这一列，字段为零值不出现在响应里，
	// 四份模板的字段集（5.2.1）不受影响。
	DailyDate string `json:"dailyDate,omitempty"`
	// 【第三十九轮 → 第四十轮改为视图级】手动排序的位置值，**只在 sort=manual
	// 时 SELECT 并下发**（omitempty：普通列表零值不出现在响应里，5.2.1 四份模板
	// 字段集不受影响）。存在的唯一理由是游标编码要拿"末条的位置"当第二元素
	// （3.3：游标与 ORDER BY 排序键一一对应）。前端不需要它 —— 邻居用 uid 表达，
	// 位置由服务端算（见 viewOrder.go）。
	//
	// 第四十轮起它**不再是 notes 的列**，而是 `COALESCE(view_note_order.position,
	// notes.id + 偏移)`：同一篇在不同视图里可以有不同的位置值。
	Position int64 `json:"position,omitempty"`
}

// Note 是单篇笔记的完整形态。
//
// **DeletedAt 必须出现在响应里**（6.2）：回收站中的笔记为非空，`null` 表示不在
// 回收站，前端据此判定只读态（4.10），不另加状态字段。
type Note struct {
	ID         int64           `json:"id"`
	UID        string          `json:"uid"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	Metadata   json.RawMessage `json:"metadata"`
	FolderID   *int64          `json:"folderId"`
	IsPinned   bool            `json:"isPinned"`
	IsFavorite bool            `json:"isFavorite"`
	IsArchived bool            `json:"isArchived"`
	DeletedAt  *string         `json:"deletedAt"`
	Version    int             `json:"version"`
	WordCount  int             `json:"wordCount"`
	CreatedAt  string          `json:"createdAt"`
	UpdatedAt  string          `json:"updatedAt"`
	Tags       []TagRef        `json:"tags"`
}

// TrashItem 是回收站列表项（5.2.2）。
//
// 5.2.1 明文要求：**回收站列表走的也是同一套字段定义**（"四份模板之外的其他列表
// 端点同样需要……筛选不改变 SELECT 列表 —— 否则会出现'在全部笔记里能看到封面，
// 在回收站里看不到'的不一致"）。因此这里**嵌入 NoteListItem**，不另起一套精简字段。
//
// 在此之上再补 6.2 要求的三个字段，缺一不可：DeletedAt、RemainingDays、
// TrashRetainDays。前端靠它们渲染卡片上的"删除时间 + 剩余天数"（4.10）。
type TrashItem struct {
	NoteListItem
	DeletedAt       string `json:"deletedAt"`
	RemainingDays   int    `json:"remainingDays"`
	TrashRetainDays int    `json:"trashRetainDays"`
	// FolderPath 是**删除前的文件夹路径**（形如 `["工作","项目A"]`）。
	//
	// 只有"删除文件夹"连带产生的回收站笔记才有值（见 011 迁移）；
	// 用户直接删除的笔记是空数组，它的归属还在 `folderID` 上。
	//
	// 必须在界面上显示：恢复时笔记会被挂回这条路径，用户有权在点"恢复"之前
	// 知道"它回去哪儿"。这也是"承诺与后果一致"的一部分 —— 确认删除时说了
	// "可恢复"，恢复的去处就不能靠猜。
	FolderPath []string `json:"folderPath"`
}

// ListParams 是 GET /api/notes 的查询参数（6.2）。
type ListParams struct {
	Cursor   string
	Limit    int
	Sort     ListSort
	Desc     bool
	FolderID *int64
	TagID    *int64
	// TagPrefix 是 5.15.2 层级标签的子树命中：命中该标签**及其全部子标签**
	// （`工作` → `工作` + `工作/会议` + `工作/会议/周会` …）。
	// 与 TagID 互斥（同时传时二者为 AND，前端不会这么做）。
	TagPrefix string
	Filter    string
	From      string
	To        string
	// ViewKey 是【第四十轮】手动排序的**视图标识**：同一批 notes 在不同视图里
	// 各自保存一份顺序，互不干扰（顺序是视图的属性，不是笔记的属性）。
	//
	// 由 DeriveViewKey 从上面的收窄条件推导，客户端不传；空串表示不接受手动排序
	// （每日笔记视图即如此）。取值形如 `all` / `folder:3` / `tag:5` /
	// `filter:favorite`，详见 viewOrder.go。
	ViewKey string
	// Daily 为 true 时只返回**每日笔记**（`daily_notes` 里有映射的那些）。
	//
	// 【第三十七轮】给侧边栏「今日笔记」一个真正的列表上下文：它原先只是一个
	// "取或建今天那篇"的动作，点完第二栏仍停在原来的筛选（如"全部笔记"），
	// 于是屏幕上左边写着"今日笔记"、中间写着"全部笔记"、右边是一篇日期笔记 ——
	// 三处说三件事。每日笔记是一批**独立的对象**（Craft 的 Daily Notes 列表、
	// 日历视图的按月查询都是这么建模的），列表必须能按它筛选。
	//
	// 用子查询而不是 JOIN：`daily_notes.note_id` 是 UNIQUE 且行数远小于 notes，
	// SQLite 会先扫这张小表再走 notes 主键，语义上也避免 JOIN 放大行数。
	Daily bool
}

// ── 5.2.1 摘要清洗 ───────────────────────────────────────────────────

var (
	reImage    = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reLeadMark = regexp.MustCompile(`^[\s>#*+\-]*`)
	reTaskBox  = regexp.MustCompile(`^\[[ xX]\]\s*`)
	reEmph     = regexp.MustCompile("[`*_]")
	reSpace    = regexp.MustCompile(`\s+`)
)

// cleanExcerpt 对 substr(content,1,200) 做一次轻量清洗（5.2.1）。
//
// 不清洗的话卡片上会直接显示 `## 标题`、`![](...)` 这类原始标记。
// 这是 O(200) 的纯字符串操作，不进数据库、不改 content。
func cleanExcerpt(s string) string {
	s = reImage.ReplaceAllString(s, "$1")
	s = reLink.ReplaceAllString(s, "$1")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		ln = reLeadMark.ReplaceAllString(ln, "")
		ln = reTaskBox.ReplaceAllString(ln, "")
		lines[i] = ln
	}
	s = strings.Join(lines, " ")
	s = reEmph.ReplaceAllString(s, "")
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

// codePoints 返回正文的 Unicode 码点数（5.8.2：word_count 按码点统计）。
func codePoints(s string) int { return utf8.RuneCountInString(s) }

// ExcerptOf 供 ?fields=excerpt 复用同一套摘要规则（6.2 的悬停预览）。
func ExcerptOf(content string) string { return cleanExcerpt(truncateRuneCount(content, 200)) }

// truncateRuneCount 按 **Unicode 码点**截断（B5）。
//
// 旧写法 `content[:min(len(content), 200)]` 按字节切：中文 3 字节/字，200 字节
// 正好落在第 67 个汉字的中间，摘要是非法 UTF-8，JSON 编码后显示为乱码 / 替换符。
// 先数字符数未超限直接返回，避免为大正文无谓分配 []rune。
func truncateRuneCount(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ── 列表 ─────────────────────────────────────────────────────────────

// sortColumn 返回该 sort 的排序列（title 需 COLLATE NOCASE 才能命中索引）。
func sortColumn(s ListSort) string {
	switch s {
	case SortCreated:
		return "created_at"
	case SortTitle:
		return "title COLLATE NOCASE"
	case SortDaily:
		// 每日笔记列表：排映射日期。列在 daily_notes 上，故该模式的查询
		// 必须 JOIN daily_notes（见 ListNotes 里的分支）。
		return "dn.date"
	case SortManual:
		// 手动排序：按**当前视图**的位置序（migrations/006_view_note_order.sql）。
		// 置顶仍由 ORDER BY 的 is_pinned DESC 前置键负责，这里只出内层键。
		//
		// 没在该视图里排过的笔记没有 view_note_order 行，用 id + 大偏移兜底：
		// 偏移足以盖过任何中点插入产生的值（那些值从 1000 起步），于是未排序的
		// 按创建序整体排在已排序的后面 —— 延续"新内容不插队"的既定口径。
		// 兜底值单调（id 唯一递增），游标因此仍严格单调，分页不会重漏。
		return manualPosExpr
	default:
		return "updated_at"
	}
}

// buildWhere 由 ListParams 构造列表的 WHERE 片段、绑定参数与需要的 JOIN。
//
// 【第四十轮】提取为独立方法：视图级手动排序要用**同一套过滤条件**校验"邻居是否
// 属于当前视图"（否则前端拿别处的 uid 来当邻居，会在视图里 silently 插出错位）。
// 抽出来之后 ListNotes 与 noteReorder 只有一处真相，不会漂移。
func (p ListParams) buildWhere(ctx context.Context, d *sql.DB) (where []string, args []interface{}, join string, err error) {
	where = []string{"deleted_at IS NULL"}
	// join 非空 = 需要多 JOIN 一张表（目前只有每日笔记一种，见文末分支）。
	switch p.Filter {
	case "", "all":
		where = append(where, "is_archived = 0")
	case "archived":
		where = append(where, "is_archived = 1")
	case "favorite":
		// 【审查修正 M3.2-R1】4.10 的 chip 表原文：收藏 / 置顶是"在**全部**基础上
		// 叠加 is_favorite=1 / is_pinned=1（**同样不含归档**）"。
		//
		// 此前只加 is_favorite = 1，漏了 is_archived = 0，于是"已归档 + 已收藏"的
		// 笔记会出现在收藏筛选里 —— 与 4.10 明写的"归档笔记不会出现在全部里，
		// 也不会与筛选叠加出现"直接冲突，且用户会据此以为归档失败。
		// 该缺陷不报错、分页也正常，只有"归档后仍能在收藏里看到它"才暴露。
		where = append(where, "is_archived = 0", "is_favorite = 1")
	case "pinned":
		where = append(where, "is_archived = 0", "is_pinned = 1")
	default:
		return nil, nil, "", apierr.New(apierr.InvalidArgument, "未知 filter: "+p.Filter)
	}
	if p.FolderID != nil {
		/*
		 * 【第三十六轮 · 收件箱语义】系统文件夹（收件箱）的过滤**含"未归入"**。
		 *
		 * 背景：`folder_id` 可空 —— 不带收窄新建的笔记、以及历史上所有"没选笔记本"
		 * 的笔记，`folder_id` 都是 NULL；而「收件箱」是一个真实的系统文件夹
		 * （`is_system = 1`，由 QuickCapture 写入）。于是同一批"还没归档的东西"
		 * 散在两个地方：快速捕获的进收件箱，普通新建的谁都不属于 —— 用户点
		 * 「收件箱」看到的是空列表，而「全部笔记」里明明有一堆。
		 *
		 * 行业口径（Evernote 的默认笔记本、Bear 的 Notes、Obsidian 的库根）：
		 * **收件箱 = 所有尚未归入其他笔记本的笔记**，它就是"未归档"这个状态的
		 * 名字。故对系统文件夹放宽为 `folder_id = ? OR folder_id IS NULL`。
		 *
		 * 只在系统文件夹上放宽：用户自建的普通文件夹必须严格等于，否则"某个
		 * 文件夹"会凭空多出全部未归档笔记。
		 *
		 * 成本：一次主键查询（走 `folders.id` 的 PK，SQLite 上 ~10µs）。
		 * 查询失败时 `isSystem` 保持 0，退化为精确匹配 —— 宁可不放宽，也不
		 * 把列表放大。
		 */
		var isSystem int
		if err := d.QueryRowContext(ctx, `SELECT is_system FROM folders WHERE id = ?`, *p.FolderID).
			Scan(&isSystem); err == nil && isSystem != 0 {
			where = append(where, "(folder_id = ? OR folder_id IS NULL)")
			// 【第三十八轮】收件箱**不收每日笔记**。
			//
			// 每日笔记是独立的一条时间线（Craft 的 Daily Notes 自成一节、
			// Obsidian 的日记有独立文件夹），它的归宿是「每日笔记」列表与
			// 日历，不是"待整理"池。收件箱的语义是**可以被清空**的未归档区
			// （Evernote 默认笔记本 / Bear 的 Notes）：只要每天点一次「今日
			// 笔记」就永远多一条清不掉的东西，这个入口就废了。
			//
			// 走 `idx_daily_note`（note_id 上有索引）做一次探测，成本与上面
			// 的 is_system 主键查询同级。只对系统文件夹放宽，普通文件夹严格相等。
			where = append(where, "NOT EXISTS (SELECT 1 FROM daily_notes dn WHERE dn.note_id = notes.id)")
		} else {
			where = append(where, "folder_id = ?")
		}
		args = append(args, *p.FolderID)
	}
	if p.TagID != nil {
		// 用 EXISTS 而不是 LEFT JOIN：JOIN 会让带 3 个标签的笔记占 3 行，
		// 行值游标因此重复或漏行（5.2.1 明令禁止）。
		where = append(where,
			"EXISTS (SELECT 1 FROM note_tags nt WHERE nt.note_id = notes.id AND nt.tag_id = ?)")
		args = append(args, *p.TagID)
	}
	if p.TagPrefix != "" {
		/*
		 * 【M3 第 4 批 · UI 修复】层级标签的**子树命中**（5.15.2）。
		 *
		 * 原实现只能按 `tag_id` 精确匹配，于是点父标签只出直接挂在该标签下的
		 * 笔记，子标签（`工作/会议`）下的笔记一条都不出现 —— 用户点"工作"却
		 * 看不到任何会议笔记，会直接判定"按标签归类没做对"。
		 *
		 * 按 5.15.2 的口径用前缀命中整棵子树：`name = ?`（父标签自身也是个标签时
		 * 它自己挂的笔记也要算）`OR name LIKE '<前缀>/%'`。
		 *
		 * 用 `ESCAPE '\'` 并对前缀中的 `%` `_` `\` 做转义：标签名是用户输入，
		 * 不转义的话名为 `100%` 的标签会把 `%` 当通配符，命中范围失真。
		 * 成本：标签总量 ≤ 500，`tags.name` 上有 UNIQUE 索引，可忽略。
		 */
		esc := likeEscape(p.TagPrefix)
		where = append(where,
			`EXISTS (SELECT 1 FROM note_tags nt JOIN tags t ON t.id = nt.tag_id
                 WHERE nt.note_id = notes.id AND (t.name = ? OR t.name LIKE ? ESCAPE '\'))`)
		args = append(args, p.TagPrefix, esc+"/%")
	}
	if p.From != "" {
		where = append(where, "created_at >= ?")
		args = append(args, p.From)
	}
	if p.To != "" {
		where = append(where, "created_at <= ?")
		args = append(args, p.To)
	}
	// 【第三十七轮】每日笔记上下文（见 ListParams.Daily）。
	//
	// 与 `filter` 是**叠加**关系（`daily=1&filter=favorite` = 收藏里的每日笔记），
	// 与 folderId / tagPrefix 同属"收窄"层 —— 前端在切到每日笔记时会先清掉
	// 文件夹 / 标签收窄，避免出现"每日笔记 ∩ 某文件夹"这种界面上看不出来的交集
	// （第 36 轮修过同一类问题：筛选与收窄叠加导致空列表）。
	//
	// 【第三十八轮】由 `id IN (子查询)` 改为 **JOIN**：排序键挪到了
	// `daily_notes.date` 上（SortDaily），SELECT 也要多取这一列。JOIN 之后
	// SQLite 可以驱动 daily_notes（date 是主键，天然有序）再按 notes 主键回表，
	// 不需要为拿一个日期列付全表排序的代价。
	//
	// 1:1 假设：`daily_notes` 一天一行、一篇笔记一行（无任何端点能把已有笔记
	// 补进映射表），故 JOIN 不会放大行数；这一点与 5.2.1 禁 JOIN 的理由
	// （note_tags 是多值）不冲突。
	if p.Daily {
		join = " JOIN daily_notes dn ON dn.note_id = notes.id"
	}
	return where, args, join, nil
}

// ListNotes 返回一页笔记与下一页游标（3.3）。
//
// 多取一条判断是否还有下一页：len(items) == limit+1 时截断并把最后一条
// （即被截断的那条的前一条）作为游标。
func ListNotes(ctx context.Context, d *sql.DB, p ListParams) ([]NoteListItem, *string, error) {
	// 9.7 运行期自检：列表是 9.2 明列的热路径（1 万行列表面 P95 < 50 ms），整段计一次时。
	// `ListSort` 是**命名**字符串类型（`type ListSort string`），与无类型常量
	// 相加的结果是 `ListSort` 而非 `string`，不能直接传给 `stmt string` 形参
	// （两个都是命名类型，不满足"至少一个非命名"的可赋值条件）。显式转换。
	defer db.NoteSlowQuery(time.Now(), "notes/list", "LIST notes sort="+string(p.Sort))
	// 【第三十八轮】每日笔记上下文**强制按日期排序**，无视客户端传来的 sort。
	//
	// 理由（同回收站列表自带 SortSpec）：每日笔记的身份是日期，列表顺序唯一
	// 有意义的就是日期；若沿用 sort=updated，补写旧日记会让它跳到最前面，
	// 时间线被打乱。放在 DecodeCursor 之前改写，游标规格与 ORDER BY 因此
	// 始终同源，不会出现"按 A 排序却发 B 的游标"。
	if p.Daily {
		p.Sort = SortDaily
	}
	// 【第四十轮】手动排序只有一种方向：视图内 position 升序。
	//
	// `order=desc` 对手动序没有意义 —— "倒序的手动序"是把用户亲手排出来的顺序
	// 整个颠倒，那不是任何用户意图（行业里 Google Keep / OneNote 的手动序同样
	// 没有升降序切换）。故服务端强制 Desc=false，与上面的 SortDaily 强制同源：
	// 放在 DecodeCursor 之前，游标比较方向（op）与 ORDER BY 方向因此永远一致，
	// 不会出现"按 position 升序排、却按降序发游标"。
	if p.Sort == SortManual {
		p.Desc = false
	}
	spec := sortSpecOf(p.Sort)
	cur, ae := DecodeCursor(p.Cursor, spec)
	if ae != nil {
		return nil, nil, ae
	}

	where, args, join, err := p.buildWhere(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	op := "<"
	if !p.Desc {
		op = ">"
	}
	if len(cur) > 0 {
		// 【M3 第 4 批 · UI 修复】游标条件整体包一层 is_pinned 比较。
		//
		// ORDER BY 的前置键是 `is_pinned DESC`，游标的第一元素（cur[0]）就是
		// 上一页最后一条的 is_pinned。比较方向**固定为 `<`**（置顶段恒降序：
		// 从 1 走到 0 才是"往后翻"），**不随 `order=asc` 反转** —— 升序只是把
		// 内层排序键翻过来，置顶仍在最前。
		//
		// 内层两键比较沿用既有实现（5.2.1：sort=title 必须用展开式 OR，
		// 不得用行值比较 —— SQLite 对 `(a COLLATE X, b) > (?, ?)` 的 COLLATE
		// 绑定支持不明确）。内层参数从 cur[1] 起取。
		inner := ""
		var innerArgs []interface{}
		if p.Sort == SortTitle {
			inner = fmt.Sprintf("( %s %s ? OR (%s = ? AND id %s ?) )",
				sortColumn(p.Sort), op, sortColumn(p.Sort), op)
			innerArgs = []interface{}{cur[1], cur[1], cur[2]}
		} else {
			inner = fmt.Sprintf("(%s, id) %s (?, ?)", sortColumn(p.Sort), op)
			innerArgs = []interface{}{cur[1], cur[2]}
		}
		where = append(where, fmt.Sprintf(
			"( is_pinned < ? OR (is_pinned = ? AND %s) )", inner))
		// 占位符按出现顺序绑定：先 is_pinned（比较位与相等位各一次），再内层。
		args = append(args, cur[0], cur[0])
		args = append(args, innerArgs...)
	}

	dir := "DESC"
	if !p.Desc {
		dir = "ASC"
	}
	/*
	 * 【M3 第 4 批 · UI 修复】ORDER BY 前置 `is_pinned DESC`。
	 *
	 * 置顶 = "在当前列表内固定排最前"，这是**排序优先级**而非筛选维度：
	 *   · 用户选了"按修改时间"或"按标题"，置顶的仍然在最前 —— 这是"钉住"
	 *     这个词本身的语义，也是 Bear / Joplin / Apple Notes 的共同行为；
	 *   · 它**不随 `order` 反转**：升序时置顶若跑到最后，置顶就失去意义。
	 *
	 * 置顶因此与"收藏"彻底分工：收藏是**集合**（侧边栏入口，列出所有收藏），
	 * 置顶是**位置**（没有独立入口，只表现为排最前 + 卡片徽标）。二者不重复。
	 */
	// 【第三十八轮】每日笔记模式多 SELECT 一列映射日期（见 NoteListItem.DailyDate）。
	// 只在 daily=1 时出现：普通列表的字段集与 5.2.1 的四份模板逐字一致。
	// 扫描分支在下面按 p.Daily 分开写（列数不同，不能合成一个 Scan 调用）。
	//
	// 【第三十九轮】手动序同样多取一列 position：游标编码要拿"末条的 position"
	// 当第二元素（3.3：游标与 ORDER BY 排序键一一对应）。与 daily_date 同款口径 ——
	// 只在 manual 模式下多 SELECT，`omitempty` 保证普通列表的响应里不出现这个字段，
	// 四份模板字段集不受影响。前端不需要它（邻居用 uid 表达，服务端算位置）。
	// 注意 daily 与 manual 互斥（daily 会强制 SortDaily，见函数开头），两列不会同现。
	//
	// 【第四十轮】改为视图级：位置来自 view_note_order（LEFT JOIN），没排过的
	// 笔记走 id 兜底，表达式与 sortColumn 的 manual 分支逐字一致。
	extraCol := ""
	var dailyDate sql.NullString
	if p.Daily {
		extraCol = ",\n       dn.date AS daily_date"
	}
	if p.Sort == SortManual {
		extraCol += ",\n       " + manualPosExpr + " AS pos"
		// JOIN 的 view_key 占位符在文本上位于 WHERE 之前，必须第一个绑定。
		join += " LEFT JOIN view_note_order vno ON vno.note_id = notes.id AND vno.view_key = ?"
		args = append([]interface{}{p.ViewKey}, args...)
	}
	q := fmt.Sprintf(`SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version%s
FROM notes%s
WHERE %s
ORDER BY is_pinned DESC, %s %s, id %s
LIMIT ?`, extraCol, join, strings.Join(where, " AND "), sortColumn(p.Sort), dir, dir)
	args = append(args, p.Limit+1)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	items := []NoteListItem{}
	for rows.Next() {
		var it NoteListItem
		var icon, cover sql.NullString
		var folderID sql.NullInt64
		var pinned, fav, arch int
		dailyDate = sql.NullString{}
		var scanErr error
		if p.Daily {
			scanErr = rows.Scan(&it.ID, &it.UID, &it.Title, &it.Excerpt, &pinned, &fav, &arch,
				&icon, &cover, &folderID, &it.CreatedAt, &it.UpdatedAt, &it.Version, &dailyDate)
		} else if p.Sort == SortManual {
			scanErr = rows.Scan(&it.ID, &it.UID, &it.Title, &it.Excerpt, &pinned, &fav, &arch,
				&icon, &cover, &folderID, &it.CreatedAt, &it.UpdatedAt, &it.Version, &it.Position)
		} else {
			scanErr = rows.Scan(&it.ID, &it.UID, &it.Title, &it.Excerpt, &pinned, &fav, &arch,
				&icon, &cover, &folderID, &it.CreatedAt, &it.UpdatedAt, &it.Version)
		}
		if scanErr != nil {
			return nil, nil, scanErr
		}
		if p.Daily && dailyDate.Valid {
			it.DailyDate = dailyDate.String
		}
		it.IsPinned, it.IsFavorite, it.IsArchived = pinned != 0, fav != 0, arch != 0
		if icon.Valid {
			v := icon.String
			it.Icon = &v
		}
		if cover.Valid {
			v := cover.String
			it.Cover = &v
		}
		if folderID.Valid {
			v := folderID.Int64
			it.FolderID = &v
		}
		it.Excerpt = cleanExcerpt(it.Excerpt)
		it.Tags = []TagRef{}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var next *string
	if len(items) > p.Limit {
		items = items[:p.Limit]
		last := items[len(items)-1]
		// 【M3 第 4 批 · UI 修复】游标首元素补 `is_pinned`：必须与 ORDER BY
		// 的排序键一一对应、顺序一致（3.3），ORDER BY 已前置 is_pinned DESC。
		pinVal := 0
		if last.IsPinned {
			pinVal = 1
		}
		var curVals []interface{}
		switch p.Sort {
		case SortCreated:
			curVals = []interface{}{pinVal, last.CreatedAt, last.ID}
		case SortTitle:
			curVals = []interface{}{pinVal, last.Title, last.ID}
		case SortDaily:
			// 第三个键必须是 ORDER BY 真正用的那个值（dn.date），不能拿
			// CreatedAt 冒充 —— 补写旧日记时两者相差数月，游标会整页错位。
			curVals = []interface{}{pinVal, last.DailyDate, last.ID}
		case SortManual:
			// 同理：必须拿 ORDER BY 真正用的 position，不能拿 UpdatedAt 冒充。
			// position 无唯一约束（拖拽中点插入可能撞车），末键 id 保证单调。
			curVals = []interface{}{pinVal, last.Position, last.ID}
		default:
			curVals = []interface{}{pinVal, last.UpdatedAt, last.ID}
		}
		c, err := EncodeCursor(curVals)
		if err != nil {
			return nil, nil, err
		}
		next = &c
	}

	if err := attachTags(ctx, d, items); err != nil {
		return nil, nil, err
	}
	return items, next, nil
}

// attachTags 是 5.2.1 的关联数据取数策略：每页**一次**批量二次查询，禁止 JOIN。
func attachTags(ctx context.Context, d *sql.DB, items []NoteListItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]interface{}, 0, len(items))
	idx := make(map[int64]int, len(items))
	for i, it := range items {
		ids = append(ids, it.ID)
		idx[it.ID] = i
	}
	q := fmt.Sprintf(`SELECT nt.note_id, t.id, t.name, COALESCE(t.color, '')
FROM note_tags nt JOIN tags t ON t.id = nt.tag_id
WHERE nt.note_id IN (%s)
ORDER BY t.name`, placeholders(len(ids)))
	rows, err := d.QueryContext(ctx, q, ids...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var noteID int64
		var tr TagRef
		if err := rows.Scan(&noteID, &tr.ID, &tr.Name, &tr.Color); err != nil {
			return err
		}
		if i, ok := idx[noteID]; ok {
			items[i].Tags = append(items[i].Tags, tr)
		}
	}
	return rows.Err()
}

// placeholders 生成 "?,?,?"（批量 IN 查询用）。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}
