package services

// 封面（`metadata.cover`）的服务端口径（第六十八轮）。
//
// 封面不是"另一套存储"：它就是**一个附件**，`metadata.cover` 里只存该附件的
// uid。第七轮实现里存的是整条路径 `/api/attachments/<uid>/content`，而第二栏
// 的卡片（`NoteCard.vue`）按 `cover` **是 uid** 来拼 URL —— 于是列表里拼出
// `/api/attachments//api/attachments/<uid>/content/content`，必然 404，卡片
// 永远不显示封面。同一份数据两处口径不一致，是本轮"封面功能存在 bug"的根。
//
// 现在统一为 uid，并由 `AttachmentUIDFromCover` 兼容历史数据（存量行仍是整条
// 路径），新旧都能读出来 —— 不做数据迁移也能自洽。

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// coverPathPrefix 是附件内容的 URL 前缀（历史写法里 cover 的值）。
const coverPathPrefix = "/api/attachments/"

// AttachmentUIDFromCover 从 `metadata.cover` 的取值里取出附件 uid。
//
// 接受两种形态：
//   - 新写法：`<uid>`
//   - 历史写法：`/api/attachments/<uid>/content`
//
// 其它形态（外链 `https://…`、空串、带路径分隔的可疑值）一律返回空 —— 空表示
// "拿不到可释放的附件"，调用方据此**只清 metadata、不去动附件表**，绝不能拿
// 一个猜出来的串去删别人的附件。
func AttachmentUIDFromCover(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, coverPathPrefix); i >= 0 {
		rest := s[i+len(coverPathPrefix):]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	// 外链或其它带结构的值：不是附件，不认。
	if strings.ContainsAny(s, "/:?#") {
		return ""
	}
	return s
}

// decodeMetaObj 把 metadata JSON 解成 map；空串与非法 JSON 都返回空 map。
//
// 返回 ok=false 只用于"该字段根本不存在"的判定，避免把坏 JSON 当成"有封面"。
func decodeMetaObj(meta string) (map[string]interface{}, bool) {
	meta = strings.TrimSpace(meta)
	if meta == "" || meta == "null" {
		return map[string]interface{}{}, false
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		return map[string]interface{}{}, false
	}
	return m, true
}

