package services

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 笔记写操作：创建 / 更新（乐观锁）/ 回收站 / 开关 / 标签 / 移动 / 复制 / 合并 / 批量。

// ConflictPayload 是 3.1 要求随 409 回传的 `server` 字段。
//
// 字段与 3.1 的示例一一对应：uid / version / title / content / updatedAt。
// 前端拿 content 与本地编辑器内容做 diffLines 渲染冲突弹窗。
type ConflictPayload struct {
	UID       string `json:"uid"`
	Version   int    `json:"version"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	UpdatedAt string `json:"updatedAt"`
}

// newConflictPayload 统一构造 409 载荷（B6）。
//
// UpdatedAt 必须与 Version 同源、在同一事务里读取：前端冲突弹窗用"服务端最后
// 更新时间"告诉用户对方是什么时候改的。漏填会让 B 端看到 0001-01-01 或空串。
func newConflictPayload(uid string, version int, title, content, updatedAt string) *ConflictPayload {
	return &ConflictPayload{UID: uid, Version: version, Title: title,
		Content: content, UpdatedAt: updatedAt}
}

// ── uid ──────────────────────────────────────────────────────────────

// uidRe 是 1.3 / 5.17.3 的 uid 格式：22 字符 base64url（16 字节随机数）。
var uidRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// NewUID 生成服务端 uid（16 字节 crypto/rand → 22 字符 base64url）。
func NewUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ── 读取 ─────────────────────────────────────────────────────────────

// noteByID 按自增 id 读取（内部路由用 uid，故该函数主要服务回滚等已知 id 的场景）。
// 它**包含**回收站中的笔记 —— 调用方按需判定 deletedAt。
func GetNoteByID(ctx context.Context, d *sql.DB, id int64) (*Note, error) {
	n, err := scanNote(ctx, d, ` WHERE n.id = ?`, id)
	return n, err
}

// GetNote 按 uid 读取单篇（6.2：响应必须含 deletedAt）。
func GetNote(ctx context.Context, d *sql.DB, uid string) (*Note, error) {
	n, err := scanNote(ctx, d, ` WHERE n.uid = ?`, uid)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, apierr.New(apierr.NotFound, "笔记不存在")
	}
	return n, nil
}

// scanNote 读一行并附带标签（5.2.1：标签用二次查询，禁止 JOIN）。
func scanNote(ctx context.Context, d *sql.DB, where string, arg interface{}) (*Note, error) {
	var n Note
	var meta string
	var folderID sql.NullInt64
	var deleted sql.NullString
	var pinned, fav, arch int
	err := d.QueryRowContext(ctx,
		`SELECT n.id, n.uid, n.title, n.content, n.metadata, n.folder_id,
		        n.is_pinned, n.is_favorite, n.is_archived, n.deleted_at,
		        n.version, n.word_count, n.created_at, n.updated_at
		   FROM notes n`+where, arg).
		Scan(&n.ID, &n.UID, &n.Title, &n.Content, &meta, &folderID,
			&pinned, &fav, &arch, &deleted, &n.Version, &n.WordCount,
			&n.CreatedAt, &n.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n.IsPinned, n.IsFavorite, n.IsArchived = pinned != 0, fav != 0, arch != 0
	if folderID.Valid {
		v := folderID.Int64
		n.FolderID = &v
	}
	if deleted.Valid {
		v := deleted.String
		n.DeletedAt = &v
	}
	n.Metadata = json.RawMessage(meta)
	if len(n.Metadata) == 0 {
		n.Metadata = json.RawMessage(`{}`)
	}
	n.Tags = []TagRef{}
	rows, err := d.QueryContext(ctx,
		`SELECT t.id, t.name, COALESCE(t.color, '') FROM note_tags nt
		   JOIN tags t ON t.id = nt.tag_id WHERE nt.note_id = ? ORDER BY t.name`, n.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tr TagRef
		if err := rows.Scan(&tr.ID, &tr.Name, &tr.Color); err != nil {
			return nil, err
		}
		n.Tags = append(n.Tags, tr)
	}
	return &n, rows.Err()
}

// aliasesFromMetadata 从 metadata.aliases 数组拼出 aliases 列（7.1：必须是真实列）。
func aliasesFromMetadata(meta string) string {
	var m struct {
		Aliases []string `json:"aliases"`
	}
	if err := json.Unmarshal([]byte(meta), &m); err != nil {
		return ""
	}
	return strings.Join(m.Aliases, " ")
}

// ── 创建 ─────────────────────────────────────────────────────────────

// CreateNoteInput 是 POST /api/notes 的请求体（6.2）。
type CreateNoteInput struct {
	Title      string
	Content    string
	FolderID   *int64
	TemplateID *int64
	UID        string // 可选：客户端预生成（5.17.3 离线新建）
}

// CreateNote 新建笔记。
//
// uid 的处理：**服务端未收到才生成**；收到则校验格式（不符 400）与唯一性
// （冲突 409 UID_EXISTS，客户端重新生成后重试一次）。
func CreateNote(ctx context.Context, d *sql.DB, in CreateNoteInput, now string) (*Note, error) {
	uid := in.UID
	if uid != "" && !uidRe.MatchString(uid) {
		return nil, apierr.New(apierr.InvalidArgument, "uid 格式不符（须为 22 字符 base64url）")
	}
	content := in.Content
	if in.TemplateID != nil && content == "" {
		var tpl string
		err := d.QueryRowContext(ctx,
			`SELECT content FROM templates WHERE id = ?`, *in.TemplateID).Scan(&tpl)
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "模板不存在")
		}
		if err != nil {
			return nil, err
		}
		content = tpl
	}
	// 【审查修正 M2.4-F3】扫描放在 INSERT **之前**：超 200 KB 时要在 metadata 上打
	// mentionScanTruncated 标记（5.5.2"不静默丢失"），必须赶在写库前把 metadata 定下来。
	// 扫描只读内存倒排表，不碰数据库，放在事务外没有额外代价。
	preHits, preTruncated := scanMentions(content, 0)
	metaJSON := "{}"
	if preTruncated {
		metaJSON, _ = SetMentionTruncated(metaJSON, true)
	}

	var newID int64
	// 【审查修正 M2.4-F6】定向回填跑在事务内，而 UpdateMentionIndex 按 5.5.2 在
	// **提交后**才更新内存倒排表。必须在事务内、回填之前把本笔记的标题临时登记
	// 进倒排表，否则回填扫描时"新标题"还不是 key，历史笔记里的提及永远扫不出来。
	// undo 的撤销条件放在外层：事务失败**以及 COMMIT 失败**都要撤销，
	// 只靠闭包内的 err 判断会漏掉后者。
	var undoStage func()
	committed := false
	defer func() {
		if undoStage != nil && !committed {
			undoStage()
		}
	}()
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if uid == "" {
			u, err := NewUID()
			if err != nil {
				return err
			}
			uid = u
		}
		if in.FolderID != nil {
			var n int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM folders WHERE id = ?`, *in.FolderID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return apierr.New(apierr.NotFound, "文件夹不存在")
			}
		}
		// 显式预检而非依赖驱动的 UNIQUE 报错文本：ncruces 是 WASM 版 SQLite，
		// 其错误字符串形态不保证与 C 版一致，靠 `strings.Contains(err, "UNIQUE")`
		// 判定会在换驱动或换版本后静默退化成 500。此处已在 BEGIN IMMEDIATE 内，
		// 预检与 INSERT 之间不存在并发窗口。UNIQUE 约束仍是最后一道保险。
		if in.UID != "" {
			var dup int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM notes WHERE uid = ?`, uid).Scan(&dup); err != nil {
				return err
			}
			if dup > 0 {
				return apierr.New(apierr.UIDExists, "uid 已存在，请重新生成后重试")
			}
		}
		// 【第四十轮】手动排序改为视图级后，新建笔记**不再占任何位置**：
		// 位置存放在 view_note_order 里，只在用户显式排序时才写入。未排序的笔记
		// 在 manual 视图里按 id 兜底排在已排序的后面（"新来者不插队"的口径由
		// 兜底表达式保证，见 services/viewOrder.go 的 manualPosExpr）。
		res, err := conn.ExecContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
			                   word_count, created_at, updated_at)
			 VALUES(?, ?, ?, '', ?, ?, ?, ?, ?)`,
			uid, in.Title, content, metaJSON, in.FolderID, codePoints(content), now, now)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apierr.New(apierr.UIDExists, "uid 已存在，请重新生成后重试")
			}
			return err
		}
		newID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		// 5.5.3 回填：本笔记创建后，此前指向它 uid / 标题的悬空链接接上关系。
		// **都不改正文**，只补 target_note_id。
		if err := BackfillByUID(ctx, conn, newID, uid); err != nil {
			return err
		}
		if err := BackfillByTitle(ctx, conn, newID, in.Title); err != nil {
			return err
		}
		// 5.5.1：链接与提及都在**保存事务内**同步完成
		if err := RebuildLinks(ctx, conn, newID, content, now); err != nil {
			return err
		}
		if err := WriteMentions(ctx, conn, newID, preHits, now); err != nil {
			return err
		}
		// 5.5.2 定向回填：本笔记的标题是新出现的 key，历史笔记中可能已提到它。
		// 不做这件事，"新建笔记后历史提及不出现"就成了永久缺口。
		//
		// 回填内部的 scanMentions 走内存倒排表，因此必须先把新 key 登记进去
		// （见上方 F6 说明）；此时 newID 已由 INSERT 得到，登记时机正确。
		undoStage = StageMentionKeys(newID, uid, in.Title, "")
		if err := BackfillMentionsForKeys(ctx, conn, newID,
			changedMentionKeys("", "", in.Title, ""), now); err != nil {
			return err
		}
		// 5.7.1：tasks 是正文的派生索引，新建即要解析落表。
		if err := RebuildTasks(ctx, conn, newID, content, now); err != nil {
			return err
		}
		// 5.8.2：新建是一次保存，delta = 全篇码点数（old 视为空）。
		return recordDailyStat(ctx, conn, newID, "", content, now)
	})
	if err != nil {
		return nil, err
	}
	committed = true
	// 提交后再正式更新内存倒排表（5.5.2："同事务提交后更新内存"）。
	// 与上面的 StageMentionKeys 幂等：先按 mentionKeys[newID] 摘掉旧值再登记。
	UpdateMentionIndex(newID, uid, in.Title, "", now)
	ClearGraphCache()
	InvalidateSearchCache()
	return GetNoteByID(ctx, d, newID)
}

