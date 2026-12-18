package services

// 5.7 任务汇总视图与看板视图。
//
// 核心：**tasks 表是正文的派生索引，不是关系数据**。
// 保存笔记时解析正文中的任务行并 "DELETE + 批量 INSERT"，查询一律走索引，
// 绝不在打开任务视图时扫描全部笔记（O(n×L)）。

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// ── 任务行解析（5.7.1）───────────────────────────────────────────────

// taskRe 是 5.7.1 写死的任务行正则，逐字照搬：
//
//	^[ \t]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+\[( |x|X)\][ \t]+(.+)$
//
// 覆盖无序列表 `-` / `*` / `+` 与有序列表 `1.` / `1)`（GFM 的 tasklist 扩展对
// 有序列表同样生效），允许前导空白（GFM 允许缩进任务列表）。
//
// 明确不支持（方案书原文，均属正确行为）：代码块内的任务行、表格单元格内的
// checkbox、嵌套深度 > 9 级的有序列表（正则位数上限，实际不会遇到）。
var taskRe = regexp.MustCompile(`^[ \t]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+\[( |x|X)\][ \t]+(.+)$`)

// parsedTask 是解析出的一行任务。
type parsedTask struct {
	LineNo     int
	Text       string
	Status     int // 0 未完成 / 1 完成
	AnchorHash string
}

// parseTasks 从正文解析出全部任务行（**已剔除代码块**）。
//
// 行号取原始行号（1 起）。先 stripCode 再逐行匹配：stripCode 用等长空白替换代码块
// 但**保留换行**（与 5.5.3 同源），因此行号不变。
func parseTasks(content string) []parsedTask {
	scan := stripCode(content)
	lines := strings.Split(scan, "\n")
	out := make([]parsedTask, 0, 8)
	for i, raw := range lines {
		ln := strings.TrimRight(raw, "\r")
		m := taskRe.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		status := 0
		if m[1] == "x" || m[1] == "X" {
			status = 1
		}
		// 尾部空白不计入 text：否则"手滑多打一个空格"会同时改变 text 与
		// anchor_hash，让 5.7.2 的行号漂移重定位失效。
		text := strings.TrimRight(m[2], " \t")
		if text == "" {
			continue
		}
		out = append(out, parsedTask{
			LineNo:     i + 1,
			Text:       text,
			Status:     status,
			AnchorHash: anchorHash(text),
		})
	}
	return out
}

// anchorHash 是 FNV-1a 32 位哈希，输出 8 位十六进制串。
//
// **哈希输入取捕获组 text（去掉列表符、缩进与 checkbox 之后的正文）**，不把缩进与
// 列表符算进去 —— 5.7.1 只写了"去掉 checkbox 后文本"，这里有二义，选择依据是
// 该哈希的用途：
//
//	5.7.2 第 2 级定位要在**行号漂移但内容未变**时按 anchor_hash 找回同一任务行。
//	若把缩进 / 列表符也算进哈希，用户一次重新缩进（`- [ ] x` → `  - [ ] x`）就会让
//	重定位失效 —— 与它要解决的问题正相反。
//
// 代价：`text` 与 `anchor_hash` 不再相互独立（5.7.2 的"按 text + anchor_hash 重新
// 查找"退化为按 text 查找）。可接受 —— 整数比较在前、字符串比较在后，两者共同
// 构成的仍是"内容未变"这一判据，只是不再额外校验行的排版形态。
func anchorHash(text string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	return fmt.Sprintf("%08x", h.Sum32())
}

// RebuildTasks 在保存事务内重建某篇笔记的 tasks（"先删后插"）。
//
// 必须用 conn 而不是 d：本函数运行在 WithWriteTx 的 BEGIN IMMEDIATE 之内。
//
// 调用点 = 一切写入正文的路径：新建 / 保存 / 复制 / 合并 / 版本回滚 / 拖拽改状态。
// 缺任何一处，该笔记的任务就会静默停留在旧状态 —— tasks 是派生索引，不像
// note_links 那样可以用"副本不复制关系"来解释。
func RebuildTasks(ctx context.Context, conn *sql.Conn, noteID int64, content, now string) error {
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM tasks WHERE note_id = ?`, noteID); err != nil {
		return err
	}
	for _, t := range parseTasks(content) {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO tasks(note_id, line_no, text, status, anchor_hash, updated_at)
			 VALUES(?, ?, ?, ?, ?, ?)`,
			noteID, t.LineNo, t.Text, t.Status, t.AnchorHash, now); err != nil {
			return err
		}
	}
	return nil
}

// ── 公共 WHERE（列表与看板共用）──────────────────────────────────────

// taskWhere 拼出任务查询的公共 WHERE 与**按文本顺序排列**的绑定参数。
//
// 独立成函数的理由：列表模式与看板模式的四个查询都要用同一套 WHERE，任何一处
// 口径不同（比如忘了 `is_archived = 0`）都会表现为"看板比列表多几条"。
func taskWhere(status *int, tagID, folderID *int64) (string, []interface{}) {
	w := `n.deleted_at IS NULL AND n.is_archived = 0`
	args := []interface{}{}
	if status != nil {
		w += ` AND t.status = ?`
		args = append(args, *status)
	}
	if tagID != nil {
		// 用 EXISTS 而不是 JOIN：JOIN 会让一篇多标签笔记重复出现，列表模式下这是错的
		// （看板模式才需要多归属，它在自己的 SQL 里 LEFT JOIN）。
		w += ` AND EXISTS (SELECT 1 FROM note_tags ntf
		                    WHERE ntf.note_id = n.id AND ntf.tag_id = ?)`
		args = append(args, *tagID)
	}
	if folderID != nil {
		w += ` AND n.folder_id = ?`
		args = append(args, *folderID)
	}
	return w, args
}