// dropCoverKey 返回"去掉 cover 键"后的 metadata JSON。
func dropCoverKey(meta string) (string, error) {
	m, ok := decodeMetaObj(meta)
	if !ok {
		return "{}", nil
	}
	delete(m, "cover")
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// coverValue 返回 metadata 里 cover 的原始字符串（没有 cover 键或解析失败时为空）。
//
// 与 `dropCoverKey` 互补：一个读、一个删。判断"封面是否变了"必须比原始值而不是
// 比 uid —— 历史数据里存的是整条路径，直接比 uid 会把"同一条路径"误判成没变。
func coverValue(meta string) string {
	m, ok := decodeMetaObj(meta)
	if !ok {
		return ""
	}
	s, _ := m["cover"].(string)
	return strings.TrimSpace(s)
}

// ReleaseReplacedCover 在保存成功后处理"封面被替换 / 被清空"（第十七轮 · A11）。
//
// 为什么需要：`metadata.cover` 指向的是一个普通附件行，替换封面只是改了这个字段，
// 旧附件行仍然挂在 `note_id` 上 —— 于是它既不进待清理队列、也不被任何清理任务
// 看到，只能等这篇笔记被彻底删除才释放。用户反复换封面就会一直涨磁盘，而附件
// 列表里点删除又会因为"正文没引用"提示 404（用户理解不了这种不一致）。
//
// 保守条件：只有**全库现行零引用**（正文 / 封面，不含历史版本）才标记待清理；
// 标记后仍有 30 天宽限期与孤儿队列兜底，可从"立即清理"页面恢复关联。
//
// 【第二十六轮】与 ReleaseRemovedBodyAttachments 共用 `currentAttachmentRefNote`：
// 历史版本里还留着这张图不该让它一直挂在 note_id 上、界面显示"已被笔记引用"。
// 版本引用只阻止**物理删除**（filterOrphanVictims），不阻止进队列。
func ReleaseReplacedCover(ctx context.Context, d *sql.DB, oldMeta, newMeta, now string) {
	oldRaw, newRaw := coverValue(oldMeta), coverValue(newMeta)
	if oldRaw == "" || oldRaw == newRaw {
		return
	}
	oldUID := AttachmentUIDFromCover(oldRaw)
	if oldUID == "" || oldUID == AttachmentUIDFromCover(newRaw) {
		return
	}
	if id, err := currentAttachmentRefNote(ctx, d, oldUID); err != nil || id != 0 {
		// 别的笔记 / 正文仍在用，或复查失败：保守地不动（多留一行只是占磁盘，
		// 误删不可恢复）。
		return
	}
	_ = MarkOrphan(ctx, d, oldUID, now)
}

// RemoveNoteCover 移除封面：清 `metadata.cover`，并把不再被引用的附件标为待清理。
//
// 为什么必须做成一个端点、而不是"前端清 metadata + 前端删附件"两件事：
//
//   - 第二件事有前提（"正文里没再引用这张图"），只有服务端能判定 —— 前端拿到
//     的是编辑器里可能尚未保存的正文，判不准就会删掉正文还在用的图；
//   - 两件事分头发请求，中间失败会停在"封面没了、附件还在"或者更糟的"附件没了、
//     正文里的图 404"。一个事务边界之内做完 metadata 部分，附件标记放在提交后，
//     失败时最坏只是"附件多留一行"，可以靠孤儿清理兜住，不会产生 404。
//
// 不加 version 会让改动被静默覆盖（见下方 A7 修正）：现在统一递增 version，
// `updated_at` 同步推进。幂等：没有 cover 键时直接返回当前笔记，不报错
// （用户连点两次不该看到红字）。
//
// 【第十七轮 · A7】旁路 metadata 写必须 `version = version + 1`：本端点改了
// metadata 却不递增 version 的话，设备 B 编辑器持旧 version + 旧 metadata 一次
// 普通 PUT 就会 CAS 通过、把本端点的改动静默覆盖（UI 还显示"已保存"）。递增后
// 旧 version 的保存会得到 409，这是正确行为（比静默覆盖好）；由前端三方比较
// 负责自动合并"仅 metadata 不同"的情形。
func RemoveNoteCover(ctx context.Context, d *sql.DB, uid, now string) (*Note, error) {
	var id int64
	var coverUID string
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var meta string
		var deleted sql.NullString
		if err := conn.QueryRowContext(ctx,
			`SELECT id, metadata, deleted_at FROM notes WHERE uid = ?`, uid).
			Scan(&id, &meta, &deleted); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		if deleted.Valid {
			return apierr.New(apierr.InvalidArgument, "笔记在回收站中，请先恢复再编辑")
		}
		m, ok := decodeMetaObj(meta)
		if !ok {
			return nil // 没有 metadata：无封面可移除
		}
		raw, has := m["cover"]
		if !has {
			return nil
		}
		if s, _ := raw.(string); s != "" {
			coverUID = AttachmentUIDFromCover(s)
		}
		next, err := dropCoverKey(meta)
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx,
			`UPDATE notes SET metadata = ?, aliases = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			next, aliasesFromMetadata(next), now, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	// 提交后：只有"全库都不再引用这个 uid"时才标记待清理。
	// 判错的代价不对称 —— 多留一行只是占点磁盘（有 30 天宽限期与孤儿队列兜底），
	// 误删则是别的笔记里的图直接 404、且不可恢复。
	//
	// 【第十七轮 · A3】原谓词只查本笔记 content（`WHERE id = ?`），别的笔记仍
	// 引用该 uid 时会被误判"无引用"→ 误标 orphan → 物理删除 → 别的笔记裂图。
	// 改为与 CountAttachmentRefs 同源的全库谓词：content + metadata 一起查
	// （含回收站笔记，其引用算"仍被引用"）。复查出错时保守地不标 orphan。
	if coverUID != "" {
		// 【第十七轮 · A3 / 第二十六轮】全库**现行**谓词（正文 + 封面），只查本笔记
		// 会把"别的笔记仍引用"误判成无引用 → 误标 orphan → 物理删除 → 裂图。
		// 历史版本引用不在这里挡：它只阻止物理删除（filterOrphanVictims 会保留
		// 这类行在待清理队列里），不该让"封面已移除"这个事实看不见。
		// 复查出错时保守地不标 orphan。
		if id, err := currentAttachmentRefNote(ctx, d, coverUID); err == nil && id == 0 {
			// 失败不影响"封面已移除"这个结果，故忽略错误（孤儿清理是兜底路径）。
			_ = MarkOrphan(ctx, d, coverUID, now)
		}
	}
	// P6：移除封面会改 metadata/aliases（可能影响搜索的 aliases 命中）。
	InvalidateSearchCache()
	return GetNoteByID(ctx, d, id)
}
