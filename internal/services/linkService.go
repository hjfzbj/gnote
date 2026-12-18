package services

// 5.5 双向链接与知识网络：链接解析、note_links 维护、反链 / 出链查询。
//
// 链接与"未链接提及"必须分表（5.5.1）：若混入同一张表，反链面板会把"只是提到了名字"
// 的笔记当成"链接了这篇"，属知识网络的核心正确性问题。本文件只管 note_links，
// 提及见 mentionService.go。

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"sync"

	"notes/internal/apierr"
)

// linkRe 是**显式**内部链接的语法（标准 Markdown 链接 + `/note/<uid>`）。
var linkRe = regexp.MustCompile(`\[([^\]]*)\]\(/note/([A-Za-z0-9_-]{16,32})\)`)

/*
 * 【第六十九轮】`[[标题]]` 升级为一等语法（wiki link）。
 *
 * 行业口径：双链这一概念本身诞生于 wiki 系（MediaWiki `[[页面]]`），Obsidian /
 * Logseq / Roam / Bear / Trilium 全部以 `[[标题]]` 为主语法，`[文字](url)` 只作为
 * 通用 Markdown 兼容层。此前本系统**只认** `[文字](/note/<uid>)`，`[[ ]]` 仅在导入
 * 转换里出现（`importConvert.go`），导出/编辑时用户写下的 `[[标题]]` 会变成纯文本、
 * 出链面板空空 —— 与"双链笔记"的行业预期不符。
 *
 * 解析口径（与 Obsidian 对齐）：
 *   · `[[标题]]`        —— 按标题解析到 uid；
 *   · `[[标题|显示文字]]` —— 方括号后段只改显示文字，解析仍按标题；
 *   · 标题匹配**忽略首尾空白与大小写**，命中标题优先、其次命中别名；
 *   · 目标在回收站 ⇒ 视为未解析（与"软删除目标不出现在链表面板"同一口径）。
 *
 * 正则用 `[^\[\]|\n]` 限定字符集：标题里出现 `|`、`[`、`]` 或换行即不是 wiki 链接，
 * 宁可当普通文本，也不要贪婪匹配把两段正文吞进一个链接（解析错比不解析更难排查）。
 */
var noteWikiRe = regexp.MustCompile(`\[\[([^\[\]|\n]{1,200})(?:\|([^\[\]\n]{0,200}))?\]\]`)

/*
 * wikiUIDPrefix 是 wiki 链接 `[[标题]]` 的占位 uid 前缀（无论已解析还是悬空）。
 *
 * 为什么不存空串：`note_links.target_uid` 是 NOT NULL，且唯一约束是
 * (source_note_id, target_uid, source_line) —— 同一行里两个不同的悬空链接
 * （`[[A]] 与 [[B]]`）都存空串会撞唯一约束，后一条被 INSERT OR IGNORE 静默吞掉。
 * 占位 uid 保证"同一行不同标题各记一行"。
 *
 * 它可以被识别（前缀 + 小写标题），因此**改名跟随**只处理 wiki 链接、
 * **显式 Markdown 链接**（带真 uid）不受影响，两类关系不会串。
 * 解析结果存在 `target_note_id` 上，`target_uid` 恒为占位 —— 这也是为什么
 * 悬空与已解析的 wiki 链接共用同一个 `wiki:` 前缀，改名跟随才能一条不漏。
 */
const wikiUIDPrefix = "wiki:"

// wikiPlaceholderUID 是 wiki 链接的占位 uid（确定性，故可回填可去重）。
func wikiPlaceholderUID(title string) string {
	return wikiUIDPrefix + strings.ToLower(strings.TrimSpace(title))
}

// rowQueryer 让同一段查询既能跑在 *sql.DB 上、也能跑在事务内的 *sql.Conn 上。
//
// 不加这层抽象就得写两份（事务内必须用 conn，否则读不到未提交的写入）。
type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