// ParseTaskStatus 校验 ?status=open|done；空串表示不过滤。
func ParseTaskStatus(raw string) (*int, *apierr.Error) {
	switch raw {
	case "":
		return nil, nil
	case "open":
		v := 0
		return &v, nil
	case "done":
		v := 1
		return &v, nil
	}
	return nil, apierr.New(apierr.InvalidArgument, "status 只能是 open 或 done")
}

// ── 列表模式（6.5）───────────────────────────────────────────────────

// TaskItem 是任务视图的一行。
//
// **故意不暴露 tasks.id**：5.7.1 写明该表每次保存都 DELETE + 批量 INSERT，id 必然
// 变化，既不能作业务定位依据（见 5.7.2）也不能作游标键。把它放进响应只会诱导
// 前端拿它当稳定键用。
type TaskItem struct {
	NoteUID    string `json:"noteUid"`
	NoteTitle  string `json:"noteTitle"`
	Text       string `json:"text"`
	Status     int    `json:"status"`
	LineNo     int    `json:"lineNo"`
	AnchorHash string `json:"anchorHash"`
}

// TaskListParams 是 GET /api/tasks 列表模式的参数。
type TaskListParams struct {
	Status   *int
	TagID    *int64
	FolderID *int64
	Limit    int
	Cursor   string
}

// TaskListSQL 生成列表模式的 SQL 文本与**按文本顺序排列**的绑定参数。
//
// 独立成函数并**导出**的理由：5.7.1 要求"M2 必须 `EXPLAIN QUERY PLAN` 验证"任务视图
// 的驱动表与索引。验证脚本若另抄一份 SQL，两处必然漂移 —— 抄错了、或生产改了没同步，
// 测出来的就不是实际执行的那条查询，属于**虚假 pass**。导出本函数让验证脚本直接拿
// 生产的 SQL 去 EXPLAIN，从机制上消除漂移。
//
// 返回的错误恒为 *apierr.Error（游标解码失败），故用具体类型而非 error，
// 免得调用方踩到"非 nil 接口包着 nil 指针"。
func TaskListSQL(p TaskListParams) (string, []interface{}, *apierr.Error) {
	spec := SortSpec{Keys: []SortKey{SortKeyTime, SortKeyInt, SortKeyInt}}
	cur, ae := DecodeCursor(p.Cursor, spec)
	if ae != nil {
		return "", nil, ae
	}
	where, args := taskWhere(p.Status, p.TagID, p.FolderID)
	if len(cur) > 0 {
		where += ` AND ( n.updated_at < ?
		     OR (n.updated_at = ? AND t.note_id < ?)
		     OR (n.updated_at = ? AND t.note_id = ? AND t.line_no > ?) )`
		args = append(args, cur[0], cur[0], cur[1], cur[0], cur[1], cur[2])
	}
	// 【审查修正 M2.6-F2｜ORDER BY 第二键必须写 n.id，不能写 t.note_id】
	//
	// 方案书 5.7.1 的示例写的是 `ORDER BY n.updated_at DESC, t.note_id DESC,
	// t.line_no ASC`。实测 EXPLAIN QUERY PLAN：写成 `t.note_id` 时 SQLite **不会**
	// 选 `idx_notes_updated`（它选了 `idx_notes_title_d` 只用来满足 WHERE 的两个
	// 等值条件），然后 `USE TEMP B-TREE FOR ORDER BY` —— 1 万篇语料下这就是把整个
	// 连接结果排序，直接吃掉 1.1 的 P95 < 50 ms 预算。
	// 改成 `n.id` 后（JOIN 条件 `n.id = t.note_id` 保证两者**恒等**，排序结果逐行
	// 一致，不是近似），SQLite 立刻改走 `SEARCH n USING INDEX idx_notes_updated`，
	// 配合 tasks 侧的 `idx_tasks_note_line(note_id, line_no, status)` 给出组内
	// line_no 有序，整条查询**零临时排序**、LIMIT 命中即停。
	//
	// 游标键本身仍取 `t.note_id`（展开式比较里那三行），它与 `n.id` 恒等，故游标
	// 语义不变；改的只是 ORDER BY 里这一处的书写。
	q := `SELECT n.uid, n.title, t.text, t.status, t.line_no, t.anchor_hash,
	             n.updated_at, t.note_id
	        FROM tasks t JOIN notes n ON n.id = t.note_id
	       WHERE ` + where + `
	    ORDER BY n.updated_at DESC, n.id DESC, t.line_no ASC
	       LIMIT ?`
	args = append(args, p.Limit+1)
	return q, args, nil
}