// ── 更新（乐观锁）───────────────────────────────────────────────────

// UpdateNoteInput 是 PUT /api/notes/:uid 的请求体（6.2）。
type UpdateNoteInput struct {
	Title    string
	Content  string
	Metadata json.RawMessage // 为 nil 表示不更新
	Version  int
}

// UpdateNote 保存整篇。version 不匹配 → 409 + 服务端最新内容（3.1）。
func UpdateNote(ctx context.Context, d *sql.DB, uid string, in UpdateNoteInput, now string) (*Note, *ConflictPayload, error) {
	var conflict *ConflictPayload
	var id int64
	// 保存前的 metadata 快照：提交后要拿它比较"封面是否被替换"（A11）。
	var oldMeta string
	// 【第二十六轮】保存前的正文快照：提交后要拿它算出"本次被删掉的附件引用"。
	// curContent 是事务闭包内的局部变量，必须提升出来才能跨提交边界使用。
	var oldContent string
	// P3：正文是否变化，事务内赋值、提交后还要用于跳过附件复查。
	var contentChanged bool
	// 同 CreateNote 的 F6：定向回填在事务内跑，新 key 需先临时登记；
	// 未提交（含 COMMIT 失败）时靠 undo 撤销。
	var undoStage func()
	committed := false
	defer func() {
		if undoStage != nil && !committed {
			undoStage()
		}
	}()
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var curTitle, curContent, curMeta, curUpdated string
		var curVersion int
		var deleted sql.NullString
		err := conn.QueryRowContext(ctx,
			`SELECT id, title, content, metadata, version, COALESCE(updated_at,''), deleted_at
			   FROM notes WHERE uid = ?`, uid).
			Scan(&id, &curTitle, &curContent, &curMeta, &curVersion, &curUpdated, &deleted)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "笔记不存在")
		}
		if err != nil {
			return err
		}
		if deleted.Valid {
			return apierr.New(apierr.InvalidArgument, "笔记在回收站中，请先恢复再编辑")
		}
		if curVersion != in.Version {
			conflict = newConflictPayload(uid, curVersion, curTitle, curContent, curUpdated)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// P3：派生索引只在正文真正变化时重算。改封面 / 别名 / 自定义属性时
		// title+content 逐字节未变，全量删插 note_links / tasks 与重写提及
		// 都是无效写放大（note_links/tasks 的 DELETE+INSERT 会产生 WAL 帧）。
		// ClearGraphCache / UpdateMentionIndex 等提交后链路仍无条件执行。
		contentChanged = curContent != in.Content
		// 5.9：每次改动**前**插入旧内容（普通编辑，参与 15 分钟去重窗口）
		//
		// 【第 32 轮 · 修真实缺陷】正文与标题**都没变**时不记。
		//
		// 保存端点同时承载"改正文"和"改属性"两种意图：改封面 / 改标签 / 改别名 /
		// 收藏归档都可能带着未变的 title+content 走一次 PUT。快照里**只有
		// title + content**（没有 metadata），所以这种保存会落一条与上一版逐字节
		// 相同的快照 —— 它恢复不出任何东西（封面不会因为恢复而回来），却实打实
		// 占掉"单篇最近 N 版"里的一个名额。用户反复换封面 30 次，正文的真实历史
		// 就被这 30 条空快照挤光了，而那才是版本历史存在的理由。
		//
		// 这与 Obsidian File Recovery 的口径一致：它按文件内容判定，内容没变不产
		// 快照。`force=true`（恢复 / 合并）不受此限 —— 那是"必留凭据"，见 recordVersion。
		if in.Title != curTitle || in.Content != curContent {
			if err := recordVersion(ctx, conn, id, curTitle, curContent, now, false); err != nil {
				return err
			}
		}
		meta := curMeta
		oldMeta = curMeta
		oldContent = curContent
		if len(in.Metadata) > 0 {
			meta = string(in.Metadata)
		}
		// 5.5.2 提及扫描放在 UPDATE **之前**：扫描超 200 KB 时要在 metadata 上打
		// mentionScanTruncated 标记，必须赶在写库前把 meta 定下来。
		// 扫描只读内存倒排表，不碰数据库，放在事务内没有持锁代价。
		hits, truncated := scanMentions(in.Content, id)
		if meta, err = SetMentionTruncated(meta, truncated); err != nil {
			return err
		}
		// 5.2：乐观锁是**单条原子 UPDATE ... WHERE uid=? AND version=?**，
		// `RowsAffected()==0` → 409。写成"先 SELECT 判断再无条件 UPDATE"会留下
		// 检查与写入之间的窗口；虽然本方案的单写连接池（8.1）已让该窗口闭合，
		// 但 CAS 才是可独立成立的写法 —— 它不依赖"一定在事务里"这个前提。
		res, err := conn.ExecContext(ctx,
			`UPDATE notes SET title = ?, content = ?, metadata = ?, aliases = ?,
			        word_count = ?, version = version + 1, updated_at = ?
			  WHERE id = ? AND version = ?`,
			in.Title, in.Content, meta, aliasesFromMetadata(meta),
			codePoints(in.Content), now, id, in.Version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			conflict = newConflictPayload(uid, curVersion, curTitle, curContent, curUpdated)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// 5.5.1：链接与提及与正文在同一事务内同步重建
		if contentChanged {
			if err := RebuildLinks(ctx, conn, id, in.Content, now); err != nil {
				return err
			}
		}
		// 【第二十轮 · P1】正文 / metadata 重新引用了待清理队列里的附件 ⇒ 就地拉回。
		// 与 MarkUnusedAttachments 成对：删了又加回来、补插刚上传的附件，都不该
		// 让那张图在"待清理"里继续倒计时（30 天后它会真的被删）。
		if err := rebindOrphanAttachments(ctx, conn, id,
			in.Content, meta, curContent, curMeta); err != nil {
			return err
		}
		/*
		 * 【第六十九轮】改名跟随：`[[标题]]` 与标题耦合，标题一改，全库指向它的
		 * wiki 链接必须同步改写（Obsidian 的 "Automatically update internal
		 * links"）。缺这一步的话 `[[ ]]` 就不能作为主语法定下来 —— 用户改一次
		 * 标题，所有引用同时变红。
		 *
		 * 必须放在本笔记的 UPDATE **之后**：改写完要重建源笔记的 note_links，
		 * 而那时按新标题才解析得到本笔记。
		 */
		if curTitle != in.Title {
			if err := RewriteWikiLinks(ctx, conn, id, curTitle, in.Title, now); err != nil {
				return err
			}
		}
		if contentChanged {
			if err := WriteMentions(ctx, conn, id, hits, now); err != nil {
				return err
			}
		}
		// 5.5.2 定向回填：本笔记**新出现或内容变了**的 key（5.5.2 末段判定口径），
		// 历史笔记中可能已提到它。未变化与已删除的 key 不处理。
		//
		// 同 F6：回填内部的 scanMentions 走内存倒排表，新 key 必须先登记进去，
		// 否则改名 / 新增别名后历史提及永远补不上。
		if keys := changedMentionKeys(curTitle, aliasesFromMetadata(curMeta),
			in.Title, aliasesFromMetadata(meta)); len(keys) > 0 {
			undoStage = StageMentionKeys(id, uid, in.Title, aliasesFromMetadata(meta))
			if err := BackfillMentionsForKeys(ctx, conn, id, keys, now); err != nil {
				return err
			}
		}
		// 5.7.1：正文变了 → tasks 必须重建（先删后插）。
		if contentChanged {
			if err := RebuildTasks(ctx, conn, id, in.Content, now); err != nil {
				return err
			}
		}
		// 5.8.2：增量统计只累计正增量，删除内容不倒扣目标进度。
		if err := recordDailyStat(ctx, conn, id, curContent, in.Content, now); err != nil {
			return err
		}
		return pruneVersions(ctx, conn, id, now)
	})
	if err != nil {
		return nil, conflict, err
	}
	committed = true
	n, err := GetNoteByID(ctx, d, id)
	if err != nil {
		return nil, nil, err
	}
	// 提交后：更新倒排表（旧 key 摘掉、新 key 登记）+ 清空图谱缓存（5.5.4）。
	// 别名取**写库后**的 metadata：客户端未传Metadata时 meta 沿用旧值，
	// 直接读回可保证与库中一致。
	UpdateMentionIndex(id, n.UID, n.Title, aliasesFromMetadata(string(n.Metadata)), n.UpdatedAt)
	ClearGraphCache()
	InvalidateSearchCache()
	// 【第十七轮 · A11】封面被替换时，旧附件若全库零引用就立刻进待清理队列。
	// 放在提交后：标记 orphan 是另一笔写事务，且失败不该回滚这次保存。
	ReleaseReplacedCover(ctx, d, oldMeta, string(n.Metadata), now)
	// 【第二十六轮】正文里被整段删掉的图片 markdown 同理：用户已经保存，
	// 这张图就必须立刻出现在待清理队列，而不是等次日 04:00 的补标（还被
	// 24 h 宽限与版本闸门卡住）。只处理"旧有、新无"的 uid，不动一直在用的图。
	// P3：正文未变时不可能有"本次删掉的附件引用"，跳过这次全表复查。
	if contentChanged {
		ReleaseRemovedBodyAttachments(ctx, d, oldContent, in.Content, now)
	}
	return n, nil, nil
}

