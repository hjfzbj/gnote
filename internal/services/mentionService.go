package services

// 5.5.2 未链接提及：内存倒排表 + N-gram 枚举，只扫描当前笔记（O(L × |Lengths|)）。
//
// 若改成"遍历全部笔记的 title/aliases 对当前正文做 strings.Contains"，
// 1 万篇 × 5 KB = 每次保存扫 50 MB，配合 1.5 s 防抖的自动保存会持续触发，不可接受。

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"notes/internal/apierr"
)

// 5.5.2 的命名常量（**禁止在代码中散落魔法数**）。
const (
	// MaxScanBytes 是单次扫描正文的字节上限，超出即截断并置 mentionScanTruncated。
	MaxScanBytes = 200 * 1024
	// MinTermRunes 是候选词的最小码点数：< 2 的 CJK 词不参与匹配以降低误报。
	MinTermRunes = 2
	// MentionNoiseThreshold 是噪声词阈值：单个 key 关联笔记数超过它即视为高频噪声。
	MentionNoiseThreshold = 20
)

type mentionRef struct {
	ID    int64
	UID   string
	Title string
}

var (
	mentionMu    sync.RWMutex
	mentionIndex = map[string][]mentionRef{} // key = title 或 alias
	mentionKeys  = map[int64][]string{}      // 反向索引：noteID → 已登记的所有 key
)

// ── 倒排表维护 ───────────────────────────────────────────────────────