// ListTasks 游标分页的任务列表（6.5 列表模式）。
//
// 排序键 `(n.updated_at DESC, n.id DESC, t.line_no ASC)`：前两键降序、第三键
// 升序，故游标用**展开式**比较而非行值比较（行值比较要求方向一致）。
//
// **一律排除归档**（5.7 表格：归档的语义是"暂时退出日常视野"，若其任务仍出现在
// 待办列表里，归档就失去意义）与回收站。
func ListTasks(ctx context.Context, d *sql.DB, p TaskListParams) ([]TaskItem, *string, error) {
	q, args, ae := TaskListSQL(p)
	if ae != nil {
		return nil, nil, ae
	}

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]TaskItem, 0, p.Limit)
	lastUpdated := make([]string, 0, p.Limit+1)
	lastNoteID := make([]int64, 0, p.Limit+1)
	lastLine := make([]int64, 0, p.Limit+1)
	for rows.Next() {
		var it TaskItem
		var u string
		var nid int64
		if err := rows.Scan(&it.NoteUID, &it.NoteTitle, &it.Text, &it.Status,
			&it.LineNo, &it.AnchorHash, &u, &nid); err != nil {
			return nil, nil, err
		}
		items = append(items, it)
		lastUpdated = append(lastUpdated, u)
		lastNoteID = append(lastNoteID, nid)
		lastLine = append(lastLine, int64(it.LineNo))
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *string
	if len(items) > p.Limit {
		// 游标取**本页最后一条**（即被截掉的第一条的前一条）的排序键。
		k := p.Limit - 1
		c, err := EncodeCursor([]interface{}{lastUpdated[k], lastNoteID[k], lastLine[k]})
		if err != nil {
			return nil, nil, err
		}
		items = items[:p.Limit]
		next = &c
	}
	return items, next, nil
}

// ── 看板分组模式（5.7.1 / 6.5）───────────────────────────────────────

// KanbanColumn 是看板的一列（6.5 的响应契约）。
type KanbanColumn struct {
	Key   *string    `json:"key"`             // null = 未分类
	Label string     `json:"label"`           //
	Color *string    `json:"color,omitempty"` // 仅 groupBy=tag 时返回
	Tasks []TaskItem `json:"tasks"`
}

// KanbanResult 是看板分组模式的响应（6.5）。
type KanbanResult struct {
	Groups      []KanbanColumn `json:"groups"`
	Truncated   bool           `json:"truncated"`
	TotalGroups int            `json:"totalGroups"`
	TotalTasks  int            `json:"totalTasks"`
	HiddenTasks int            `json:"hiddenTasks"`
}

// KanbanParams 是看板分组模式的参数。
type KanbanParams struct {
	Status      *int
	TagID       *int64
	FolderID    *int64
	GroupBy     string // "tag" 或 "meta:<属性名>"
	LimitGroups int
}

// GroupByMax 是 6.5 的分组上限（**除"未分类"外**最多渲染的列数）。
const GroupByMax = 50

