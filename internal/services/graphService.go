package services

// 5.5.4 关系图谱：中心化子图 + 硬上限的迭代式 BFS。

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"sync"

	"notes/internal/apierr"
)

// 图谱硬上限（5.5.4）。
const (
	GraphMaxNodes = 500
	GraphMaxEdges = 2000
	GraphMaxDepth = 3
)

// GraphNode 是图谱节点。
type GraphNode struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	IsArchived bool   `json:"isArchived"`
	Degree     int    `json:"degree"`
}

// GraphEdge 是图谱边。type 恒为 "link"（只查 note_links，见 5.5.4 第 4 条）。
type GraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Type   string `json:"type"`
}

// GraphResult 是 GET /api/graph 的响应体。
type GraphResult struct {
	Nodes     []GraphNode `json:"nodes"`
	Edges     []GraphEdge `json:"edges"`
	Truncated bool        `json:"truncated"`
}

// ── 缓存（5.5.4 第 6 条）────────────────────────────────────────────
//
// 一律"清空整个缓存"而非增量失效：缓存 key 是 center，而一次保存可能影响任意 center
// 的子图，增量失效的判定成本高于重建成本。

var (
	graphMu    sync.RWMutex
	graphCache = map[string]*GraphResult{}
)

// ClearGraphCache 清空整个图谱缓存。
//
// 调用时机（5.5.4 表格）：笔记保存、软删除、恢复、合并 —— **必须清空**。
// 归档 / 取消归档与移动文件夹 / 改标签不清空（节点集不变）。
func ClearGraphCache() {
	graphMu.Lock()
	graphCache = map[string]*GraphResult{}
	graphMu.Unlock()
}

// ── BFS ──────────────────────────────────────────────────────────────

// Graph 生成中心化子图。
func Graph(ctx context.Context, d *sql.DB, center string, depth, limit int, all bool) (*GraphResult, error) {
	if depth < 1 || depth > GraphMaxDepth {
		return nil, apierr.New(apierr.InvalidArgument, "depth 必须在 1–3 之间")
	}
	if limit <= 0 {
		limit = GraphMaxNodes
	}
	if limit > GraphMaxNodes {
		limit = GraphMaxNodes
	}
	// 第 1 步：uid → id。请求参数是 uid，而 note_links 两列存的都是 notes.id（整数）。
	// **uid 与 id 不可混用**，混用会得到空结果且不报错。
	//
	// mode=all 是**全图**模式，不以 center 为中心，故不需要这一步（也避免
	// center 传了一个不存在的 uid 时白白 404）。
	var centerID int64
	var centerUID string
	var err error
	if all {
		centerUID = "*all*"
	} else {
		centerID, centerUID, err = resolveCenter(ctx, d, center, all)
	}
	if err != nil {
		return nil, err
	}
	key := centerUID + "|" + strconv.Itoa(depth) + "|" + strconv.Itoa(limit) + "|" + boolFlag(all)
	graphMu.RLock()
	if cached, ok := graphCache[key]; ok {
		graphMu.RUnlock()
		return cached, nil
	}
	graphMu.RUnlock()

	var res *GraphResult
	var err2 error
	if all {
		// 5.5.4："若用户明确请求全图（mode=all），服务端按 is_archived=0 AND
		// deleted_at IS NULL 过滤后仍受 500 节点上限约束"。
		res, err2 = globalGraph(ctx, d, limit)
	} else {
		res, err2 = bfsGraph(ctx, d, centerID, depth, limit, all)
	}
	if err2 != nil {
		return nil, err2
	}
	graphMu.Lock()
	graphCache[key] = res
	graphMu.Unlock()
	return res, nil
}

func boolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// resolveCenter 把 center（uid）转成整数 id；为空时取最近编辑的笔记。
func resolveCenter(ctx context.Context, d *sql.DB, center string, all bool) (int64, string, error) {
	if center == "" {
		q := `SELECT id, uid FROM notes WHERE deleted_at IS NULL`
		if all {
			q += ` AND is_archived = 0`
		}
		q += ` ORDER BY updated_at DESC, id DESC LIMIT 1`
		var id int64
		var uid string
		err := d.QueryRowContext(ctx, q).Scan(&id, &uid)
		if err == sql.ErrNoRows {
			return 0, "", apierr.New(apierr.NotFound, "尚无笔记")
		}
		return id, uid, err
	}
	var id int64
	if err := d.QueryRowContext(ctx,
		`SELECT id FROM notes WHERE uid = ?`, center).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return 0, "", apierr.New(apierr.NotFound, "笔记不存在")
		}
		return 0, "", err
	}
	return id, center, nil
}

// globalGraph 是 mode=all 的全图模式（5.5.4）。
//
// 与 BFS 的区别：**不做以 center 为中心的扩散**，而是直接取全库节点
// （is_archived = 0 AND deleted_at IS NULL），仍受 500 节点上限约束，
// 边只取"两端都在节点集内"的那些，边数上限 2000。
//
// 【审查修正 M2.4-F2】方案书原文即要求 mode=all 走这套过滤与上限；
// 上一版实现把 all 仅用于"center 为空时挑最近编辑的笔记"，全图分支未落地。
func globalGraph(ctx context.Context, d *sql.DB, limit int) (*GraphResult, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT id, uid, title, is_archived FROM notes
		  WHERE is_archived = 0 AND deleted_at IS NULL
		  ORDER BY updated_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	info := map[int64]nodeMeta{}
	for rows.Next() {
		var id int64
		var m nodeMeta
		var arch int
		if err := rows.Scan(&id, &m.UID, &m.Title, &arch); err != nil {
			_ = rows.Close()
			return nil, err
		}
		m.IsArchived = arch != 0
		ids = append(ids, id)
		info[id] = m
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return &GraphResult{Nodes: []GraphNode{}, Edges: []GraphEdge{}}, nil
	}
	erows, err := d.QueryContext(ctx,
		`SELECT source_note_id, target_note_id FROM note_links
		  WHERE source_note_id IN (`+placeholders(len(ids))+`)
		    AND target_note_id IS NOT NULL`, toArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = erows.Close() }()
	edges := []GraphEdge{}
	degree := map[int64]int{}
	truncated := false
	for erows.Next() {
		var a, b int64
		if err := erows.Scan(&a, &b); err != nil {
			return nil, err
		}
		sf, ok1 := info[a]
		st, ok2 := info[b]
		if !ok1 || !ok2 {
			continue // 目标被归档或软删除 → 不是全图的边
		}
		if len(edges) >= GraphMaxEdges {
			truncated = true
			break
		}
		edges = append(edges, GraphEdge{Source: sf.UID, Target: st.UID, Type: "link"})
		degree[a]++
		degree[b]++
	}
	if err := erows.Err(); err != nil {
		return nil, err
	}
	// 节点集被 500 上限截断 → 结果不完整
	if len(ids) >= limit {
		truncated = true
	}
	nodes := make([]GraphNode, 0, len(ids))
	for _, id := range ids {
		m := info[id]
		nodes = append(nodes, GraphNode{
			UID: m.UID, Title: m.Title, IsArchived: m.IsArchived, Degree: degree[id],
		})
	}
	return &GraphResult{Nodes: nodes, Edges: edges, Truncated: truncated}, nil
}