// RebuildMentionIndex 全量重建倒排表（O(n)）。
//
// 启动时调用一次；**导入完成后必须再调一次**（5.5.3）—— 导入一次性写入最多 2000 篇，
// 而倒排表是进程内结构、只由单篇保存路径维护，不重建会让提及面板停留在导入前的数据。
func RebuildMentionIndex(ctx context.Context, d *sql.DB) error {
	rows, err := d.QueryContext(ctx,
		`SELECT id, uid, title, aliases, COALESCE(updated_at, '')
		   FROM notes WHERE deleted_at IS NULL`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	idx := map[string][]mentionRef{}
	keys := map[int64][]string{}
	seeds := []titleSeed{}
	for rows.Next() {
		var id int64
		var uid, title, aliases, updatedAt string
		if err := rows.Scan(&id, &uid, &title, &aliases, &updatedAt); err != nil {
			return err
		}
		ref := mentionRef{ID: id, UID: uid, Title: title}
		for _, k := range mentionKeysOf(title, aliases) {
			idx[k] = append(idx[k], ref)
			keys[id] = append(keys[id], k)
		}
		seeds = append(seeds, titleSeed{ID: id, UID: uid, Title: title,
			Aliases: aliases, UpdatedAt: updatedAt})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	mentionMu.Lock()
	mentionIndex = idx
	mentionKeys = keys
	mentionMu.Unlock()
	// P2：同一次扫描顺带全量重建标题索引，避免启动 / 导入完成后再扫一遍 notes。
	replaceTitleIndex(seeds)
	return nil
}

// mentionKeysOf 展开一篇笔记的全部候选 key：标题 + 每个别名（去重、去空）。
func mentionKeysOf(title, aliases string) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	add(title)
	for _, a := range strings.Fields(aliases) {
		add(a)
	}
	return out
}

// UpdateMentionIndex 增量更新倒排表（提交事务后调用）。
//
// 先摘掉该笔记**已登记**的旧 key（靠反向索引 mentionKeys 精确定位，不必遍历全表），
// 再登记新 key。改名后旧键对应的 note_mentions 行按 5.5.3 方案 A 保留（最终一致），
// 但**内存倒排表的 key 必须更新**，否则旧标题会继续被识别成指向本笔记。
//
// P2：同时更新标题索引（wiki 链接解析），二者必须在同一处挂钩，否则改名 / 新建后
// `[[标题]]` 在重启前解析不到。updatedAt 是本次写库后的 updated_at（RFC3339）。
func UpdateMentionIndex(noteID int64, uid, title, aliases, updatedAt string) {
	mentionMu.Lock()
	for _, k := range mentionKeys[noteID] {
		refs := mentionIndex[k]
		kept := refs[:0]
		for _, r := range refs {
			if r.ID != noteID {
				kept = append(kept, r)
			}
		}
		if len(kept) == 0 {
			delete(mentionIndex, k)
		} else {
			mentionIndex[k] = kept
		}
	}
	newKeys := mentionKeysOf(title, aliases)
	for _, k := range newKeys {
		mentionIndex[k] = append(mentionIndex[k],
			mentionRef{ID: noteID, UID: uid, Title: title})
	}
	if len(newKeys) == 0 {
		delete(mentionKeys, noteID)
	} else {
		mentionKeys[noteID] = newKeys
	}
	mentionMu.Unlock()
	// 锁外更新标题索引：两者不共享锁，避免嵌套顺序问题。
	updateTitleIndex(noteID, uid, title, aliases, updatedAt)
}

// StageMentionKeys 在**事务内**把本笔记的标题 / 别名临时登记进倒排表，
// 供定向回填（BackfillMentionsForKeys）内部的 scanMentions 使用。
//
// 为什么必须有这一步：5.5.2 规定 UpdateMentionIndex 在"同事务提交后"才更新内存，
// 而定向回填跑在**事务内**。不先登记的话，新标题在回填扫描时还不是 key，
// mentionLengths() 里根本没有它的长度，历史笔记正文中提到它的地方一个也扫不出来
// ——定向回填形同虚设（实测 incoming=0）。
//
// 返回的 undo **必须在事务未提交时调用**（含 COMMIT 失败），否则内存会比库多一个 key。
// 事务成功提交后由 UpdateMentionIndex 正式登记；二者对同一 key 是幂等的：
// UpdateMentionIndex 会先按 mentionKeys[noteID] 摘掉旧值再重新登记，不会重复。
func StageMentionKeys(noteID int64, uid, title, aliases string) func() {
	mentionMu.Lock()
	defer mentionMu.Unlock()

	newKeys := mentionKeysOf(title, aliases)
	prevKeys, hadPrev := mentionKeys[noteID]
	ref := mentionRef{ID: noteID, UID: uid, Title: title}
	for _, k := range newKeys {
		mentionIndex[k] = append(mentionIndex[k], ref)
	}
	mentionKeys[noteID] = newKeys

	return func() {
		mentionMu.Lock()
		defer mentionMu.Unlock()
		for _, k := range newKeys {
			refs := mentionIndex[k]
			kept := refs[:0]
			for _, r := range refs {
				if r.ID != noteID {
					kept = append(kept, r)
				}
			}
			if len(kept) == 0 {
				delete(mentionIndex, k)
			} else {
				mentionIndex[k] = kept
			}
		}
		if hadPrev {
			mentionKeys[noteID] = prevKeys
		} else {
			delete(mentionKeys, noteID)
		}
	}
}

// DropMentionIndex 摘掉一篇笔记（软删除 / 彻底删除后调用）。
func DropMentionIndex(noteID int64) {
	mentionMu.Lock()
	for _, k := range mentionKeys[noteID] {
		refs := mentionIndex[k]
		kept := refs[:0]
		for _, r := range refs {
			if r.ID != noteID {
				kept = append(kept, r)
			}
		}
		if len(kept) == 0 {
			delete(mentionIndex, k)
		} else {
			mentionIndex[k] = kept
		}
	}
	delete(mentionKeys, noteID)
	mentionMu.Unlock()
	// P2：标题索引必须与倒排表同步摘除，否则软删除 / 合并 / 批量删除后
	// `[[标题]]` 仍会解析到已删笔记（与 SQL 的 deleted_at IS NULL 口径冲突）。
	dropTitleIndex(noteID)
}

// ── 扫描 ─────────────────────────────────────────────────────────────

type mentionHit struct {
	targetID int64
	matched  string
	line     int
}

// mentionLengths 返回候选词长度的**去重集合**（排序后便于提前 break）。
//
// 注意上界是"长度种类"而不是笔记总数：标题多为 3–20 字，去重后通常 10–20 个值。
func mentionLengths() []int {
	mentionMu.RLock()
	defer mentionMu.RUnlock()
	seen := map[int]bool{}
	out := []int{}
	for k := range mentionIndex {
		n := utf8.RuneCountInString(k)
		if n < MinTermRunes || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func lookupMention(key string) []mentionRef {
	mentionMu.RLock()
	defer mentionMu.RUnlock()
	return mentionIndex[key]
}

// lineOfRunes 统计 rune 切片前 i 个码点中的换行数，得到 1 起行号。
func lineOfRunes(runes []rune, i int) int {
	n := 1
	for j := 0; j < i; j++ {
		if runes[j] == '\n' {
			n++
		}
	}
	return n
}

// scanMentions 扫描正文，返回提及命中与"是否被截断"。
//
// 匹配时**排除笔记自身**（标题在正文中的出现不算对自己的提及）；
// 单个 key 对应笔记数超过 MentionNoiseThreshold 视为噪声，跳过。
func scanMentions(content string, selfID int64) ([]mentionHit, bool) {
	truncated := false
	if len(content) > MaxScanBytes {
		content = truncateRunes(content, MaxScanBytes)
		truncated = true
	}
	lengths := mentionLengths()
	if len(lengths) == 0 {
		return nil, truncated
	}
	runes := []rune(stripCode(content))
	found := map[int64]mentionHit{}
	for i := 0; i < len(runes); i++ {
		for _, L := range lengths {
			if i+L > len(runes) {
				break // lengths 已升序，后面的更长，一并剪掉
			}
			cand := string(runes[i : i+L])
			refs := lookupMention(cand)
			if len(refs) == 0 || len(refs) > MentionNoiseThreshold {
				continue
			}
			for _, r := range refs {
				if r.ID == selfID {
					continue
				}
				if _, ok := found[r.ID]; ok {
					continue // 同一 (source,target) 只记一条，保留首次出现
				}
				found[r.ID] = mentionHit{
					targetID: r.ID, matched: cand, line: lineOfRunes(runes, i),
				}
			}
		}
	}
	out := make([]mentionHit, 0, len(found))
	for _, h := range found {
		out = append(out, h)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].line != out[b].line {
			return out[a].line < out[b].line
		}
		return out[a].targetID < out[b].targetID
	})
	return out, truncated
}

// WriteMentions 先删后插 note_mentions（与链接在同一事务）。
func WriteMentions(ctx context.Context, conn *sql.Conn, sourceID int64, hits []mentionHit, now string) error {
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM note_mentions WHERE source_note_id = ?`, sourceID); err != nil {
		return err
	}
	for _, h := range hits {
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_mentions(source_note_id, target_note_id,
			                                     matched_text, source_line, updated_at)
			 VALUES(?, ?, ?, ?, ?)`, sourceID, h.targetID, h.matched, h.line, now); err != nil {
			return err
		}
	}
	return nil
}