// groupableKeyRe 是**可分组属性名**的白名单（第七十二轮从 ASCII 放宽到 Unicode）。
//
// 属性名会被**拼进** `json_extract(n.metadata, '$.<名>')` 的路径字面量（见
// `grpExpr` 的说明：改成绑定参数会让 ncruces 的参数计数错位），所以它必须：
//
//  1. **不含 SQL 字符串元字符** —— 单引号会闭合字面量（注入）；
//  2. **不含 JSON path 的元字符** —— `.` 是层级分隔（`$.a.b` 会去找 a 下的 b，
//     而不是键 `a.b`），`[` `]` 是下标，`\` 是转义。这些字符不会报错，只会
//     **静默分组为空**，属于最难归因的一类缺陷；
//  3. **不含空白与控制字符** —— SQLite 的 path 解析器不接受裸空格。
//
// 【为什么原来是 ASCII，现在放宽】
// 旧值是 `^[A-Za-z0-9_]{1,32}$`，而属性面板的键输入**没有任何校验**：用户写
// `评分` 也能保存。于是"面板能存、看板 400"成为一条真实的断层 —— 第七十二轮
// 补的"自定义属性分组"入口会把这个断层直接暴露成"列出来了却选不动"。
// 行业口径（Notion 的 database 属性名、Obsidian Bases 的 frontmatter 键）都
// 允许非 ASCII，故改成 Unicode 字母 / 数字 / 下划线 / 连字符。
// Go 正则的 `{1,32}` 按 **rune** 计数，不是字节 —— 32 个汉字也是 32。
var groupableKeyRe = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,32}$`)

// ParseGroupBy 校验 groupBy 参数（6.5 / 5.16）。
func ParseGroupBy(raw string) (string, *apierr.Error) {
	if raw == "" || raw == "tag" {
		return "tag", nil
	}
	if strings.HasPrefix(raw, "meta:") {
		name := strings.TrimPrefix(raw, "meta:")
		if !groupableKeyRe.MatchString(name) {
			return "", apierr.New(apierr.InvalidArgument,
				"属性名只能由字母、数字、下划线、连字符组成，长度 1–32")
		}
		return raw, nil
	}
	return "", apierr.New(apierr.InvalidArgument, "groupBy 只能是 tag 或 meta:<属性名>")
}

// ResolveGroupBy 归一化看板的 groupBy（6.5 的【审查修正 M2.6-R4】）。
//
// 缺省（空串）时**回落到库内 preferences.kanban_group_by**，而不是硬编码 "tag"：
// 5.7 表格把"分组依据存储"定为服务端 `preferences.kanban_group_by`，理由是"跨设备
// 偏好走服务端"。若服务端从不读它，这一项在服务端就没有任何消费方 —— 用户改了
// 分组依据，不传 groupBy 的调用方仍然拿到 tag 分组，跨设备同步形同虚设。
//
// 回落顺序：显式参数 → 库内偏好 → "tag"。库内偏好若因任何原因不合法（写入侧已校验，
// 理论上不会发生），**退回 "tag" 而不是 400** —— 一个配置值不该让整个看板端点不可用，
// 这与 5.8.1"时区配错可降级、不让保存失败"是同一条原则。
func ResolveGroupBy(ctx context.Context, d *sql.DB, raw string) (string, *apierr.Error) {
	if raw != "" {
		return ParseGroupBy(raw)
	}
	if v := prefString(ctx, d, "kanban_group_by", "tag"); v != "" {
		if g, ae := ParseGroupBy(v); ae == nil {
			return g, nil
		}
	}
	return ParseGroupBy("")
}

// ParseLimitGroups 校验 limitGroups（6.5：默认 50，上限 50）。
func ParseLimitGroups(raw string) (int, *apierr.Error) {
	if raw == "" {
		return GroupByMax, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, apierr.New(apierr.InvalidArgument, "limitGroups 必须是正整数")
	}
	if n > GroupByMax {
		return 0, apierr.New(apierr.InvalidArgument,
			fmt.Sprintf("limitGroups 不得超过 %d（6.5）", GroupByMax))
	}
	return n, nil
}

// untaggedKey 是"未分类"列在内部 map 里的哨兵键。
//
// 不能用空串：分组值本身可能是空串（`json_extract` 返回 ” 是合法值）。
const untaggedKey = "\x00untagged"

// Kanban 两步查询实现看板分组（5.7.1）。
//
// **不能**写成单条 `ORDER BY grp LIMIT ?` —— 那会按分组值排序并在行数上限处切断，
// 既取不到"任务最多的组"，也会把某个组的任务切掉一半。
func Kanban(ctx context.Context, d *sql.DB, p KanbanParams) (*KanbanResult, error) {
	byTag := !strings.HasPrefix(p.GroupBy, "meta:")
	prop := ""
	if !byTag {
		prop = strings.TrimPrefix(p.GroupBy, "meta:")
	}
	limit := p.LimitGroups
	if limit <= 0 || limit > GroupByMax {
		limit = GroupByMax
	}
	base, baseArgs := taskWhere(p.Status, p.TagID, p.FolderID)

	// ── 步骤 1a：取任务数最多的前 N 个分组（**排除 NULL**）────────────
	//
	// 为什么必须排除：NULL 组（未分类）是兜底列，5.7.1 已定"不受 50 组上限约束"。
	// 若让它参与竞争，当未分类任务数排不进前 50 时这一列会被整体截断丢弃，
	// 而它通常是任务量最大的一列 —— 表现为"看板凭空少了一大批任务"。
	rows, err := d.QueryContext(ctx, kanbanGroupSQL(byTag, prop, base, true, limit),
		kanbanGroupArgs(baseArgs, limit)...)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, limit)
	colors := make(map[string]*string, limit)
	for rows.Next() {
		var name, color sql.NullString
		var cnt int64
		var dest []interface{}
		if byTag {
			dest = []interface{}{&name, &cnt, &color}
		} else {
			dest = []interface{}{&name, &cnt}
		}
		if err := rows.Scan(dest...); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !name.Valid {
			continue // 防御：步骤 1a 已排除 NULL，不该出现
		}
		names = append(names, name.String)
		if color.Valid {
			v := color.String
			colors[name.String] = &v
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// ── 步骤 1b：已删除（【审查修正 M2.6-R5】）─────────────────────────
	//
	// 原步骤是"单独统计未分类（NULL 分组）的任务数，不受 LIMIT 约束"。它的结果
	// **没有任何消费方**：步骤 1c 已定"未分类列恒加入"，其行数由步骤 2 的
	// `IS NULL` 分支直接取回（步骤 2 不加 LIMIT），该计数既不影响 truncated /
	// totalGroups / totalTasks / hiddenTasks，也不改变任何渲染结果。
	//
	// 保留它只会带来两个后果：
	//   ① 每次看板请求多一次全量 COUNT（无谓 I/O，落在 9.2 的热路径上）；
	//   ② 结果存进一个无人读取的变量，`untaggedCnt = 0` 会被 ineffassign
	//      （.golangci.yml 已启用该 linter）判为**无效赋值**，`golangci-lint run`
	//      出 issue，与 15.5 DoD「0 issues」直接冲突。
	//
	// 按"禁止死代码 + 禁止无谓 I/O"的行业通则删除该步骤与 `kanbanUntaggedSQL`；
	// "未分类有多少条"这一语义由步骤 2 的结果集直接承载，不另设统计口径。

	// ── totalGroups：非 NULL 分组的**真实**个数（不受 LIMIT 约束）──────
	//
	// 未分类不计入：它不参与 50 组竞争（步骤 1a 已显式排除），也就没有"因超限
	// 被截断"这一说。把它算进来会让 `truncated` 的推导偏一格。
	totalGroups, err := countGroups(ctx, d, byTag, prop, base, baseArgs)
	if err != nil {
		return nil, err
	}
	truncated := totalGroups > limit

	// ── 步骤 2：只取这些组的任务（组数已定，不再加 LIMIT）────────────
	rows2, err := d.QueryContext(ctx, kanbanTasksSQL(byTag, prop, base, names),
		kanbanTasksArgs(baseArgs, names)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows2.Close() }()

	byName := make(map[string][]TaskItem, len(names)+1)
	seen := make(map[int64]bool)
	inGroups := 0
	for rows2.Next() {
		var it TaskItem
		var tid int64
		var grp sql.NullString
		if err := rows2.Scan(&tid, &it.NoteUID, &it.NoteTitle, &it.Text,
			&it.Status, &it.LineNo, &it.AnchorHash, &grp); err != nil {
			return nil, err
		}
		key := untaggedKey
		if grp.Valid {
			key = grp.String
		}
		byName[key] = append(byName[key], it)
		if !seen[tid] {
			seen[tid] = true
			inGroups++
		}
	}
	if err := rows2.Err(); err != nil {
		return nil, err
	}

	// ── totalTasks：两种分组共用同一句，与 groupBy 无关 ──────────────
	//
	// 不要带 LEFT JOIN note_tags 再 COUNT(DISTINCT)：那样结果也对，
	// 但多一次无谓的连接与去重开销。
	var totalTasks int64
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT t.id) FROM tasks t JOIN notes n ON n.id = t.note_id
		  WHERE `+base, baseArgs...).Scan(&totalTasks); err != nil {
		return nil, err
	}

	// ── hiddenTasks：返回值口径，不是减法 ───────────────────────────
	//
	// 6.5 写死为 `totalTasks − COUNT(DISTINCT t.id 出现在本次响应 groups 中的行)`。
	// 曾写作 `totalTasks - Σ groups[].tasks.length`，在标签分组（多归属）下
	// 一篇笔记有 3 个标签就出现在 3 列，`Σ` 天然 ≥ totalTasks，未截断时减出来是
	// 负数，UI 会显示"另有 -3 条任务未显示"。
	hidden := int(totalTasks) - inGroups
	if hidden < 0 {
		hidden = 0
	}

	// ── 步骤 1c：拼装 groups ────────────────────────────────────────
	//   groups = [步骤 1a 的 ≤N 组，按 cnt DESC] + [未分类（**恒加入**，即使 cnt = 0）]
	//
	// "恒加入"而非"仅在有任务时才加入"：5.7.1 定"未分类列固定存在"。若按 cnt > 0
	// 判断，该列会随数据变化时而出现时而消失，列的数量在跳动，且用户无法把任务
	// 拖到未分类（列不存在就没法拖）。空列在 UI 上显示"暂无任务"，不是隐藏。
	cols := make([]KanbanColumn, 0, len(names)+1)
	for _, n := range names {
		k := n
		cols = append(cols, KanbanColumn{
			Key:   &k,
			Label: n,
			Color: colors[n],
			Tasks: nonNilTasks(byName[n]),
		})
	}
	cols = append(cols, KanbanColumn{
		Key:   nil, // 前端按 key === null 识别"未分类"
		Label: "未分类",
		Tasks: nonNilTasks(byName[untaggedKey]),
	})

	return &KanbanResult{
		Groups:      cols,
		Truncated:   truncated,
		TotalGroups: totalGroups,
		TotalTasks:  int(totalTasks),
		HiddenTasks: hidden,
	}, nil
}