// bfsGraph 迭代式广度优先，每轮一条 SQL，最多 depth 轮。
//
// 层间传递**一律用整数 id**；id → uid 的转换只在最后一步做。
func bfsGraph(ctx context.Context, d *sql.DB, centerID int64, depth, limit int, all bool) (*GraphResult, error) {
	visited := map[int64]bool{centerID: true}
	frontier := []int64{centerID}
	rawEdges := []struct{ from, to int64 }{}
	truncated := false

	for round := 0; round < depth && len(frontier) > 0 && !truncated; round++ {
		next := map[int64]bool{}
		for _, dir := range []string{"fwd", "rev"} {
			col, other := "source_note_id", "target_note_id"
			if dir == "rev" {
				col, other = "target_note_id", "source_note_id"
			}
			rows, err := d.QueryContext(ctx,
				`SELECT `+col+`, `+other+` FROM note_links
				  WHERE `+col+` IN (`+placeholders(len(frontier))+`) AND `+other+` IS NOT NULL`,
				toArgs(frontier)...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var a, b int64
				if err := rows.Scan(&a, &b); err != nil {
					_ = rows.Close()
					return nil, err
				}
				if dir == "rev" {
					a, b = b, a // 统一成 (source, target) 方向
				}
				rawEdges = append(rawEdges, struct{ from, to int64 }{a, b})
				if !visited[b] {
					next[b] = true
				}
			}
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
		// 每轮结束后若累计节点已达 limit，立即停止并置 truncated
		if len(visited)+len(next) >= limit {
			truncated = true
			ids := sortedKeys(next)
			for _, id := range ids {
				if len(visited) >= limit {
					break
				}
				visited[id] = true
			}
			break
		}
		frontier = sortedKeys(next)
		for _, id := range frontier {
			visited[id] = true
		}
	}
	if len(rawEdges) > GraphMaxEdges {
		rawEdges = rawEdges[:GraphMaxEdges]
		truncated = true
	}

	// 第 5 步：一次性取回节点的 uid / 标题 / 归档状态，**只在这一步做 id → uid 转换**。
	// deleted_at IS NULL 不可省：不补这一条，回收站里的笔记会作为正常节点出现在图谱上，
	// 而它在列表、搜索、反链面板里都不可见 —— 图谱成了唯一能看见已删笔记的入口。
	ids := sortedKeys(visited)
	info, err := nodeInfo(ctx, d, ids)
	if err != nil {
		return nil, err
	}
	// 多轮 BFS 可能把已被软删除的 id 收进节点集，这里统一剔除，
	// 并同步丢掉与之相连的边（否则会出现指向不存在节点的悬空边）。
	expanded := len(ids) > len(info)
	edges := []GraphEdge{}
	degree := map[int64]int{}
	for _, e := range rawEdges {
		sf, ok1 := info[e.from]
		st, ok2 := info[e.to]
		if !ok1 || !ok2 {
			continue
		}
		edges = append(edges, GraphEdge{Source: sf.UID, Target: st.UID, Type: "link"})
		degree[e.from]++
		degree[e.to]++
	}
	nodes := make([]GraphNode, 0, len(info))
	for _, id := range ids {
		n, ok := info[id]
		if !ok {
			continue
		}
		nodes = append(nodes, GraphNode{
			UID: n.UID, Title: n.Title, IsArchived: n.IsArchived, Degree: degree[id],
		})
	}
	if expanded {
		// 节点集因软删除过滤而缩小，说明结果不完整（至少一条边被丢弃）
		truncated = true
	}
	return &GraphResult{Nodes: nodes, Edges: edges, Truncated: truncated}, nil
}

type nodeMeta struct {
	UID        string
	Title      string
	IsArchived bool
}

func nodeInfo(ctx context.Context, d *sql.DB, ids []int64) (map[int64]nodeMeta, error) {
	out := make(map[int64]nodeMeta, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := d.QueryContext(ctx,
		`SELECT id, uid, title, is_archived FROM notes
		  WHERE id IN (`+placeholders(len(ids))+`) AND deleted_at IS NULL`, toArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var m nodeMeta
		var arch int
		if err := rows.Scan(&id, &m.UID, &m.Title, &arch); err != nil {
			return nil, err
		}
		m.IsArchived = arch != 0
		out[id] = m
	}
	return out, rows.Err()
}

func sortedKeys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}
