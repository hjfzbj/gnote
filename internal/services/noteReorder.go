package services

import (
	"context"
	"database/sql"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 本文件是【第三十九轮】手动排序的服务端实现（用户第三十八轮提问"列表里能不能
// 把某篇上移/下移"，裁定"做，全局任意列表可拖"）。
//
// 口径总纲（详见 migrations/005_note_position.sql 的头部注释）：
//   · position 是**全局一条序**，每个列表视图都是它的过滤视图；
//   · 置顶仍前置（is_pinned DESC 是 ORDER BY 首键，设计书 1673–1686）；
//   · 每日笔记列表不参与（SortDaily 按日期）；
//   · 拖拽**不动 updated_at / version**：位置不是内容变更，否则"修改时间"视图
//     会跟着跳、自动保存的脏位语义也被污染（拖完一篇不该让它在"最近修改"里置顶）。

// positionStep 是相邻两篇的默认间隔。
//
// 取 1000 而不是 1：中点插入（拖到两篇中间）每次消耗一半间隔，1000 允许连续
// 约 10 次对插而不触发全表重排；重排一次要动全表，能省则省。
const positionStep = 1000

// nextPosition 返回"当前全局最大值 + positionStep"。
//
// 新建 / 复制 / 导入 / 每日笔记四类 INSERT 共用它：手动序下新内容落在**末尾**
// （Google Keep / OneNote 同款 —— 顺序是用户排的，新来者不插队）。调用方必须
// 已在写事务内（BEGIN IMMEDIATE 串行化，这里读到的 max 与随后 INSERT 之间
// 没有并发窗口）。
//
// MAX 走 `idx_notes_position`（position 是索引首列），O(log n)：
// 每次新建都要取一次，1 万篇的库也不能成全表扫。
func nextPosition(ctx context.Context, conn *sql.Conn) (int64, error) {
	var max sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT MAX(position) FROM notes`).Scan(&max); err != nil {
		return 0, err
	}
	return max.Int64 + positionStep, nil
}

// ReorderNoteInput 是 PUT /api/notes/:uid/reorder 的请求体。
//
// prev / next 是**当前列表视图里**目标位置的前后邻居（uid，可空）：
//   · 两个都给：插到这两篇之间；
//   · 只给 prev：插到 prev 之后（当前视图的末尾）；
//   · 只给 next：插到 next 之前（当前视图的开头）；
//   · 都不给：列表里只有这一篇，空操作（200，不改任何东西）。
//
// 用 uid 而不是"目标序号"：序号在分页 + 过滤视图下没有稳定含义（第几篇会随
// 筛选变化），而"排到 A 和 B 之间"是用户在当时屏幕上看到的真实关系。
type ReorderNoteInput struct {
	PrevUID *string `json:"prevUid"`
	NextUID *string `json:"nextUid"`
}

// ReorderNote 把 uid 那篇移到 prev 与 next 之间（第三十九轮：手动排序）。
//
// 失败模式全部显式报错，不静默：
//   · 笔记不存在 → 404；
//   · prev / next 传了但不存在 → 404（邻居失效就重算，不许猜）；
//   · prev / next 就是自己 → 400（前端防呆之外的后端兜底）；
//   · prev 排在 next 之后 → 400（传反了）；
//   · 间隔耗尽（next.position - prev.position < 2，没有整数中点可落）→
//     全表重排一次（renumberAll），再取中点。
func ReorderNote(ctx context.Context, d *sql.DB, uid string, in ReorderNoteInput, now string) (*Note, error) {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 1) 被拖的笔记。
		var curPos int64
		err := conn.QueryRowContext(ctx, `SELECT id, position FROM notes WHERE uid = ?`, uid).
			Scan(&id, &curPos)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "笔记不存在")
		}
		if err != nil {
			return err
		}

		// 2) 两个邻居的位置。邻居可以为空（拖到首 / 尾）。
		var prevPos, nextPos sql.NullInt64
		if in.PrevUID != nil && *in.PrevUID != "" {
			if *in.PrevUID == uid {
				return apierr.New(apierr.InvalidArgument, "prevUid 不能是被移动的笔记自己")
			}
			if err := conn.QueryRowContext(ctx,
				`SELECT position FROM notes WHERE uid = ?`, *in.PrevUID).Scan(&prevPos); err != nil {
				if err == sql.ErrNoRows {
					return apierr.New(apierr.NotFound, "prevUid 对应的笔记不存在")
				}
				return err
			}
		}
		if in.NextUID != nil && *in.NextUID != "" {
			if *in.NextUID == uid {
				return apierr.New(apierr.InvalidArgument, "nextUid 不能是被移动的笔记自己")
			}
			if err := conn.QueryRowContext(ctx,
				`SELECT position FROM notes WHERE uid = ?`, *in.NextUID).Scan(&nextPos); err != nil {
				if err == sql.ErrNoRows {
					return apierr.New(apierr.NotFound, "nextUid 对应的笔记不存在")
				}
				return err
			}
		}

		// 3) 按邻居推算新位置。
		newPos := curPos
		switch {
		case prevPos.Valid && nextPos.Valid:
			if prevPos.Int64 > nextPos.Int64 {
				// 前端传反了（prev 必须排在 next 之前）。相等是允许的 ——
				// position 无唯一约束，两篇同 position 时按 id 决胜，仍有序。
				return apierr.New(apierr.InvalidArgument, "prevUid 必须排在 nextUid 之前")
			}
			if nextPos.Int64-prevPos.Int64 < 2 {
				// 间隔耗尽：两篇之间没有整数中点可落。
				//
				// 触发条件：**同一对邻居之间连续约 10 次**中点插入
				// （1000 对折：500→250→125→62→31→15→7→3→1），或病态的
				// position 分布（多行同值，如历史数据被直接改过）。
				//
				// 解法是全表重排而不是局部重排：局部窗口（[prev, next] 内
				// 那几行）要按 1000 步长散开，(k-1)*1000 的跨度必然超过原
				// 窗口宽度（< 2），超出部分会把窗外行的相对顺序挤变形；
				// 而"逐步扩大窗口直到装得下"在密集数据下会发散（m39 实测
				// 推演确认）。全表重排按 (position, id) 顺序发号，任何分布
				// 下都保持全局相对顺序，且一次把事情做对。
				//
				// 成本：设计容量（9.1：上限 5 万篇）内是一次性 O(n) 更新，
				// 触发频率如上（连续对插同一 slot）—— 可接受，且没有更省的
				// 正确解（除非换成字符串 fractional index，那是另一个项目）。
				if err := renumberAll(ctx, conn); err != nil {
					return err
				}
				// 重排后重新读两个邻居的位置：不能假设 prev 落在窗口起点
				// （全表发号按 (position, id) 走，窗内可能有与他们同值的行）。
				if err := conn.QueryRowContext(ctx,
					`SELECT position FROM notes WHERE uid = ?`, *in.PrevUID).Scan(&prevPos); err != nil {
					return err
				}
				if err := conn.QueryRowContext(ctx,
					`SELECT position FROM notes WHERE uid = ?`, *in.NextUID).Scan(&nextPos); err != nil {
					return err
				}
			}
			// 重排后窗口内相邻两行相隔 1000，中点距两侧各 500，不会撞车。
			newPos = (prevPos.Int64 + nextPos.Int64) / 2
		case prevPos.Valid:
			// 插到 prev 之后（当前视图的末尾）。可能与窗口外某篇同 position
			// （它坐在 prev+1000 上），撞车时按 id 决胜 —— 稳定且可复现。
			newPos = prevPos.Int64 + positionStep
		case nextPos.Valid:
			newPos = nextPos.Int64 - positionStep
		default:
			// 列表里只有这一篇：位置无所谓，空操作。
			return nil
		}

		if newPos == curPos {
			return nil
		}
		// 4) 只改 position：不动 updated_at / version / 任何派生数据
		//    （见文件头：位置不是内容变更）。
		if _, err := conn.ExecContext(ctx,
			`UPDATE notes SET position = ? WHERE id = ?`, newPos, id); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetNoteByID(ctx, d, id)
}

// renumberAll 把全表按 (position, id) 顺序重排为 positionStep, 2*step, 3*step…
//
// 顺序与列表 ORDER BY 的内层键一致（is_pinned 前置键不受影响 —— 置顶段与
// 非置顶段各自内部保持原相对顺序，段间仍由 is_pinned 决定）。含回收站里的
// 笔记：它们也占着 position，一起发号才不会在恢复时插进别人中间。
//
// SELECT 走 idx_notes_position（position, id 正是索引列序）无排序；
// UPDATE 逐行走预编译语句。5 万篇内是一次性成本，见 ReorderNote 里的触发条件。
func renumberAll(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `SELECT id FROM notes ORDER BY position, id`)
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
	stmt, err := conn.PrepareContext(ctx, `UPDATE notes SET position = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i, id := range ids {
		if _, err := stmt.ExecContext(ctx, int64(i+1)*positionStep, id); err != nil {
			return err
		}
	}
	return nil
}