func nonNilTasks(in []TaskItem) []TaskItem {
	if in == nil {
		return []TaskItem{}
	}
	return in
}

// ── 看板 SQL 拼装 ────────────────────────────────────────────────────
//
// **绑定参数必须按 SQL 文本中 `?` 的出现顺序追加**，这一组函数把"文本"与"参数"
// 成对暴露，避免两处各写一遍而顺序错开（错开的表现是"某个组的任务神秘消失"，
// 极难归因）。

// grpExpr 返回分组值表达式 <GRP>（**不含绑定参数**）。
//
// 5.7.1 原文给的是 `'$.' || ?` 的绑定写法，这里改为**校验后把属性名拼进路径字面量**：
//
//	属性名已由 ParseGroupBy 用 groupableKeyRe 校验（Unicode 字母 / 数字 / 下划线 /
//	连字符，见该变量的说明），拼进 `'$.<name>'` 不可能引入 SQL 元字符或 JSON path
//	元字符 —— 这正是 5.7.1"服务端校验**后再拼进** json_extract 路径，
//	禁止拼接未校验串"的原意。
//
// 改的实际原因：ncruces（WASM 版 SQLite）在 `'$.' || ?` 形态下**参数计数与驱动预期
// 不一致**（本批实测报 `sql: expected 8 arguments, got 6`，而 SQL 文本里只有 6 个
// `?`）。路径写死成字面量后，<GRP> 不带任何绑定参数，四处查询的参数只剩 base +
// IN 列表 + LIMIT，**参数顺序不再有出错空间**，也顺带少了一半绑定开销。
//
// 外层 CAST(... AS TEXT) 不可省：json_extract 按 JSON 原类型返回 INTEGER / REAL /
// TEXT，同一个"看起来一样"的分组值会以不同类型出现（5 与 "5"），步骤 1 会聚成两个
// 组、步骤 2 的 IN 绑定也匹配不上（SQLite 不做跨类型隐式转换）—— 表现为"某个组的
// 任务神秘消失"。统一 CAST 成 TEXT 后类型唯一，`key` 因此固定为字符串或 null。
//
// 必须包 json_type：json_extract 对数组/对象返回的是其 **JSON 文本**（如 ["a","b"]），
// **不是 NULL**。不归约会聚成一个显示为 ["a","b"] 的独立组，与"值为数组 / 对象 →
// 归入未分类"的语义不符。对**缺失的 key**，json_type 返回 SQL NULL，`NULL IN (...)`
// 求值为 NULL 而非 TRUE，走 ELSE 分支返回 json_extract 的 NULL —— 同样归约为 NULL。
func grpExpr(byTag bool, prop string) string {
	if byTag {
		return `tg.name`
	}
	return `CAST(
	        CASE WHEN json_type(n.metadata, '$.` + prop + `') IN ('array','object')
	             THEN NULL
	             ELSE json_extract(n.metadata, '$.` + prop + `') END
	        AS TEXT)`
}

