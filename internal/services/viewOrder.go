package services

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 本文件是【第四十轮】手动排序的服务端实现，取代已删除的 noteReorder.go
// （第三十九轮的"全局一条序"模型被用户否定，见 migrations/006_view_note_order.sql）。
//
// 口径总纲：
//   · **顺序是视图的属性，不是笔记的属性**。每个列表视图（全部笔记 / 某文件夹 /
//     某标签 / 收藏 / 归档）各自保存一份位置序，存放在 view_note_order 表里，
//     以 view_key 分片。一个视图里排的序**不影响任何其他视图**。
//   · 置顶仍前置（is_pinned DESC 是 ORDER BY 首键，设计书 1673–1686）；
//   · 每日笔记列表不参与（SortDaily 按日期，日期即身份，第三十八轮口径）；
//   · 移动**不动 updated_at / version**：位置不是内容变更，否则"修改时间"视图
//     会跟着跳、自动保存的脏位语义也被污染。

// manualPosExpr 是手动序的排列表达式：视图内位置，未排序的按 id 兜底。
//
// 兜底偏移 manualUnsortedBase 必须大于任何中点插入能产生的值：位置从 1000 起步、
// 每次对折减半，理论上界远小于 1e9；而 notes.id 是自增主键，实际量级在几万到几
// 百万。取 1e9 既保证"未排序的整体排在已排序的后面"，也让兜底值随 id 单调递增
// （游标严格单调，分页不重不漏）。
const (
	manualPosExpr      = "COALESCE(vno.position, notes.id + 1000000000)"
	manualPositionStep = int64(1000)
)

// DeriveViewKey 由列表参数推导视图标识。客户端不传，服务端说了算。
//
// 与 ListParams.buildWhere 的收窄条件一一对应 —— 同一个 view_key 必须始终映射到
// 同一个可见集合，否则用户在视图 A 排的序会泄漏到视图 B。
func DeriveViewKey(p ListParams) string {
	if p.Daily {
		// 每日笔记列表按日期排，没有手动序。
		return ""
	}
	parts := []string{}
	switch {
	case p.TagID != nil:
		parts = append(parts, "tag:"+strconv.FormatInt(*p.TagID, 10))
	case p.TagPrefix != "":
		// 层级标签子树是**另一个视图**：点「工作」与点「工作/会议」看到的集合
		// 不同，顺序也应各自独立。
		parts = append(parts, "tagp:"+p.TagPrefix)
	case p.FolderID != nil:
		parts = append(parts, "folder:"+strconv.FormatInt(*p.FolderID, 10))
	}
	if p.Filter != "" && p.Filter != "all" {
		parts = append(parts, "f:"+p.Filter)
	}
	if p.From != "" {
		parts = append(parts, "from:"+p.From)
	}
	if p.To != "" {
		parts = append(parts, "to:"+p.To)
	}
	if len(parts) == 0 {
		return "all"
	}
	return strings.Join(parts, "|")
}

// ReorderNoteInput 是 PUT /api/notes/:uid/reorder 的请求体。
//
// prev / next 是**当前列表视图里**目标位置的前后邻居（uid，可空）：
//
//	· 两个都给：插到这两篇之间；
//	· 只给 prev：插到 prev 之后（当前视图的末尾）；
//	· 只给 next：插到 next 之前（当前视图的开头）；
//	· 都不给：视图里只有这一篇，空操作（200，不改任何东西）。
//
// 用 uid 而不是"目标序号"：序号在分页 + 过滤视图下没有稳定含义（第几篇会随
// 筛选变化），而"排到 A 和 B 之间"是用户在当时屏幕上看到的真实关系。
type ReorderNoteInput struct {
	PrevUID *string `json:"prevUid"`
	NextUID *string `json:"nextUid"`
}