// ── 回收站（5.2.2）──────────────────────────────────────────────────

/*
trashKeepOriginCTE 是"软删除时把**原位置**一并记下来"的唯一 SQL 出口。

为什么必须收成一个常量：软删除有三个入口 —— 单篇 `TrashNote`、批量
`BatchNotes{trash}`、以及"删除文件夹"那条路径（folderService，语义不同，
它把整棵子树的笔记一起收进回收站）。前两个改的是**同一批列**，只要有一个
入口漏写，用户就会遇到"从这里删掉的笔记恢复后位置不对、从那里删的又对"这种
按入口分裂的行为 —— 而这正是第 30 轮只修单篇、批量仍然漏写的后果：

	· `trashed_folder_path`（011）：恢复时挂回原文件夹；
	· `trashed_daily_date`（016）：恢复时挂回原本那一天的日历/时间线。

两列都用 COALESCE：笔记没有文件夹 / 不是每日笔记时，不能把已有的值抹掉
（例如"删除文件夹"已经写过路径，用户又在回收站里再删一次）。

递归 CTE 算**全表路径**（`json_array` 逐级追加），因为恢复要按整条路径
逐级查找、缺哪级补哪级。`parent_id IS NULL` 的判法等见 restoreFolderPath。
*/
const trashKeepOriginCTE = `
WITH RECURSIVE tree(id, path) AS (
    SELECT id, json_array(name) FROM folders WHERE parent_id IS NULL
    UNION ALL
    SELECT f.id, json_insert(tree.path, '$[#]', f.name)
    FROM folders f JOIN tree ON f.parent_id = tree.id
)`