// tagJoin 是标签分组必需的 LEFT JOIN。
//
// 必须 LEFT JOIN：用 INNER JOIN 会直接丢掉全部无标签任务，而"未分类"恰恰是
// 兜底列（通常任务量最大）。
func tagJoin(byTag bool) string {
	if !byTag {
		return ""
	}
	return `
	  LEFT JOIN note_tags nt ON nt.note_id = n.id
	  LEFT JOIN tags      tg ON tg.id = nt.tag_id`
}

// kanbanGroupSQL 步骤 1a：分组 + 计数，按 cnt DESC 取前 N 个（排除 NULL）。
//
// 参数顺序 = base → LIMIT。
func kanbanGroupSQL(byTag bool, prop, base string, grpOnly bool, limit int) string {
	grp := grpExpr(byTag, prop)
	nullPart := ""
	if grpOnly {
		nullPart = ` AND ` + grp + ` IS NOT NULL`
	}
	return `SELECT ` + grp + ` AS grp, COUNT(*) AS cnt` + tagColorSel(byTag) + `
	          FROM tasks t JOIN notes n ON n.id = t.note_id` + tagJoin(byTag) + `
	         WHERE ` + base + nullPart + `
	      GROUP BY grp
	      ORDER BY cnt DESC, grp ASC
	         LIMIT ?`
}

func kanbanGroupArgs(baseArgs []interface{}, limit int) []interface{} {
	return append(append([]interface{}{}, baseArgs...), limit)
}

// kanbanUntaggedSQL 原为步骤 1b（单独统计未分类的任务数）。
//
// 【审查修正 M2.6-R5】已随步骤 1b 一并删除：该计数没有任何消费方（未分类列恒加入、
// 其行数由步骤 2 的 `IS NULL` 分支直接取回），保留只会带来一次无谓的全量 COUNT 与
// 一个无人读取的变量（后者会被 ineffassign 判为无效赋值，破坏 15.5 的 lint 门禁）。
// 不要因为"方案书里曾经有过"就把它加回来 —— 方案书 5.7.1 已同步删除该步骤。