// ── 标题索引（P2）────────────────────────────────────────────────────
//
// 旧实现在保存事务内对每个 `[[标题]]` 执行一次全表扫描：
//
//	WHERE lower(trim(title)) = lower(?) OR instr(' '||lower(aliases)||' ', ' '||lower(?)||' ')
//	ORDER BY (lower(trim(title))=lower(?)) DESC, updated_at DESC, id LIMIT 1
//
// `lower(trim(title))` 与 `instr(...)` 都是表达式，无法命中 idx_notes_title，
// 一篇含 N 个 wiki 链接就是 N 次万行级全表扫描，直接冲击「单篇保存 < 120 ms」。
//
// 改为进程内标题/别名索引：全量构建挂在 RebuildMentionIndex（启动、导入完成），
// 增量更新与 UpdateMentionIndex 同处调用；删除与 DropMentionIndex 同处调用。
// 语义必须与 SQL 等价：
//   - key 是 lower(trim(title))，别名按空格分词后取 lower(trim(token))；
//   - 「标题命中优先于别名命中」不能做成 ref 的静态字段（同一篇标题 Foo、别名 Bar，
//     查 Foo 时是标题命中、查 Bar 时是别名命中），故用 ViaTitle 记录"这条 ref 是
//     经标题 key 还是别名 key 登记的"，查询时先取标题组、为空再取别名组；
//   - 组内按 updated_at DESC、id ASC 取首条。

type titleRef struct {
	ID        int64
	UID       string
	UpdatedAt string
	ViaTitle  bool
}

// titleSeed 是全量重建时的一篇笔记输入。
type titleSeed struct {
	ID        int64
	UID       string
	Title     string
	Aliases   string
	UpdatedAt string
}

var (
	titleMu    sync.RWMutex
	titleIndex = map[string][]titleRef{}
	titleKeys  = map[int64][]string{}
	titleBuilt bool
)

func titleLookupKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// titleKeysOf 返回一篇笔记登记到索引的全部 key（标题 + 别名的定界词与连续多词短语），
// 去重去空。
//
// 为什么别名还要登记「连续多词短语」：SQL 口径是
// `instr(' ' || lower(aliases) || ' ', ' ' || lower(查询串) || ' ')`，
// 当查询串本身含空格时（例如别名原文是 "two words"），整段是连续子串才会命中。
// 只按 strings.Fields 登记单词会让 `[[two words]]` 在索引里查不到。
func titleKeysOf(title, aliases string) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(s string) {
		k := titleLookupKey(s)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	add(title)
	tokens := strings.Fields(aliases)
	for i := 0; i < len(tokens); i++ {
		for j := i + 1; j <= len(tokens); j++ {
			add(strings.Join(tokens[i:j], " "))
		}
	}
	return out
}

// replaceTitleIndex 用全量数据替换索引（调用方已读完 rows）。
func replaceTitleIndex(seeds []titleSeed) {
	idx := make(map[string][]titleRef, len(seeds))
	keysByID := make(map[int64][]string, len(seeds))
	appendRef := func(k string, ref titleRef) {
		idx[k] = append(idx[k], ref)
	}
	for _, s := range seeds {
		noteKeys := titleKeysOf(s.Title, s.Aliases)
		titleKey := titleLookupKey(s.Title)
		for _, k := range noteKeys {
			appendRef(k, titleRef{ID: s.ID, UID: s.UID, UpdatedAt: s.UpdatedAt,
				ViaTitle: k == titleKey})
		}
		keysByID[s.ID] = noteKeys
	}
	titleMu.Lock()
	titleIndex, titleKeys, titleBuilt = idx, keysByID, true
	titleMu.Unlock()
}

// removeTitleRefsLocked 摘掉某篇笔记在给定 key 上的登记（调用方持写锁）。
func removeTitleRefsLocked(id int64, keys []string) {
	for _, k := range keys {
		refs := titleIndex[k]
		kept := refs[:0]
		for _, r := range refs {
			if r.ID != id {
				kept = append(kept, r)
			}
		}
		if len(kept) == 0 {
			delete(titleIndex, k)
		} else {
			titleIndex[k] = kept
		}
	}
}