// trashOriginSQL 拼出"记录原位置"的两列赋值，参数只有 `now`。
func trashOriginSQL() string {
	return trashKeepOriginCTE + `
UPDATE notes
SET deleted_at          = ?,
    trashed_folder_path = COALESCE(
        (SELECT path FROM tree WHERE tree.id = notes.folder_id),
        trashed_folder_path),
    trashed_daily_date  = COALESCE(
        (SELECT date FROM daily_notes WHERE note_id = notes.id),
        trashed_daily_date)
WHERE `
}

// TrashNote 软删除。附件**不受影响**（保留关联，恢复后立即可用）。
func TrashNote(ctx context.Context, d *sql.DB, uid, now string) error {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if err := conn.QueryRowContext(ctx,
			`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		// 【第 30 轮 · B15】软删时把**当前文件夹路径**一并记进
		// trashed_folder_path。此前只有"删除文件夹"那条路径会写它（011 迁移），
		// 而用户直接删除笔记时 folder_id 仍指向原文件夹、路径列为空；之后若该
		// 文件夹被删除，`ON DELETE SET NULL` 会把 folder_id 抹成 NULL，恢复时
		// 既没有 folder_id 也没有路径 ⇒ 笔记静默落到"未归类"，界面还显示不出
		// 原位置。两者取其一即可复原，故这里补齐另一半。
		//
		// 【第 31 轮】同一处再补 `trashed_daily_date`（016）：每日笔记的映射行
		// 在软删除时不会被清掉，但下一次点「今日笔记」就会被 GetOrCreate 删掉
		// 并另建一篇 —— 之后恢复回来，那一天的日历与时间线仍然是空的。
		res, err := conn.ExecContext(ctx, trashOriginSQL()+
			`uid = ? AND deleted_at IS NULL`, now, uid)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "笔记不存在或已在回收站")
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 软删除 → 摘掉倒排表 key（倒排表只收录 deleted_at IS NULL 的笔记）
	// + 清空图谱缓存（5.5.4 表格：软删除**必须清空**）
	DropMentionIndex(id)
	ClearGraphCache()
	InvalidateSearchCache()
	return nil
}

// RestoreNote 从回收站恢复。
//
// 【第八十轮】**按原路径把笔记挂回它原来所在的文件夹**。
//
// 删除文件夹时（见 DeleteFolder / 011 迁移）每篇受影响笔记的 `trashed_folder_path`
// 被记成 `["工作","项目A"]`；恢复时逐级查找，缺哪级补哪级。这样"删错了文件夹"
// 才是真的可挽回 —— 以前恢复出来的笔记全落在"未归类"，用户要手工重建整条层级。
//
// 补建是**幂等**的：同名同级文件夹已存在就复用它（按 `parent_id + name` 查），
// 不会因为反复恢复同一批笔记而堆出一排同名文件夹。
//
// 用户直接删除的笔记（不经文件夹）这一列为 NULL，行为与从前完全一致。
//
// 【第 31 轮】恢复逻辑收进 `restoreOneNoteTx`：批量恢复（`BatchNotes{restore}`）
// 此前是 `UPDATE notes SET deleted_at = NULL` 一条 SQL 打天下 —— 既不按原路径
// 挂回，也不清 `trashed_folder_path`，于是"单篇删除能恢复到位、多选删除恢复后
// 全落未归类"。同一件事必须只有一份实现，否则两个入口迟早会分裂。
func RestoreNote(ctx context.Context, d *sql.DB, uid string) error {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if err := conn.QueryRowContext(ctx,
			`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		ok, err := restoreOneNoteTx(ctx, conn, id)
		if err != nil {
			return err
		}
		if !ok {
			// 行在、但不在回收站：重复恢复必须报错而不是静默成功，
			// 否则前端那句"已恢复"就成了谎话。
			return apierr.New(apierr.NotFound, "笔记不在回收站")
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 恢复 → 重新登记倒排表 key + 清空图谱缓存（5.5.4 表格：恢复**必须清空**）
	var title, aliases, updatedAt string
	if e := d.QueryRowContext(ctx,
		`SELECT title, aliases, COALESCE(updated_at, '') FROM notes WHERE id = ?`, id).
		Scan(&title, &aliases, &updatedAt); e == nil {
		UpdateMentionIndex(id, uid, title, aliases, updatedAt)
	}
	ClearGraphCache()
	InvalidateSearchCache()
	return nil
}

/*
restoreOneNoteTx 在**事务内**把一篇笔记恢复原位，返回"是否真的从回收站恢复了一篇"。

三步，缺一步就会出现一类"恢复了但位置不对/身份没了"的静默缺陷：

	① **文件夹**：`folder_id` 还指着现有文件夹就保持不动（用户删的只是笔记，
	   文件夹没被删）；`folder_id` 为 NULL 且记了原路径，就按路径逐级重建并挂回。
	② **每日笔记**：原本属于某一天的，把 `daily_notes` 映射写回去（`INSERT OR
	   IGNORE`：那一天若已被新建的今日笔记占用，就让位，不抢占别人的映射）。
	③ **清标记**：`trashed_folder_path` / `trashed_daily_date` 必须清空。不清的话，
	   下一次删除（folder_id 为 NULL 时）会被 `COALESCE` 保留成陈旧值 —— 用户把
	   笔记移到收件箱后再删，恢复时却飞回几年前那个文件夹。

`WHERE ... AND deleted_at IS NOT NULL` 同时是并发保护：两个标签页同时点"恢复"，
第二次的 RowsAffected 为 0，返回 false 由调用方报 404（幂等语义由调用方决定）。
*/
func restoreOneNoteTx(ctx context.Context, conn *sql.Conn, id int64) (bool, error) {
	var folderID sql.NullInt64
	var pathJSON, dailyDate sql.NullString
	qerr := conn.QueryRowContext(ctx,
		`SELECT folder_id, trashed_folder_path, trashed_daily_date FROM notes
		 WHERE id = ? AND deleted_at IS NOT NULL`, id).Scan(&folderID, &pathJSON, &dailyDate)
	if qerr == sql.ErrNoRows {
		return false, nil
	}
	if qerr != nil {
		return false, qerr
	}

	// ① 只有"当前没有归属、且确实记了原路径"时才需要重建文件夹。
	var restoreTo sql.NullInt64
	if !folderID.Valid && pathJSON.Valid && pathJSON.String != "" {
		var segs []string
		if err := json.Unmarshal([]byte(pathJSON.String), &segs); err == nil && len(segs) > 0 {
			fid, err := restoreFolderPath(ctx, conn, segs, NowISO())
			if err != nil {
				return false, err
			}
			restoreTo = sql.NullInt64{Int64: fid, Valid: true}
		}
	}

	var res sql.Result
	var err error
	if restoreTo.Valid {
		res, err = conn.ExecContext(ctx,
			`UPDATE notes SET deleted_at = NULL, folder_id = ?,
			                  trashed_folder_path = NULL, trashed_daily_date = NULL
			 WHERE id = ? AND deleted_at IS NOT NULL`, restoreTo.Int64, id)
	} else {
		// 路径缺失（或文件夹还在）：保持 folder_id 原样，只清残留标记。
		res, err = conn.ExecContext(ctx,
			`UPDATE notes SET deleted_at = NULL,
			                  trashed_folder_path = NULL, trashed_daily_date = NULL
			 WHERE id = ? AND deleted_at IS NOT NULL`, id)
	}
	if err != nil {
		return false, err
	}
	n, rerr := res.RowsAffected()
	if rerr != nil {
		return false, rerr
	}
	if n == 0 {
		return false, nil
	}

	// ② 每日笔记：把日期身份还给它。`INSERT OR IGNORE` 让"那天已经有新笔记"
	// 的情况安全退化为"作为普通笔记恢复"，绝不覆盖现有映射。
	if dailyDate.Valid && dailyDate.String != "" {
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO daily_notes(date, note_id) VALUES(?, ?)`,
			dailyDate.String, id); err != nil {
			return false, err
		}
	}
	return true, nil
}

// restoreFolderPath 按路径逐级查找文件夹，缺哪级补哪级，返回最后一级的 id。
//
// 名字带 `restore` 前缀而不是 `ensureFolderPath`：importService 里已有一个
// 同名的、语义完全不同的函数（它按导入包里的层级建树），重名会让两者的调用点
// 相互误读，编译也直接失败。
//
// `parent_id IS ?` 而不是 `= ?`：根级文件夹的 parent_id 是 NULL，`= NULL`
// 永远不成立（SQL 三值逻辑），那样每一级都会新建一个重复的根文件夹。
func restoreFolderPath(ctx context.Context, conn *sql.Conn, segs []string, now string) (int64, error) {
	var parent sql.NullInt64
	for _, name := range segs {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var id int64
		err := conn.QueryRowContext(ctx,
			`SELECT id FROM folders WHERE parent_id IS ? AND name = ? ORDER BY id ASC LIMIT 1`,
			parent, name).Scan(&id)
		if err == sql.ErrNoRows {
			// 排在同级末尾：`sort_order` 取同级最大值 + 1，保证用户看到的顺序
			// 与删除前一致（同级其它文件夹的相对次序不变）。
			var next int
			_ = conn.QueryRowContext(ctx,
				`SELECT COALESCE(MAX(sort_order), -1) + 1 FROM folders WHERE parent_id IS ?`,
				parent).Scan(&next)
			res, ierr := conn.ExecContext(ctx,
				`INSERT INTO folders(name, parent_id, is_system, sort_order, created_at)
				 VALUES(?, ?, 0, ?, ?)`, name, parent, next, now)
			if ierr != nil {
				return 0, ierr
			}
			nid, ierr := res.LastInsertId()
			if ierr != nil {
				return 0, ierr
			}
			id = nid
		} else if err != nil {
			return 0, err
		}
		parent = sql.NullInt64{Int64: id, Valid: true}
	}
	if !parent.Valid {
		return 0, apierr.New(apierr.InvalidArgument, "原文件夹路径为空")
	}
	return parent.Int64, nil
}

// DeletePermanent 彻底删除，并把该笔记的附件标记待清理（5.2.2）。
func DeletePermanent(ctx context.Context, d *sql.DB, uid, now string) error {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if err := conn.QueryRowContext(ctx,
			`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		if err := markOrphaned(ctx, conn, []int64{id}, now); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `DELETE FROM notes WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	DropMentionIndex(id)
	ClearGraphCache()
	InvalidateSearchCache()
	return nil
}

// markOrphaned 把一批笔记的附件标记为待清理。
//
// 软删到回收站（TrashNote）不走这里：回收站笔记的附件保持 orphaned_at IS NULL，
// 否则"笔记还在回收站、附件已被物理删除"，恢复后图片全失效（5.2.2）。
//
// 【第十七轮 · A2】原实现按 note_id IN (...) 批量标 orphan，不查别的笔记是否
// 仍引用同一 uid —— 两篇笔记共用一张图时，删掉其中一篇会让另一篇 30 天后裂图。
// 现在逐条复查"剩余其它笔记"（排除本次待删 ids，含回收站笔记不过滤 deleted_at，
// 因为回收站可恢复）的 content / metadata：仍被引用则重绑 note_id 并清
// orphaned_at，零引用才标 orphan。
func markOrphaned(ctx context.Context, conn *sql.Conn, ids []int64, now string) error {
	if len(ids) == 0 {
		return nil
	}
	// 取出这批笔记名下、尚未脱离的附件。
	rows, err := conn.QueryContext(ctx,
		fmt.Sprintf(`SELECT id, uid FROM attachments
		  WHERE note_id IN (%s) AND orphaned_at IS NULL`, placeholders(len(ids))),
		toArgs(ids)...)
	if err != nil {
		return err
	}
	type candidate struct {
		id  int64
		uid string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.uid); err != nil {
			_ = rows.Close()
			return err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	// 引用复查共用同一批 ids；instr 谓词含 content + metadata，
	// 且**不加 deleted_at IS NULL**：软删到回收站的笔记仍可恢复，其引用算"仍被引用"。
	//
	// 【第十七轮 · A9】`note_versions` 也要查：历史版本快照里的
	// `/api/attachments/<uid>/content` 同样是"还有人要用这张图"。被删笔记自己的
	// 版本会随笔记级联删除，故用 `note_id NOT IN (...)` 排除本批 —— 其余笔记的
	// 版本仍可能引用同一个 uid（两篇笔记粘贴过同一段正文）。
	// 【第二十三轮】占位符顺序**必须与 SQL 文本逐字对应**。
	//
	// 原实现是 `WHERE instr(attach_refs, ?) > 0 AND note_id NOT IN (%s)`，而参数
	// 传的是 `append(toArgs(ids), " "+c.uid+" ")` —— 先 ids 后 uid 串，与 SQL 里
	// 的占位符**正好错位**：
	//   · instr(attach_refs, <被删笔记的数字 id>) —— SQLite 把整数 9 当文本 '9'
	//     做子串匹配，只要某版本的 attach_refs 里恰好含字符 '9' 就命中；
	//   · note_id NOT IN (" uid ") —— 字符串转数字为 0，等于不排除任何行。
	// 后果是硬删笔记时，附件可能被重绑到一篇**毫不相关**的笔记上（真实复现：
	// 附件本应重绑给正文引用它的 N5，却挂到了 N3 名下，只因 N3 的某个版本快照
	// 含 `_9vqomz` 这一段）。而真正的引用者被跳过 —— 该笔记再被删除时，
	// 这个附件就成为孤儿，30 天后被清理。
	//
	// 因此把 `note_id NOT IN` 写在前面，让参数顺序（ids…, " uid "）与文本一致。
	verSQL := fmt.Sprintf(`SELECT note_id FROM note_versions
		  WHERE note_id NOT IN (%s) AND instr(attach_refs, ?) > 0
		  LIMIT 1`, placeholders(len(ids)))
	refSQL := fmt.Sprintf(`SELECT id FROM notes
		  WHERE id NOT IN (%s)
		    AND %s
		  LIMIT 1`, placeholders(len(ids)), noteRefsAttachmentExpr("notes", "?"))
	for _, c := range candidates {
		var refID int64
		verArgs := append(toArgs(ids), " "+c.uid+" ")
		err := conn.QueryRowContext(ctx, verSQL, verArgs...).Scan(&refID)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows {
			refID = 0
			bodyArgs := append(toArgs(ids), c.uid, c.uid)
			err := conn.QueryRowContext(ctx, refSQL, bodyArgs...).Scan(&refID)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
		}
		if refID != 0 {
			// 仍被其它笔记引用：重绑到引用者、保持 orphaned_at 为 NULL，
			// 保证后续不会被定时任务 ① 补记反复当孤儿处理。
			if _, e := conn.ExecContext(ctx,
				`UPDATE attachments SET note_id = ?, orphaned_at = NULL,
				        force_deleted_at = NULL WHERE id = ?`, refID, c.id); e != nil {
				return e
			}
			continue
		}
		// 零引用：标 orphan（COALESCE 保留首次脱离时刻，符合 R6 不重置脱离时间）。
		//
		// 【第二十一轮】同时清 `kept_at`：它的语义是"用户显式要求保留这篇笔记里的
		// 这个文件"（恢复关联时写入）。笔记已被彻底删除，保留的依据随之消失，
		// 该行回到普通孤儿轨道 —— 30 天内仍可从待清理队列一键恢复关联。
		if _, e := conn.ExecContext(ctx,
			`UPDATE attachments
			    SET note_id = NULL, orphaned_at = COALESCE(orphaned_at, ?),
			        kept_at = NULL, force_deleted_at = NULL
			  WHERE id = ?`, now, c.id); e != nil {
			return e
		}
	}
	return nil
}

func toArgs(ids []int64) []interface{} {
	out := make([]interface{}, 0, len(ids))
	for _, v := range ids {
		out = append(out, v)
	}
	return out
}

// CountTrash 返回回收站里的**总篇数**（不受游标分页影响）。
//
// 【第 30 轮 · B9】4.12 要求破坏性操作的确认框写明受影响篇数，而 EmptyTrash
// 删的是**全部**；前端手上只有"已加载的那一页"，拿 items.length 当总数会在
// 未点「加载更多」时谎报（显示 50 篇、实际删 200 篇）。故给一个独立的轻量
// 计数端点，让「清空」确认框拿到的数字与后端真正会删的行数一致。
func CountTrash(ctx context.Context, d *sql.DB) (int, error) {
	var n int
	err := d.QueryRowContext(ctx,
		`SELECT count(*) FROM notes WHERE deleted_at IS NOT NULL`).Scan(&n)
	return n, err
}

// ListTrash 回收站列表，按**删除时间**倒序（5.2.2），走 idx_notes_trash。
//
// 每项必须含 deletedAt / remainingDays / trashRetainDays 三个字段（4.10 的卡片
// 要显示"删除时间 + 剩余天数"）。
func ListTrash(ctx context.Context, d *sql.DB, limit int, cursor string) ([]TrashItem, *string, error) {
	spec := SortSpec{Keys: []SortKey{SortKeyTime, SortKeyInt}}
	cur, ae := DecodeCursor(cursor, spec)
	if ae != nil {
		return nil, nil, ae
	}
	// SELECT 列表与 5.2.1 的四份模板**逐字一致**（含 icon / cover），只多取 deleted_at。
	q := `SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version, deleted_at,
       trashed_folder_path
FROM notes
WHERE deleted_at IS NOT NULL`
	args := []interface{}{}
	if len(cur) > 0 {
		q += ` AND (deleted_at, id) < (?, ?)`
		args = append(args, cur[0], cur[1])
	}
	q += ` ORDER BY deleted_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	base := []NoteListItem{}
	deleted := []string{}
	paths := []sql.NullString{}
	for rows.Next() {
		var it NoteListItem
		var icon, cover sql.NullString
		var folderID sql.NullInt64
		var pinned, fav, arch int
		var del string
		var tpath sql.NullString
		if err := rows.Scan(&it.ID, &it.UID, &it.Title, &it.Excerpt, &pinned, &fav, &arch,
			&icon, &cover, &folderID, &it.CreatedAt, &it.UpdatedAt, &it.Version, &del, &tpath); err != nil {
			return nil, nil, err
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
		base = append(base, it)
		deleted = append(deleted, del)
		paths = append(paths, tpath)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var next *string
	if len(base) > limit {
		base = base[:limit]
		deleted = deleted[:limit]
		paths = paths[:limit]
		last := base[len(base)-1]
		c, err := EncodeCursor([]interface{}{deleted[len(deleted)-1], last.ID})
		if err != nil {
			return nil, nil, err
		}
		next = &c
	}
	// 标签同样是每页一次批量二次查询（5.2.1 禁止 JOIN）
	if err := attachTags(ctx, d, base); err != nil {
		return nil, nil, err
	}

	retain := prefInt(ctx, d, "trash_retain_days", 30)
	items := make([]TrashItem, 0, len(base))
	for i, b := range base {
		segs := []string{}
		if paths[i].Valid && paths[i].String != "" {
			_ = json.Unmarshal([]byte(paths[i].String), &segs)
		}
		if segs == nil {
			segs = []string{}
		}
		items = append(items, TrashItem{
			NoteListItem:    b,
			DeletedAt:       deleted[i],
			RemainingDays:   remainingDays(deleted[i], retain),
			TrashRetainDays: retain,
			FolderPath:      segs,
		})
	}
	return items, next, nil
}

// remainingDays 是 5.2.2 写死的公式：
//
//	remainingDays = max(0, trash_retain_days - floor((now - deletedAt) / 86400))
//
// 按**完整天向下取整**（不足一天按 0 天计）。**不向上取整** —— 向上取整会让
// "还剩 1 天"变成"还剩 0 天"，与清理任务的实际触发时刻对不上（清理条件是
// deleted_at < now() - trash_retain_days，即**严格超过**才清理）。
func remainingDays(deletedAt string, retain int) int {
	t, err := time.Parse(time.RFC3339, deletedAt)
	if err != nil {
		return retain
	}
	days := int(time.Since(t).Hours() / 24)
	if days < 0 {
		days = 0
	}
	left := retain - days
	if left < 0 {
		return 0
	}
	return left
}

// EmptyTrash 清空回收站（5.2.2）。
//
// **必须独立成端点，不得用 batch 代替**：batch 有 ≤ 200 条硬上限，而"清空"
// 语义是"全部"，用 batch 会在超限时静默截断。
func EmptyTrash(ctx context.Context, d *sql.DB, now string) (int, error) {
	var deleted int
	var ids []int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx,
			`SELECT id FROM notes WHERE deleted_at IS NOT NULL`)
		if err != nil {
			return err
		}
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
		if err := markOrphaned(ctx, conn, ids, now); err != nil {
			return err
		}
		res, err := conn.ExecContext(ctx, `DELETE FROM notes WHERE deleted_at IS NOT NULL`)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		deleted = int(n)
		return nil
	})
	if err != nil {
		return 0, err
	}
	/*
	 * 【第六十五轮 · 修】清空回收站必须同时摘掉**内存态**的两个派生产物。
	 *
	 * 单篇的 DeletePermanent 与 TrashNote 都做了（`DropMentionIndex` +
	 * `ClearGraphCache`），这里却只删了行 —— 后果是两个"只有某个视图看得见
	 * 已删笔记"的老毛病：
	 *   · 倒排表还留着这批 note_id 的 key ⇒ 别的笔记正文里出现同名文字时，
	 *     「未链接的提及」会把一篇**已经彻底不存在**的笔记列出来，点进去 404；
	 *   · 图谱缓存（5.5.4）按"节点集 + 边集"整体缓存，删除后不清 ⇒ 缓存未过期
	 *     前图谱上仍挂着这些节点，点开同样是 404。
	 *
	 * 与 TrashNote / DeletePermanent 走同一组收尾动作，是目前唯一能把
	 * "库里的行"与"内存里的索引"对齐的时机（事务已提交，中途失败也不会回滚）。
	 */
	for _, id := range ids {
		DropMentionIndex(id)
	}
	ClearGraphCache()
	InvalidateSearchCache()
	return deleted, nil
}

// PruneTrash 清理回收站里**超过保留期**的笔记（5.2.2 的"到期自动清理"）。
//
// 【第六十五轮 · 补缺】这个任务此前**根本不存在**：方案书 5.2.2 写了按
// `trash_retain_days` 自动清理，回收站界面也在每张卡片上显示"剩余 N 天自动
// 清理"，但 `internal/jobs` 里只注册了孤儿附件、每日统计、自动备份三项。
// 也就是说那句话是一个**永远不会兑现的承诺** —— 被删的笔记会一直留在回收站里
// 占着空间，用户以为三十天后会自动消失，实际永远不会。
//
// 与 EmptyTrash 的区别只在**范围**：EmptyTrash 清全部（用户主动按"清空"），
// 本函数只清过了保留期的那部分。两者共用 `markOrphaned`：附件一律先进待清理
// 队列，再按 `attachment_retain_days` 释放 —— 附件比笔记多留一层缓冲，
// 这样"删错了一篇又在回收站里找回来"的窗口期是连续可用的。
func PruneTrash(ctx context.Context, d *sql.DB, now string) (int, error) {
	retain := prefInt(ctx, d, "trash_retain_days", 30)
	// 【第 30 轮 · B10】cutoff 与 remainingDays 必须**同一套口径**。
	//
	// 旧写法把"用户时区的日历日"减 retain 后直接拼成 UTC 的 T00:00:00Z：
	// remainingDays 用的是 `now - deletedAt` 的绝对秒数（向下取整到整天），
	// 而 cutoff 用的是日历零点，二者相差最多 1 天 + 时区偏移 —— 界面显示
	// 「0 天后清理」时当天定时任务可能还没删，或反过来提前删掉本可恢复的笔记。
	//
	// 现在直接以传入的 now（UTC RFC3339）减去 retain×86400 秒，与
	// remainingDays 的 `time.Since(t).Hours()/24` 完全同源；同为
	// `2006-01-02T15:04:05Z` 格式时字典序即时间序，字符串比较成立。
	base, err := time.Parse(time.RFC3339, now)
	if err != nil {
		return 0, err
	}
	cutoff := base.UTC().Add(-time.Duration(retain) * 24 * time.Hour).Format(time.RFC3339)

	var ids []int64
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx,
			`SELECT id FROM notes WHERE deleted_at IS NOT NULL AND deleted_at < ?`, cutoff)
		if err != nil {
			return err
		}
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
		if err := markOrphaned(ctx, conn, ids, now); err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx,
			`DELETE FROM notes WHERE deleted_at IS NOT NULL AND deleted_at < ?`, cutoff)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		DropMentionIndex(id)
	}
	if len(ids) > 0 {
		ClearGraphCache()
	}
	return len(ids), nil
}