// countGroups 统计非 NULL 分组的真实个数（**不受 LIMIT 约束**）。
func countGroups(ctx context.Context, d *sql.DB, byTag bool, prop, base string, baseArgs []interface{}) (int, error) {
	grp := grpExpr(byTag, prop)
	q := `SELECT COUNT(*) FROM (
	        SELECT ` + grp + ` AS grp
	          FROM tasks t JOIN notes n ON n.id = t.note_id` + tagJoin(byTag) + `
	         WHERE ` + base + ` AND ` + grp + ` IS NOT NULL
	      GROUP BY grp)`
	var n int
	if err := d.QueryRowContext(ctx, q, baseArgs...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// kanbanTasksSQL 步骤 2：只取已定下来的这些组的任务。
//
// **`IS NULL` 分支恒拼，不做条件判断**（5.7.1 写死的易错点）：SQL 中
// `x IN ('a', NULL, 'b')` 对 x = NULL 的行求值为 **NULL（未知）而非 TRUE**，会被
// WHERE 过滤掉。步骤 1c 已规定未分类组**恒加入** groups，那么步骤 2 就必须把
// 未分类的行取回来 —— 否则"未分类列"永远是一个空列，"固定存在"只剩一个空壳。
//
// **组内排序键两种分组故意不同**（5.7.1 表格，不要"顺手统一"）：
//   - meta 分组：`n.updated_at DESC, t.note_id DESC, t.line_no ASC` —— 用户关注
//     "最近在推进哪个笔记的任务"；
//   - tag  分组：`t.line_no ASC` —— 同一篇笔记会出现在多个列，若按 updated_at 排，
//     同一笔记的行会在各列间呈现不同相对位置，读起来割裂。
//
// 两者共同的前缀都是 `grp ASC NULLS LAST`（**不可省略 NULLS LAST**：SQLite 在 ASC
// 下把 NULL 排最前，未分类行会落在结果集开头，与"未分类永远置于最右侧"相反）。
func kanbanTasksSQL(byTag bool, prop, base string, names []string) string {
	grp := grpExpr(byTag, prop)
	inPart := ""
	if len(names) > 0 {
		ph := make([]string, len(names))
		for i := range names {
			ph[i] = "?"
		}
		inPart = ` OR ` + grp + ` IN (` + strings.Join(ph, ", ") + `)`
	}
	orderTail := `, t.line_no ASC`
	if !byTag {
		orderTail = `, n.updated_at DESC, t.note_id DESC, t.line_no ASC`
	}
	return `SELECT t.id, n.uid, n.title, t.text, t.status, t.line_no, t.anchor_hash,
	               ` + grp + ` AS grp
	          FROM tasks t JOIN notes n ON n.id = t.note_id` + tagJoin(byTag) + `
	         WHERE ` + base + `
	           AND ( ` + grp + ` IS NULL` + inPart + ` )
	      ORDER BY grp ASC NULLS LAST` + orderTail
}

// kanbanTasksArgs 的参数顺序 = base → IN 列表的值（<GRP> 不带绑定参数）。
func kanbanTasksArgs(baseArgs []interface{}, names []string) []interface{} {
	args := append([]interface{}{}, baseArgs...)
	for _, n := range names {
		args = append(args, n)
	}
	return args
}

func tagColorSel(byTag bool) string {
	if !byTag {
		return ""
	}
	return `, tg.color`
}

// ── 5.7.2 拖拽改状态 ──────────────────────────────────────────────────

// TaskStatusInput 是 PUT /api/notes/:uid/task-status 的请求体（5.7.2）。
type TaskStatusInput struct {
	LineNo     int
	AnchorHash string
	Status     int
	Version    int
}

// TaskStatusResult 是该端点的成功响应（5.7.2：200 + { version, updatedAt }）。
type TaskStatusResult struct {
	Version   int    `json:"version"`
	UpdatedAt string `json:"updatedAt"`
}

// TaskMovedPayload 是 409 TASK_LINE_MOVED 随回的 `server` 字段（5.7.2：body 携带
// `{ 当前任务列表 }`，前端刷新该列并提示"任务已变化，请重试"）。
type TaskMovedPayload struct {
	Tasks []TaskItem `json:"tasks"`
}

// SetTaskStatus 用三级定位改一条任务行的状态（5.7.2）。
//
// 不用 tasks.id 定位（5.7.1：该表每次保存都重建，id 必然变化；多设备场景下 A 设备
// 一次自动保存就会让 B 设备持有的 id 全部失效）。改任务状态的实质是**改正文
// `- [ ]` ↔ `- [x]` 再走整篇保存**，用笔记 uid 定位与这一实质一致。
func SetTaskStatus(ctx context.Context, d *sql.DB, uid string, in TaskStatusInput, now string) (
	*TaskStatusResult, *ConflictPayload, *TaskMovedPayload, error) {

	var conflict *ConflictPayload
	var moved *TaskMovedPayload
	res := &TaskStatusResult{}

	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var id int64
		var title, content, updatedAt string
		var version int
		var deleted sql.NullString
		if err := conn.QueryRowContext(ctx,
			`SELECT id, title, content, version, COALESCE(updated_at,''), deleted_at
			   FROM notes WHERE uid = ?`, uid).
			Scan(&id, &title, &content, &version, &updatedAt, &deleted); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		if deleted.Valid {
			return apierr.New(apierr.InvalidArgument, "笔记在回收站中，请先恢复再编辑")
		}
		if version != in.Version {
			conflict = newConflictPayload(uid, version, title, content, updatedAt)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}

		// 第 1 级：按 (line_no, anchor_hash) 精确命中
		line := findTaskLine(ctx, conn, id, in.LineNo, in.AnchorHash)
		if line == 0 {
			// 第 2 级：行号漂移但内容未变 → 在该笔记的任务行里按 anchor_hash 重找
			line = findTaskByAnchor(ctx, conn, id, in.AnchorHash)
		}
		if line == 0 {
			// 第 3 级：仍找不到 → 409 TASK_LINE_MOVED + 当前任务列表
			return taskMoved(ctx, conn, id, &moved)
		}

		// 改正文：只动该行的 checkbox 那一个字符，其余字节原样保留
		newContent, ok := toggleTaskLine(content, line, in.Status != 0)
		if !ok {
			return taskMoved(ctx, conn, id, &moved)
		}

		// 走正常保存流程：版本历史 + 乐观锁（version 已在上面比对过，
		// UPDATE 仍带 version 条件做 CAS，与 5.2 同一套写法）
		if err := recordVersion(ctx, conn, id, title, content, now, false); err != nil {
			return err
		}
		r, err := conn.ExecContext(ctx,
			`UPDATE notes SET content = ?, word_count = ?,
			        version = version + 1, updated_at = ?
			  WHERE id = ? AND version = ?`,
			newContent, codePoints(newContent), now, id, in.Version)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			conflict = newConflictPayload(uid, version, title, content, updatedAt)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// 正文变了 → 三个派生索引必须同步重建（与 UpdateNote 一致）
		if err := RebuildLinks(ctx, conn, id, newContent, now); err != nil {
			return err
		}
		meta, err := currentMetadata(ctx, conn, id)
		if err != nil {
			return err
		}
		hits, truncated := scanMentions(newContent, id)
		if truncated {
			if meta, err = SetMentionTruncated(meta, true); err != nil {
				return err
			}
			// 【第十七轮 · A7】旁路 metadata 写统一递增 version（前端三方比较负责
			// 自动合并仅 metadata 不同的情形）。
			if _, err := conn.ExecContext(ctx,
				`UPDATE notes SET metadata = ?, version = version + 1, updated_at = ? WHERE id = ?`,
				meta, now, id); err != nil {
				return err
			}
		}
		if err := WriteMentions(ctx, conn, id, hits, now); err != nil {
			return err
		}
		if err := RebuildTasks(ctx, conn, id, newContent, now); err != nil {
			return err
		}
		if err := recordDailyStat(ctx, conn, id, content, newContent, now); err != nil {
			return err
		}
		// 【第十七轮 · A7】上面的 truncated 分支会再递增一次 version，重读以保证
		// 返回给前端的 res.Version 与库中真实值一致；否则客户端下次带着偏小的
		// version 保存会拿到一次误报的 409。
		var finalVersion int
		if err := conn.QueryRowContext(ctx,
			`SELECT version FROM notes WHERE id = ?`, id).Scan(&finalVersion); err != nil {
			return err
		}
		res.Version = finalVersion
		res.UpdatedAt = now
		return pruneVersions(ctx, conn, id, now)
	})
	if err != nil {
		return nil, conflict, moved, err
	}
	// 正文变化会影响图谱的悬空链接判定（5.5.4 表格：保存 → 清空整个缓存）
	ClearGraphCache()
	InvalidateSearchCache()
	return res, nil, nil, nil
}