// ReorderNoteInView 把 uid 那篇移到当前视图内 prev 与 next 之间。
//
// 失败模式全部显式报错，不静默：
//
//	· 笔记不存在 → 404；
//	· prev / next 不存在，或**不属于当前视图** → 404 / 400（邻居失效就重算，不许猜；
//	  跨视图的邻居会让顺序插到一个用户看不见的位置上，比报错更糟）；
//	· prev / next 就是自己 → 400（前端防呆之外的后端兜底）；
//	· prev 排在 next 之后 → 400（传反了）；
//	· 间隔耗尽（next.pos - prev.pos < 2，没有整数中点可落）→ 该视图内重排一次
//	  （renumberView），再取中点。
func ReorderNoteInView(ctx context.Context, d *sql.DB, viewKey string, p ListParams,
	uid string, in ReorderNoteInput) (*Note, error) {
	if viewKey == "" {
		return nil, apierr.New(apierr.InvalidArgument, "当前视图不支持手动排序")
	}
	// buildWhere 必须在**事务之外**算：它内部会查 `folders.is_system`（一次
	// d.QueryRow），而 db.WithWriteTx 已经占住了连接池里唯一的一条连接
	// （SQLite 单写连接）。在事务里再问 DB 会一直等不到连接 —— 表现为
	// reorder 请求挂到客户端超时，而不是报错（前一轮 m39 就是卡在这里）。
	//
	// 【视图级】语义上这里也只需要一次读：收窄条件（folderId / tagId / filter）
	// 与本次写入无关，事务内不会变。
	where, wargs, _, werr := p.buildWhere(ctx, d)
	if werr != nil {
		return nil, werr
	}
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 1) 被移动的笔记：必须存在，且必须真的在当前视图里可见。
		//
		// buildWhere 产出的片段里带**表名限定**（`notes.id` / `folder_id` /
		// `deleted_at` 等），那是给 `FROM notes`（不带别名）写的。这里必须保持
		// 同样的写法 —— 一旦写成 `FROM notes n`，片段里的 `notes.id` 就指不到
		// 别名 n（SQLite 会当成"不存在的表"报错）。
		visArgs := append([]interface{}{uid}, wargs...)
		var cnt int
		if err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM notes WHERE uid = ? AND `+strings.Join(where, " AND "),
			visArgs...).Scan(&cnt); err != nil {
			return err
		}
		if cnt == 0 {
			return apierr.New(apierr.NotFound, "笔记不存在或不在当前列表中")
		}
		var curPos int64
		if err := conn.QueryRowContext(ctx,
			`SELECT notes.id, `+manualPosExpr+`
			 FROM notes
			 LEFT JOIN view_note_order vno ON vno.note_id = notes.id AND vno.view_key = ?
			 WHERE notes.uid = ?`, viewKey, uid).Scan(&id, &curPos); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}

		// 2) 两个邻居的位置。邻居可以为空（排到首 / 尾）。
		//    位置一律按**本视图**的口径读（含 id 兜底），并校验邻居确实在视图内。
		var prevPos, nextPos sql.NullInt64
		readNeighbor := func(nuid string) (sql.NullInt64, error) {
			var np sql.NullInt64
			nArgs := append([]interface{}{viewKey, nuid}, wargs...)
			row := conn.QueryRowContext(ctx, `
				SELECT `+manualPosExpr+`
				FROM notes
				LEFT JOIN view_note_order vno ON vno.note_id = notes.id AND vno.view_key = ?
				WHERE notes.uid = ? AND `+strings.Join(where, " AND "), nArgs...)
			if err := row.Scan(&np); err != nil {
				if err == sql.ErrNoRows {
					return np, apierr.New(apierr.NotFound, "邻居笔记不存在或不在当前列表中")
				}
				return np, err
			}
			return np, nil
		}
		if in.PrevUID != nil && *in.PrevUID != "" {
			if *in.PrevUID == uid {
				return apierr.New(apierr.InvalidArgument, "prevUid 不能是被移动的笔记自己")
			}
			np, nerr := readNeighbor(*in.PrevUID)
			if nerr != nil {
				return nerr
			}
			prevPos = np
		}
		if in.NextUID != nil && *in.NextUID != "" {
			if *in.NextUID == uid {
				return apierr.New(apierr.InvalidArgument, "nextUid 不能是被移动的笔记自己")
			}
			nn, nerr := readNeighbor(*in.NextUID)
			if nerr != nil {
				return nerr
			}
			nextPos = nn
		}

		// 3) 按邻居推算新位置。
		//
		// `newPos` **没有"沿用原位置"的缺省值**：下面三个分支各自给出具体位置，
		// 既没有 prev 也没有 next 时无法定位，走 default 直接返回（第 224 行）。
		// 旧写法给的是 `newPos := curPos` —— 那个初值在不返回的分支里全被覆盖，
		// 是一处死赋值（ineffassign）。用零值声明，语义上也不暗示"可以沿用"。
		var newPos int64
		switch {
		case prevPos.Valid && nextPos.Valid:
			if prevPos.Int64 > nextPos.Int64 {
				// 前端传反了（prev 必须排在 next 之前）。相等是允许的 ——
				// 位置无唯一约束，两篇同值时按 id 决胜，仍有序。
				return apierr.New(apierr.InvalidArgument, "prevUid 必须排在 nextUid 之前")
			}
			if nextPos.Int64-prevPos.Int64 < 2 {
				// 间隔耗尽：两篇之间没有整数中点可落。
				//
				// 触发条件：**同一对邻居之间连续约 10 次**中点插入
				// （1000 对折：500→250→125→62→31→15→7→3→1）。
				//
				// 解法是**该视图内**重排而不是全表重排：重排只动当前视图的顺序行，
				// 其他视图的位置一个都不碰（这正是视图级模型的收益）。
				if err := renumberView(ctx, conn, viewKey); err != nil {
					return err
				}
				// 重排后重新读两个邻居的位置：不能假设 prev 落在窗口起点。
				np, nerr := readNeighbor(*in.PrevUID)
				if nerr != nil {
					return nerr
				}
				nn, nerr := readNeighbor(*in.NextUID)
				if nerr != nil {
					return nerr
				}
				prevPos, nextPos = np, nn
			}
			// 重排后窗口内相邻两行相隔 1000，中点距两侧各 500，不会撞车。
			newPos = (prevPos.Int64 + nextPos.Int64) / 2
		case prevPos.Valid:
			// 插到 prev 之后（当前视图的末尾）。可能与视图外某篇同位置
			// （兜底值区），撞车时按 id 决胜 —— 稳定且可复现。
			newPos = prevPos.Int64 + manualPositionStep
		case nextPos.Valid:
			newPos = nextPos.Int64 - manualPositionStep
		default:
			// 视图里只有这一篇：位置无所谓，空操作。
			return nil
		}

		if newPos == curPos {
			return nil
		}
		// 4) 只写视图内的顺序行：不动 notes 的任何列，不动 updated_at / version。
		//    未排序的笔记第一次被排时插入新行；已排过的原地更新。
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO view_note_order(view_key, note_id, position) VALUES(?, ?, ?)
			ON CONFLICT(view_key, note_id) DO UPDATE SET position = excluded.position`,
			viewKey, id, newPos); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetNoteByID(ctx, d, id)
}

// renumberView 把**某个视图**内已排序的笔记按 (position, id) 重排为
// 1000, 2000, 3000…
//
// 只重排该视图自己的顺序行，不碰其他视图 —— 全局一条序时代这等价于全表重排，
// 视图级之后成本随视图大小而不是库大小增长。
//
// 含回收站里的笔记：它们也可能有顺序行，一起发号才不会在恢复时插进别人中间。
func renumberView(ctx context.Context, conn *sql.Conn, viewKey string) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT vno.note_id
		FROM view_note_order vno JOIN notes n ON n.id = vno.note_id
		WHERE vno.view_key = ?
		ORDER BY vno.position, n.id`, viewKey)
	if err != nil {
		return err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return nil
	}
	stmt, err := conn.PrepareContext(ctx, `
		UPDATE view_note_order SET position = ? WHERE view_key = ? AND note_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i, id := range ids {
		if _, err := stmt.ExecContext(ctx, int64(i+1)*manualPositionStep, viewKey, id); err != nil {
			return err
		}
	}
	return nil
}