// updateTitleIndex 增量更新一篇笔记（与 UpdateMentionIndex 同处调用）。
func updateTitleIndex(id int64, uid, title, aliases, updatedAt string) {
	titleMu.Lock()
	defer titleMu.Unlock()
	if !titleBuilt {
		// 启动全量重建之前的窗口：不建半份索引，查询会回落 SQL。
		return
	}
	removeTitleRefsLocked(id, titleKeys[id])
	newKeys := titleKeysOf(title, aliases)
	for _, k := range newKeys {
		viaTitle := k == titleLookupKey(title)
		titleIndex[k] = append(titleIndex[k],
			titleRef{ID: id, UID: uid, UpdatedAt: updatedAt, ViaTitle: viaTitle})
	}
	if len(newKeys) == 0 {
		delete(titleKeys, id)
	} else {
		titleKeys[id] = newKeys
	}
}

// dropTitleIndex 摘掉一篇笔记（与 DropMentionIndex 同处调用）。
func dropTitleIndex(id int64) {
	titleMu.Lock()
	defer titleMu.Unlock()
	removeTitleRefsLocked(id, titleKeys[id])
	delete(titleKeys, id)
}

// lookupTitleInIndex 在索引中解析标题，返回 0 表示未命中。
func lookupTitleInIndex(key string) (int64, string, bool) {
	titleMu.RLock()
	defer titleMu.RUnlock()
	if !titleBuilt {
		return 0, "", false
	}
	refs := titleIndex[key]
	if len(refs) == 0 {
		return 0, "", true
	}
	// 标题命中优先；没有标题命中时再取别名组。
	var best *titleRef
	for i := range refs {
		r := &refs[i]
		if !r.ViaTitle {
			continue
		}
		if best == nil || r.UpdatedAt > best.UpdatedAt ||
			(r.UpdatedAt == best.UpdatedAt && r.ID < best.ID) {
			best = r
		}
	}
	if best == nil {
		for i := range refs {
			r := &refs[i]
			if best == nil || r.UpdatedAt > best.UpdatedAt ||
				(r.UpdatedAt == best.UpdatedAt && r.ID < best.ID) {
				best = r
			}
		}
	}
	if best == nil {
		return 0, "", true
	}
	return best.ID, best.UID, true
}

/*
 * lookupNoteByTitle 把标题解析成笔记（供 wiki 链接与标题解析端点共用）。
 *
 * 返回的 uid 为空表示"没有这篇"（悬空），**不是错误** —— 悬空链接是合法状态
 * （Obsidian 里那叫 unresolved link，界面上必须能区分出来）。
 *
 * 排序：标题精确命中优先于别名命中；同为别名命中时取最近更新的那篇。
 * 不加 `ORDER BY` 时 SQLite 按 rowid 返回，同名笔记（标题允许重复）会稳定地
 * 连到最早建的那篇 —— 用户点开的是哪篇全看创建顺序，属不可解释行为。
 *
 * 这里**不掺 `is_pinned`**：置顶是浏览偏好，与"这个名字指哪篇笔记"无关，
 * 掺进来会让"置顶一篇同名笔记"改变所有旧链接的指向。
 *
 * P2：优先查进程内标题索引；索引尚未构建（启动窗口）时回落一次 SQL。
 */
func lookupNoteByTitle(ctx context.Context, q rowQueryer, title string) (int64, string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return 0, "", nil
	}
	if id, uid, ok := lookupTitleInIndex(titleLookupKey(title)); ok {
		return id, uid, nil
	}
	var id int64
	var uid string
	err := q.QueryRowContext(ctx,
		`SELECT id, uid FROM notes
		  WHERE deleted_at IS NULL
		    AND (lower(trim(title)) = lower(?)
		         OR instr(' ' || lower(aliases) || ' ', ' ' || lower(?) || ' ') > 0)
		  ORDER BY (lower(trim(title)) = lower(?)) DESC, updated_at DESC, id
		  LIMIT 1`, title, title, title).Scan(&id, &uid)
	if err == sql.ErrNoRows {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	return id, uid, nil
}

var (
	fenceRe  = regexp.MustCompile("(?s)```.*?```")
	inlineRe = regexp.MustCompile("`[^`\n]*`")
)

// blankOut 把一段文本替换为等长空白但**保留换行**。
//
// 剔除代码块时不能简单删除：那会让后续内容的行号整体前移，source_line 与
// 5.5.1 唯一约束中的行号同时对不上。用等长空白替换可让行号与字符偏移保持不变。
func blankOut(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] != '\n' && b[i] != '\r' {
			b[i] = ' '
		}
	}
	return string(b)
}