// ── 查询（5.6 面板，双向）────────────────────────────────────────────

// MentionRef 是提及面板的一项。
type MentionRef struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Matched    string `json:"matchedText"`
	SourceLine int    `json:"sourceLine"`
}

// MentionsResult 是 GET /api/notes/:uid/mentions 的双向结果。
type MentionsResult struct {
	Outgoing []MentionRef `json:"outgoing"` // 本篇提及了谁
	Incoming []MentionRef `json:"incoming"` // 谁提及了本篇
}

// Mentions 返回未链接提及（双向）。
func Mentions(ctx context.Context, d *sql.DB, uid string) (*MentionsResult, error) {
	var id int64
	if err := d.QueryRowContext(ctx, `SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "笔记不存在")
		}
		return nil, err
	}
	out := &MentionsResult{Outgoing: []MentionRef{}, Incoming: []MentionRef{}}

	rows, err := d.QueryContext(ctx,
		`SELECT n.uid, n.title, m.matched_text, m.source_line
		   FROM note_mentions m JOIN notes n ON n.id = m.target_note_id
		  WHERE m.source_note_id = ? AND n.deleted_at IS NULL
		  ORDER BY m.source_line`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r MentionRef
		if err := rows.Scan(&r.UID, &r.Title, &r.Matched, &r.SourceLine); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.Outgoing = append(out.Outgoing, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = d.QueryContext(ctx,
		`SELECT n.uid, n.title, m.matched_text, m.source_line
		   FROM note_mentions m JOIN notes n ON n.id = m.source_note_id
		  WHERE m.target_note_id = ? AND n.deleted_at IS NULL
		  ORDER BY n.updated_at DESC, m.source_line`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r MentionRef
		if err := rows.Scan(&r.UID, &r.Title, &r.Matched, &r.SourceLine); err != nil {
			return nil, err
		}
		out.Incoming = append(out.Incoming, r)
	}
	return out, rows.Err()
}

// SetMentionTruncated 在 metadata 上置 / 清 mentionScanTruncated（5.5.2）。
func SetMentionTruncated(meta string, truncated bool) (string, error) {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		m = map[string]interface{}{}
	}
	if truncated {
		m["mentionScanTruncated"] = true
	} else {
		delete(m, "mentionScanTruncated")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return meta, err
	}
	return string(b), nil
}

// truncateRunes 按**字节**上限截断，但回退到最近的 rune 边界。
//
// 直接 `content[:MaxScanBytes]` 是错的：字节截断可能切在多字节 rune 中间，
// 产出非法 UTF-8，后续 []rune() 会插入 U+FFFD 替换字符，污染 matched_text。
func truncateRunes(s string, maxBytes int) string {
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return s[:n]
}

// changedMentionKeys 返回"新出现或内容变了"的 key（5.5.2 定向回填的判定口径）。
//
// **未变化与已删除的 key 不处理**：已删除的按 V2 的最终一致语义自然收敛。
func changedMentionKeys(oldTitle, oldAliases, newTitle, newAliases string) []string {
	oldSet := map[string]bool{}
	for _, k := range mentionKeysOf(oldTitle, oldAliases) {
		oldSet[k] = true
	}
	out := []string{}
	for _, k := range mentionKeysOf(newTitle, newAliases) {
		if !oldSet[k] {
			out = append(out, k) // 新出现的 key
		}
	}
	return out
}

// BackfillMaxCandidates 是定向回填的候选笔记上限（防御性：避免极端情况下退化）。
const BackfillMaxCandidates = 50

// BackfillMentionsForKeys 定向回填（5.5.2 末段）。
//
// 保存笔记时，除扫描本篇外，额外对本笔记**新出现或新变更**的 key 做一次定向回填：
// 先定位可能提到该 key 的历史笔记，再对这几篇逐篇扫描写入 note_mentions。
// 成本 O(候选数 × L)，**与笔记总数无关** —— 这是它与"全库重扫"（1.2 明令禁止的
// O(n×L)）的根本区别。
//
// 【审查修正 M2.4-F1｜候选定位方式】方案书原文写的是"按 title / aliases 前缀过滤出
// 候选笔记"。**该写法无法达成目标**：我们要找的是"**正文**里提到了这个 key 的历史笔记"，
// 而按 title / aliases 过滤命中的是"标题或别名以该 key 开头"的笔记，两者无关 ——
// 照原文实现，命中数恒为 0，定向回填等于没做。
//
// 改为**用 FTS5 定位候选**（行业标准做法：用索引找候选，再回原表精算）：
// notes_fts 已由触发器维护，一次 MATCH 即可拿到候选 id，仍是 O(log n)，
// 且同样满足"成本与笔记总数无关"。方案书 5.5.2 已同步更正。
func BackfillMentionsForKeys(ctx context.Context, conn *sql.Conn, selfID int64, keys []string, now string) error {
	if len(keys) == 0 {
		return nil
	}
	seen := map[int64]bool{selfID: true}
	for _, k := range keys {
		if utf8.RuneCountInString(k) < MinTermRunes {
			continue
		}
		expr := BuildMatchExpr(`"` + k + `"`)
		if expr == "" {
			continue
		}
		rows, err := conn.QueryContext(ctx,
			`SELECT n.id, n.content FROM notes_fts
			   JOIN notes n ON n.id = notes_fts.rowid
			  WHERE notes_fts MATCH ? AND n.deleted_at IS NULL
			  LIMIT ?`, expr, BackfillMaxCandidates)
		if err != nil {
			// 回填是"尽力而为"的增强：单个 key 定位失败不阻断保存。
			continue
		}
		type cand struct {
			id      int64
			content string
		}
		var list []cand
		for rows.Next() {
			var c cand
			if err := rows.Scan(&c.id, &c.content); err != nil {
				_ = rows.Close()
				continue
			}
			if !seen[c.id] {
				seen[c.id] = true
				list = append(list, c)
			}
		}
		_ = rows.Close()
		for _, c := range list {
			hits, _ := scanMentions(c.content, c.id)
			if err := WriteMentions(ctx, conn, c.id, hits, now); err != nil {
				return err
			}
		}
	}
	return nil
}