// ── 开关（置顶 / 收藏 / 归档）────────────────────────────────────────

// SetFlag 设置 is_pinned / is_favorite / is_archived。
//
// value 为 nil 时**取反**（UI 的开关按钮语义）；显式传值则是幂等的设值操作。
// 6.2 把这三个端点标注为"幂等"，指的是带 value 的用法。
func SetFlag(ctx context.Context, d *sql.DB, uid, column string, value *bool, now string) (*Note, error) {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 【第 30 轮】4.10 回收站只读：此前三个开关端点（pin / favorite /
		// archive）都不带 deleted_at 判断，直接调 API 就能给回收站笔记打标记；
		// 恢复后它会凭空出现在收藏 / 归档视图。前端 readOnly 只是 UI 拦截。
		var e error
		if id, e = requireEditableUID(ctx, conn, uid); e != nil {
			return e
		}
		var cur int
		if err := conn.QueryRowContext(ctx,
			`SELECT `+column+` FROM notes WHERE id = ?`, id).Scan(&cur); err != nil {
			return err
		}
		want := cur == 0
		if value != nil {
			want = *value
			// 设值语义下不刷新 updated_at：置顶/收藏不该把笔记顶到列表最前。
		}
		v := 0
		if want {
			v = 1
		}
		if v == cur {
			return nil
		}
		_, err := conn.ExecContext(ctx,
			`UPDATE notes SET `+column+` = ? WHERE id = ?`, v, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	// 【审查修正 M2.10-C2｜归档必须清图谱缓存，缓存的 isArchived 不能是旧值】
	//
	// 5.5.4 的清空策略表把"归档 / 取消归档"列为**不清空**，理由是
	// "归档节点照常显示（`isArchived` 字段），节点集不变"。
	// 这条理由只考虑了**节点集**，忽略了 `isArchived` 本身就在节点载荷里：
	// 不清空 → 缓存里的 `isArchived` 是归档**之前**的值，且没有任何后续操作
	// 保证它会被刷新（置顶 / 收藏 / 移动都不清），于是节点会一直显示为未归档。
	//
	// 方案书同一行写明"清空也不算错，但无收益"—— 而这里**有**收益。
	// 按行业通则（缓存失效必须覆盖被缓存载荷的**全部**字段，而不只是其中一部分），
	// 对 `is_archived` 单独清空。pin / favorite 不在图谱响应里，无需清。
	if column == "is_archived" {
		ClearGraphCache()
		// 归档状态在搜索响应里（IsArchived），必须同步失效搜索缓存。
		InvalidateSearchCache()
	}
	_ = now
	return GetNoteByID(ctx, d, id)
}

// ── 标签 ─────────────────────────────────────────────────────────────

// SetNoteTags 全量覆盖式写入（5.15.2：幂等）。
func SetNoteTags(ctx context.Context, d *sql.DB, noteID int64, tagIDs []int64) error {
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 【第 30 轮】4.10 回收站只读：这里的入参是 note_id（来自 GetNote，
		// 而 GetNote 不过滤 deleted_at），必须显式守卫，否则能改回收站笔记的标签。
		if err := requireEditableID(ctx, conn, noteID); err != nil {
			return err
		}
		if len(tagIDs) > 0 {
			rows, err := conn.QueryContext(ctx,
				fmt.Sprintf(`SELECT id FROM tags WHERE id IN (%s)`, placeholders(len(tagIDs))),
				toArgs(tagIDs)...)
			if err != nil {
				return err
			}
			found := 0
			for rows.Next() {
				found++
			}
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if found != len(tagIDs) {
				return apierr.New(apierr.NotFound, "存在不存在的标签")
			}
		}
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM note_tags WHERE note_id = ?`, noteID); err != nil {
			return err
		}
		for _, tid := range tagIDs {
			if _, err := conn.ExecContext(ctx,
				`INSERT OR IGNORE INTO note_tags(note_id, tag_id) VALUES(?, ?)`,
				noteID, tid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// tagId 是搜索的收窄维度，改标签必须失效缓存（P6）。
	InvalidateSearchCache()
	return nil
}

// ── 移动 ─────────────────────────────────────────────────────────────

// MoveNote 移动笔记到文件夹（folderID 为 nil 表示移到根目录）。
func MoveNote(ctx context.Context, d *sql.DB, uid string, folderID *int64, now string) (*Note, error) {
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 【第 30 轮】4.10 回收站只读：移动会改 folder_id，不能绕过 UI 拦截。
		var e error
		if id, e = requireEditableUID(ctx, conn, uid); e != nil {
			return e
		}
		if folderID != nil {
			var n int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM folders WHERE id = ?`, *folderID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return apierr.New(apierr.NotFound, "文件夹不存在")
			}
		}
		_, err := conn.ExecContext(ctx,
			`UPDATE notes SET folder_id = ?, updated_at = ? WHERE id = ?`, folderID, now, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	// folderId 是搜索的收窄维度，移动必须失效缓存（P6）。
	InvalidateSearchCache()
	return GetNoteByID(ctx, d, id)
}