// stripCode 剔除围栏代码块与行内代码（5.5.3 第 2 条）。
func stripCode(content string) string {
	out := fenceRe.ReplaceAllStringFunc(content, blankOut)
	return inlineRe.ReplaceAllStringFunc(out, blankOut)
}

// lineOf 返回 offset 所在的行号（1 起）。
func lineOf(content string, offset int) int {
	if offset > len(content) {
		offset = len(content)
	}
	return strings.Count(content[:offset], "\n") + 1
}

// ── 链接表维护（5.5.1）───────────────────────────────────────────────

// RebuildLinks 在保存事务内重建某篇笔记的 note_links（"先删后插"）。
//
// 必须用 conn 而不是 d：本函数运行在 WithWriteTx 的 BEGIN IMMEDIATE 之内。
func RebuildLinks(ctx context.Context, conn *sql.Conn, noteID int64, content, now string) error {
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM note_links WHERE source_note_id = ?`, noteID); err != nil {
		return err
	}
	return InsertLinks(ctx, conn, noteID, content, now)
}

// InsertLinks 只插入不删除，供导入期批量写入使用。
//
// 两遍扫描：先显式链接（带 uid，无需查库），再 wiki 链接（按标题/别名解析）。
// 顺序不影响结果，但把"零查询"的那一遍放前面，绝大多数文档第一遍就结束了。
func InsertLinks(ctx context.Context, conn *sql.Conn, noteID int64, content, now string) error {
	scan := stripCode(content)
	for _, m := range linkRe.FindAllStringSubmatchIndex(scan, -1) {
		title := scan[m[2]:m[3]]
		uid := scan[m[4]:m[5]]
		var targetID sql.NullInt64
		err := conn.QueryRowContext(ctx, `SELECT id FROM notes WHERE uid = ?`, uid).Scan(&targetID)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		// 自链接不写入（5.5.3 末条）
		if targetID.Valid && targetID.Int64 == noteID {
			continue
		}
		// target_note_id 为 NULL 即悬空链接：uid 仍记录，供目标创建后回填。
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_links(source_note_id, target_note_id, target_uid,
			                                  target_title, source_line, created_at)
			 VALUES(?, ?, ?, ?, ?, ?)`,
			noteID, targetID, uid, title, lineOf(content, m[0]), now); err != nil {
			return err
		}
	}
	// 第二遍：`[[标题]]` / `[[标题|显示]]`。
	//
	// target_title 存**解析用的标题**（不是显示文字）：出链面板要显示"我要连的
	// 是哪篇"，而显示文字是作者随手写的别名，两者不是一回事。
	//
	// 名字叫 `noteWikiRe` 是为了与导入侧的 `embedRe`（`importConvert.go`，它认
	// `![[嵌入]]`）区分开：两者的语法子集不同（`[[标题]]` vs `![[x]]`），
	// 合成一个正则会漏掉或误抓。
	for _, m := range noteWikiRe.FindAllStringSubmatchIndex(scan, -1) {
		title := strings.TrimSpace(scan[m[2]:m[3]])
		if title == "" {
			continue
		}
		targetID, targetUID, err := lookupNoteByTitle(ctx, conn, title)
		if err != nil {
			return err
		}
		if targetID == noteID {
			continue // 自链接不写入（5.5.3 末条）
		}
		var nid sql.NullInt64
		if targetUID != "" {
			nid = sql.NullInt64{Int64: targetID, Valid: true}
		}
		// target_uid **恒为** wiki:<title> 占位，已解析也不覆盖：
		// 它是"这条关系是 wiki 链接"的唯一标记，改名跟随（RewriteWikiLinks）
		// 靠它把 wiki 链接与显式 Markdown 链接区分开；解析结果只落在
		// target_note_id（及 target_title），不写进 target_uid。
		uid := wikiPlaceholderUID(title)
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_links(source_note_id, target_note_id, target_uid,
			                                  target_title, source_line, created_at)
			 VALUES(?, ?, ?, ?, ?, ?)`,
			noteID, nid, uid, title, lineOf(content, m[0]), now); err != nil {
			return err
		}
	}
	return nil
}

// BackfillByUID 目标笔记创建 / 导入后按 uid 回填 target_note_id（5.5.3 主路径）。
func BackfillByUID(ctx context.Context, conn *sql.Conn, noteID int64, uid string) error {
	_, err := conn.ExecContext(ctx,
		`UPDATE note_links SET target_note_id = ?, target_title = COALESCE(
			(SELECT title FROM notes WHERE id = ?), target_title)
		  WHERE target_uid = ? AND target_note_id IS NULL`, noteID, noteID, uid)
	return err
}

// BackfillByTitle 按标题精确匹配回填（5.5.3 辅助路径）。
//
// 用于"先写了链接、后创建目标笔记"的场景，补的是 target_title 已写但 uid 不可知的旧链接。
//
// 【第六十九轮】三条口径与 wiki 链接对齐：
//
//	· 忽略首尾空白与大小写（`[[项目周报]]` 与 `[[ 项目周报 ]]` 指同一篇）；
//	· 同时按占位 uid 匹配（`target_uid = 'wiki:<小写标题>'`），不再只依赖 target_title；
//	· **不覆盖已有 target_uid**：占位 uid 是"这条关系是 wiki 链接"的唯一标记，
//	  改名跟随（RewriteWikiLinks）靠它把 wiki 链接与显式 Markdown 链接区分开。
//	  抹掉它就会让改名连带改掉 `[文字](/note/<uid>)` 的正文 —— 那种链接本不需要改。
func BackfillByTitle(ctx context.Context, conn *sql.Conn, noteID int64, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil
	}
	_, err := conn.ExecContext(ctx,
		`UPDATE note_links SET target_note_id = ?, target_title = ?
		  WHERE target_note_id IS NULL
		    AND (lower(trim(target_title)) = lower(?) OR target_uid = ?)`,
		noteID, title, title, wikiPlaceholderUID(title))
	return err
}

// ── 改名跟随（第六十九轮）────────────────────────────────────────────

/*
 * RewriteWikiLinks 在标题变更后，改写其它笔记里指向它的 `[[旧标题]]`。
 *
 * 行业口径：Obsidian 的 "Automatically update internal links"、Logseq / Roam 同款 ——
 * wiki 链接与标题耦合，**改名必须跟随**，否则一次改名就让全库引用同时断掉。
 * 这也是 `[[标题]]` 敢作为主语法的前提：不能只靠 uid 稳定就放弃改名跟随，
 * 否则用户看到的是"改了标题，所有链接变红"。
 *
 * 只处理 wiki 链接（`target_uid LIKE 'wiki:%'`）：
 *   · 显式 Markdown 链接带真 uid，标题怎么改都指得对，**改它的正文是错的**；
 *   · 占位 uid 是"关系类型"的唯一可靠标记（见 wikiUIDPrefix 的说明）。
 *
 * 会 `version + 1`：被改到的笔记如果正开在别人（或另一个标签页）的编辑器里，
 * 保存时应当 409，而不是静默覆盖掉这次机器改写。Obsidian 在同样情形下也是
 * 提示"文件已被外部修改"。反过来若偷偷把 version 保持不变，用户下一次敲键盘
 * 就会把这次改写悄悄抹掉，链接又断 —— 那种"偶尔没生效"最难排查。
 *
 * 不写版本历史（recordVersion）：这是机器行为，把它塞进"这篇笔记的历史版本"
 * 会让用户以为自己在那一刻编辑过。
 */
func RewriteWikiLinks(ctx context.Context, conn *sql.Conn, noteID int64, oldTitle, newTitle, now string) error {
	oldTitle = strings.TrimSpace(oldTitle)
	newTitle = strings.TrimSpace(newTitle)
	if oldTitle == "" || newTitle == "" || oldTitle == newTitle {
		return nil
	}
	rows, err := conn.QueryContext(ctx,
		`SELECT DISTINCT source_note_id FROM note_links
		  WHERE target_note_id = ? AND target_uid LIKE ?`, noteID, wikiUIDPrefix+"%")
	if err != nil {
		return err
	}
	// 先收齐再关：同一个 conn 上边遍历 rows 边跑 UPDATE，在 SQLite 下容易撞上
	// "database table is locked"（语句未结束时又开了写事务里的新语句）。
	srcIDs := []int64{}
	for rows.Next() {
		var sid int64
		if err := rows.Scan(&sid); err != nil {
			_ = rows.Close()
			return err
		}
		srcIDs = append(srcIDs, sid)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, sid := range srcIDs {
		var content string
		if err := conn.QueryRowContext(ctx,
			`SELECT content FROM notes WHERE id = ?`, sid).Scan(&content); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return err
		}
		next := replaceWikiTitle(content, oldTitle, newTitle)
		if next == content {
			continue
		}
		if _, err := conn.ExecContext(ctx,
			`UPDATE notes SET content = ?, word_count = ?, version = version + 1, updated_at = ?
			  WHERE id = ?`, next, codePoints(next), now, sid); err != nil {
			return err
		}
		if err := RebuildLinks(ctx, conn, sid, next, now); err != nil {
			return err
		}
		// 正文变了，tasks 是派生索引 → 必须重建（与所有写正文的路径同一口径）。
		if err := RebuildTasks(ctx, conn, sid, next, now); err != nil {
			return err
		}
	}
	return nil
}

// replaceWikiTitle 把 `[[旧]]` / `[[旧|显示]]` 换成 `[[新]]` / `[[新|显示]]`。
//
// 用 `ReplaceAllStringFunc` 而不是 `ReplaceAllString`：新标题里若出现 `$`，
// 后者会把它当成分组引用，改出一个既不是旧标题也不是新标题的第三者。
func replaceWikiTitle(content, oldTitle, newTitle string) string {
	re := regexp.MustCompile(`\[\[\s*` + regexp.QuoteMeta(oldTitle) + `\s*(\|[^\[\]\n]*)?\]\]`)
	return re.ReplaceAllStringFunc(content, func(m string) string {
		sub := re.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		return "[[" + newTitle + sub[1] + "]]"
	})
}

// ── 查询（5.6 面板）──────────────────────────────────────────────────

// BacklinkRef 是反向链接的一条来源（含上下文行）。
type BacklinkRef struct {
	UID      string        `json:"uid"`
	Title    string        `json:"title"`
	Contexts []LinkContext `json:"contexts"`
}

// LinkContext 是命中行 ±1 行的上下文（5.5.1 展示口径）。
type LinkContext struct {
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// OutgoingLink 是出链面板的一项。
type OutgoingLink struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Line       int    `json:"line"`
	IsDangling bool   `json:"isDangling"`
}

// Backlinks 是 GET /api/notes/:uid/backlinks。
//
// 同一来源笔记可能有多行命中，需按来源去重并展示全部命中行（5.5.1）。
// 软删除的**来源**笔记不出现（与列表 / 搜索口径一致）。
//
// **目标自身被软删除时，反链面板整体为空**（1179）：出链 / 反链 / 图谱查询一律要求
// "软删除目标不出现在链表面板与图谱中"。本端点的 uid 就是目标，若它已在回收站，
// 继续返回来源列表等于让回收站里的笔记仍能通过反链面板暴露引用关系，
// 与"回收站笔记不出现在列表里"的口径冲突。软删除不是 DELETE，
// `target_note_id` 不会被 `ON DELETE SET NULL` 置空，因此必须在查询侧过滤。
func Backlinks(ctx context.Context, d *sql.DB, uid string) ([]BacklinkRef, error) {
	var id int64
	var deleted sql.NullString
	if err := d.QueryRowContext(ctx,
		`SELECT id, deleted_at FROM notes WHERE uid = ?`, uid).Scan(&id, &deleted); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "笔记不存在")
		}
		return nil, err
	}
	if deleted.Valid {
		// 返回空集而非 null：前端直接渲染数组，null 需要额外判空。
		return []BacklinkRef{}, nil
	}
	rows, err := d.QueryContext(ctx,
		`SELECT n.id, n.uid, n.title, nl.source_line
		   FROM note_links nl JOIN notes n ON n.id = nl.source_note_id
		  WHERE nl.target_note_id = ? AND n.deleted_at IS NULL
		  ORDER BY n.updated_at DESC, nl.source_line`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	type hit struct {
		uid, title string
		line       int
	}
	order := []int64{}
	byID := map[int64]*BacklinkRef{}
	hits := map[int64][]hit{}
	for rows.Next() {
		var sid int64
		var h hit
		if err := rows.Scan(&sid, &h.uid, &h.title, &h.line); err != nil {
			return nil, err
		}
		if _, ok := byID[sid]; !ok {
			byID[sid] = &BacklinkRef{UID: h.uid, Title: h.title}
			order = append(order, sid)
		}
		hits[sid] = append(hits[sid], h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(order) == 0 {
		return []BacklinkRef{}, nil
	}
	// 上下文需要源笔记正文：一次批量取回，避免逐条查询。
	contents, err := contentsOf(ctx, d, order)
	if err != nil {
		return nil, err
	}
	out := make([]BacklinkRef, 0, len(order))
	for _, sid := range order {
		ref := byID[sid]
		lines := strings.Split(contents[sid], "\n")
		for _, h := range hits[sid] {
			lo, hi := h.line-2, h.line+1 // 命中行 ±1 行（1 起 → 0 起切片）
			if lo < 0 {
				lo = 0
			}
			if hi > len(lines) {
				hi = len(lines)
			}
			ref.Contexts = append(ref.Contexts, LinkContext{
				Line: h.line, Snippet: strings.Join(lines[lo:hi], "\n"),
			})
		}
		out = append(out, *ref)
	}
	return out, nil
}

// contentsOf 一次取回多个笔记 id 的正文。
func contentsOf(ctx context.Context, d *sql.DB, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, 0, len(ids))
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		ph = append(ph, "?")
		args = append(args, id)
	}
	rows, err := d.QueryContext(ctx,
		`SELECT id, content FROM notes WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var c string
		if err := rows.Scan(&id, &c); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// OutgoingLinks 是 GET /api/notes/:uid/outgoing-links。
//
// 区分展示：已解析的出链 + 悬空链接（5.6）。
// **目标被软删除的按"逻辑悬空"处理、不出现在任何一侧**（5.2 的合并口径与 5.5.4 第 5 步同源）。
func OutgoingLinks(ctx context.Context, d *sql.DB, uid string) ([]OutgoingLink, error) {
	var id int64
	if err := d.QueryRowContext(ctx, `SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "笔记不存在")
		}
		return nil, err
	}
	// 【第六十三轮】悬空链接的 uid 必须保留：原写法 `COALESCE(n.uid, '')` 在目标
	// 未创建时把 uid 抹成空串 —— 前端 `v-for :key="l.uid"` 于是把**所有**悬空项
	// 都键到同一个空串上（Vue 报重复 key、列表错位），点击 `open-note('')` 也不会
	// 有任何结果。nl.target_uid 在 InsertLinks 时就已写入，这里应回落到它。
	rows, err := d.QueryContext(ctx,
		`SELECT COALESCE(n.uid, nl.target_uid), COALESCE(n.title, nl.target_title), nl.source_line,
		        CASE WHEN nl.target_note_id IS NULL THEN 1 ELSE 0 END
		   FROM note_links nl
		   LEFT JOIN notes n ON n.id = nl.target_note_id AND n.deleted_at IS NULL
		  WHERE nl.source_note_id = ?
		    AND (nl.target_note_id IS NULL OR n.id IS NOT NULL)
		  ORDER BY nl.source_line`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	/*
	 * 【第六十三轮】按目标去重（行业口径：Obsidian 的 Outgoing links 面板列的是
	 * "这篇链接到了哪些笔记"，每个目标一条，而不是"链接出现了几次"）。
	 *
	 * note_links 的唯一约束是 (source, target_uid, source_line) —— 同一篇在**不同行**
	 * 链接同一目标会存入多行。不去重的话面板里同一个目标出现多次，行号还各不一样，
	 * 用户无法回答"我到底连到了几篇笔记"。保留首次出现的行（ORDER BY source_line
	 * 已排序），与"出链是目标清单"的语义一致；反链面板仍按来源展示全部命中行，
	 * 两者互不干扰。
	 */
	out := []OutgoingLink{}
	seen := map[string]bool{}
	for rows.Next() {
		var it OutgoingLink
		var dangling int
		if err := rows.Scan(&it.UID, &it.Title, &it.Line, &dangling); err != nil {
			return nil, err
		}
		it.IsDangling = dangling != 0
		key := it.UID + "\x00" + it.Title
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, it)
	}
	return out, rows.Err()
}