// taskMoved 构造 409 TASK_LINE_MOVED 的 payload。
func taskMoved(ctx context.Context, conn *sql.Conn, noteID int64, out **TaskMovedPayload) error {
	tasks, err := currentTasks(ctx, conn, noteID)
	if err != nil {
		return err
	}
	*out = &TaskMovedPayload{Tasks: tasks}
	return apierr.New(apierr.TaskLineMoved, "任务行已变化，请重试")
}

// findTaskLine 第 1 级：按 (line_no, anchor_hash) 精确命中，返回行号（0 = 未命中）。
func findTaskLine(ctx context.Context, conn *sql.Conn, noteID int64, lineNo int, hash string) int {
	var got int
	err := conn.QueryRowContext(ctx,
		`SELECT line_no FROM tasks WHERE note_id = ? AND line_no = ? AND anchor_hash = ?`,
		noteID, lineNo, hash).Scan(&got)
	if err != nil {
		return 0
	}
	return got
}

// findTaskByAnchor 第 2 级：行号漂移但内容未变 → 按 anchor_hash 在该笔记内重找。
//
// **已知边界（方案书原文）**：若该笔记存在多条 text 与 anchor_hash 完全相同的任务行
// （如连续两行 `- [ ] 看书`），重定位会命中第一条、可能改到非用户拖拽的那一行。
// 此场景极少且刷新视图即恢复一致，不为此引入行级稳定标识（那会要求在正文中写入
// 标识符，违反正文纯净性）。
func findTaskByAnchor(ctx context.Context, conn *sql.Conn, noteID int64, hash string) int {
	var got int
	err := conn.QueryRowContext(ctx,
		`SELECT line_no FROM tasks WHERE note_id = ? AND anchor_hash = ?
		  ORDER BY line_no ASC LIMIT 1`, noteID, hash).Scan(&got)
	if err != nil {
		return 0
	}
	return got
}

// currentTasks 取该笔记当前的任务列表（409 时随回）。
func currentTasks(ctx context.Context, conn *sql.Conn, noteID int64) ([]TaskItem, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT line_no, text, status, anchor_hash FROM tasks
		  WHERE note_id = ? ORDER BY line_no ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TaskItem{}
	for rows.Next() {
		var it TaskItem
		if err := rows.Scan(&it.LineNo, &it.Text, &it.Status, &it.AnchorHash); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// toggleLineRe 用于替换单行的 checkbox 字符（保留缩进与列表符）。
var toggleLineRe = regexp.MustCompile(`^([ \t]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+\[)([ xX])(\])`)

// toggleTaskLine 把第 lineNo 行的 checkbox 改成目标状态，返回新正文。
//
// 只替换 checkbox 那**一个字符**，不动该行其余字节：用户的缩进、列表符、任务文本
// 后面的内容全部原样保留。
func toggleTaskLine(content string, lineNo int, done bool) (string, bool) {
	lines := strings.Split(content, "\n")
	idx := lineNo - 1
	if idx < 0 || idx >= len(lines) {
		return content, false
	}
	raw := lines[idx]
	ln := strings.TrimRight(raw, "\r")
	m := toggleLineRe.FindStringSubmatchIndex(ln)
	if m == nil {
		return content, false
	}
	want := " "
	if done {
		want = "x"
	}
	// m[4],m[5] 是第二个捕获组（checkbox 字符）
	lines[idx] = ln[:m[4]] + want + ln[m[5]:] + raw[len(ln):]
	return strings.Join(lines, "\n"), true
}

// currentMetadata 读回笔记当前 metadata，供提及截断标记使用。
func currentMetadata(ctx context.Context, conn *sql.Conn, noteID int64) (string, error) {
	var meta string
	if err := conn.QueryRowContext(ctx,
		`SELECT metadata FROM notes WHERE id = ?`, noteID).Scan(&meta); err != nil {
		return "{}", err
	}
	if meta == "" {
		return "{}", nil
	}
	return meta, nil
}
