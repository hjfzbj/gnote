package services

// `[[标题]]` wiki 链接的服务端回归测试（第六十九轮）。
//
// 覆盖的是"用户能不能真的连上另一篇笔记"这条链，而不是某个函数的返回值：
//
//  1. 标题解析（大小写 / 空格 / 别名 / 同名取最近更新）
//  2. 悬空链接必须**留行**且可回填，不能被唯一约束静默吞掉
//  3. 改名跟随只改 wiki 链接，不碰显式 Markdown 链接
//  4. 补全候选的排序（前缀优先）与别名命中
//
// 判据全部回读 `note_links` 的真实行：`INSERT OR IGNORE` 失败是完全静默的，
// 只看"函数返回 nil error"什么都证明不了。

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"notes/internal/db"
)

const linkTestNow = "2026-10-31T10:00:00Z"

func linkTestDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return ctx, st.DB
}

func addNote(t *testing.T, d *sql.DB, uid, title, content, aliases string) int64 {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO notes (uid, title, content, aliases, metadata, created_at, updated_at)
		 VALUES (?, ?, ?, ?, '{}', ?, ?)`,
		uid, title, content, aliases, linkTestNow, linkTestNow); err != nil {
		t.Fatalf("插入笔记 %q 失败：%v", title, err)
	}
	var id int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		t.Fatalf("读回 id 失败：%v", err)
	}
	return id
}

// rebuild 用一条独立连接重建某篇的 note_links（与保存路径同一入口）。
func rebuild(t *testing.T, ctx context.Context, d *sql.DB, id int64, content string) {
	t.Helper()
	conn, err := d.Conn(ctx)
	if err != nil {
		t.Fatalf("取连接失败：%v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := RebuildLinks(ctx, conn, id, content, linkTestNow); err != nil {
		t.Fatalf("重建链接失败：%v", err)
	}
}

// linksOf 读某一篇的出链（target_note_id 为 NULL 的是悬空）。
func linksOf(t *testing.T, d *sql.DB, sourceID int64) []struct {
	Target sql.NullInt64
	UID    string
	Title  string
} {
	t.Helper()
	rows, err := d.Query(
		`SELECT target_note_id, target_uid, target_title FROM note_links
		  WHERE source_note_id = ? ORDER BY source_line, id`, sourceID)
	if err != nil {
		t.Fatalf("读 note_links 失败：%v", err)
	}
	defer func() { _ = rows.Close() }()
	out := []struct {
		Target sql.NullInt64
		UID    string
		Title  string
	}{}
	for rows.Next() {
		var it struct {
			Target sql.NullInt64
			UID    string
			Title  string
		}
		if err := rows.Scan(&it.Target, &it.UID, &it.Title); err != nil {
			t.Fatalf("扫描失败：%v", err)
		}
		out = append(out, it)
	}
	return out
}

func TestWikiLinkResolvesByTitle(t *testing.T) {
	ctx, d := linkTestDB(t)
	targetID := addNote(t, d, "aaaaaaaaaaaaaaaaaaaaaa", "项目周报", "正文", "")
	srcID := addNote(t, d, "bbbbbbbbbbbbbbbbbbbbbb", "索引", "见 [[项目周报]]", "")

	rebuild(t, ctx, d, srcID, "见 [[项目周报]]")

	ls := linksOf(t, d, srcID)
	if len(ls) != 1 {
		t.Fatalf("应记 1 条出链，实际 %d 条", len(ls))
	}
	if !ls[0].Target.Valid || ls[0].Target.Int64 != targetID {
		t.Fatalf("wiki 链接未解析到目标笔记：%+v", ls[0])
	}
	// target_uid 恒为 wiki:<标题> 占位（解析结果落在 target_note_id）——
	// 这是改名跟随能区分 wiki 链接与显式链接的前提。
	if ls[0].UID != wikiPlaceholderUID("项目周报") {
		t.Fatalf("target_uid 应存 wiki 占位，实际 %q", ls[0].UID)
	}
	if ls[0].Title != "项目周报" {
		t.Fatalf("target_title 应存解析标题，实际 %q", ls[0].Title)
	}
}

func TestWikiLinkTolerantMatching(t *testing.T) {
	// 大小写 / 首尾空格 / 别名 —— 三种写法都应解析到同一篇。
	ctx, d := linkTestDB(t)
	targetID := addNote(t, d, "cccccccccccccccccccccc", "Weekly Report", "", "周报 周总结")
	srcID := addNote(t, d, "dddddddddddddddddddddd", "索引", "", "")

	content := strings.Join([]string{
		"a [[ weekly report ]]",
		"b [[WEEKLY REPORT]]",
		"c [[周报]]",
		"d [[项目周报]]", // 不存在 → 悬空
	}, "\n")
	rebuild(t, ctx, d, srcID, content)

	ls := linksOf(t, d, srcID)
	if len(ls) != 4 {
		t.Fatalf("4 行各一条出链，实际 %d 条", len(ls))
	}
	for i := 0; i < 3; i++ {
		if !ls[i].Target.Valid || ls[i].Target.Int64 != targetID {
			t.Fatalf("第 %d 行应解析到目标笔记，实际 %+v", i+1, ls[i])
		}
	}
	if ls[3].Target.Valid {
		t.Fatalf("第 4 行应悬空，实际连到了 %d", ls[3].Target.Int64)
	}
	if !strings.HasPrefix(ls[3].UID, wikiUIDPrefix) {
		t.Fatalf("悬空链接的 target_uid 应是 wiki: 占位，实际 %q", ls[3].UID)
	}
}

func TestWikiDanglingNotSwallowedByUnique(t *testing.T) {
	// 同一行两个不同的悬空标题：都必须留行。
	// 若占位 uid 用空串，(source, '', line) 会撞唯一约束，第二条被
	// INSERT OR IGNORE 静默吞掉 —— 这条用例就是钉那个坑。
	ctx, d := linkTestDB(t)
	srcID := addNote(t, d, "eeeeeeeeeeeeeeeeeeeeee", "索引", "", "")
	rebuild(t, ctx, d, srcID, "[[不存在的甲]] 与 [[不存在的乙]]")

	ls := linksOf(t, d, srcID)
	if len(ls) != 2 {
		t.Fatalf("同一行两个悬空链接应各记一行，实际 %d 行", len(ls))
	}
	if ls[0].UID == ls[1].UID {
		t.Fatalf("两条悬空链接的占位 uid 不应相同：%q", ls[0].UID)
	}
}

func TestWikiBackfillAfterTargetCreated(t *testing.T) {
	// 先写链接、后建笔记 —— 回填后出链应指向真实笔记。
	ctx, d := linkTestDB(t)
	srcID := addNote(t, d, "ffffffffffffffffffffff", "索引", "见 [[未来笔记]]", "")
	rebuild(t, ctx, d, srcID, "见 [[未来笔记]]")

	if ls := linksOf(t, d, srcID); len(ls) != 1 || ls[0].Target.Valid {
		t.Fatalf("建目标前应为悬空，实际 %+v", ls)
	}

	targetID := addNote(t, d, "gggggggggggggggggggggg", "未来笔记", "", "")

	// 与生产一致走 WithWriteTx。池是 SetMaxOpenConns(1)（connection.go），
	// 这里若手动 d.Conn() 占住唯一连接、闭包里又用 d 查询（addNote/linksOf），
	// 就会向已耗尽的池要连接 → 永久等待（test timeout）。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return BackfillByTitle(ctx, conn, targetID, "未来笔记")
	}); err != nil {
		t.Fatalf("回填失败：%v", err)
	}

	ls := linksOf(t, d, srcID)
	if len(ls) != 1 || !ls[0].Target.Valid || ls[0].Target.Int64 != targetID {
		t.Fatalf("回填后应连到目标笔记，实际 %+v", ls)
	}
	// 占位 uid **不能**被覆盖：改名跟随靠它区分 wiki 链接与显式链接。
	if !strings.HasPrefix(ls[0].UID, wikiUIDPrefix) {
		t.Fatalf("回填不应改写 target_uid，实际 %q", ls[0].UID)
	}
}

func TestReplaceWikiTitle(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"基本", "见 [[旧标题]] 结束", "见 [[新标题]] 结束"},
		{"带显示文字", "[[旧标题|自己写的]] ", "[[新标题|自己写的]] "},
		{"空格容忍", "[[ 旧标题 ]] ", "[[新标题]] "},
		// `[[旧标题续篇]]` 是另一篇笔记，不能被前缀误伤。
		{"不误伤同前缀", "[[旧标题续篇]]", "[[旧标题续篇]]"},
		// 显式 Markdown 链接带 uid，与标题无关，绝不能改。
		{"不碰显式链接", "[旧标题](/note/abcdefghij1234567890)", "[旧标题](/note/abcdefghij1234567890)"},
	}
	for _, c := range cases {
		if got := replaceWikiTitle(c.in, "旧标题", "新标题"); got != c.want {
			t.Fatalf("%s：得到 %q，期望 %q", c.name, got, c.want)
		}
	}
}

func TestRenameRewritesWikiOnly(t *testing.T) {
	ctx, d := linkTestDB(t)
	targetID := addNote(t, d, "hhhhhhhhhhhhhhhhhhhhhh", "旧名", "", "")
	srcID := addNote(t, d, "iiiiiiiiiiiiiiiiiiiiii", "索引",
		"[[旧名]] 与 [旧名](/note/hhhhhhhhhhhhhhhhhhhhhh)", "")

	content := "[[旧名]] 与 [旧名](/note/hhhhhhhhhhhhhhhhhhhhhh)"
	// 与生产一致走 WithWriteTx：重建 → 改标题 → 改写引用在**同一事务**里。
	// 池是 SetMaxOpenConns(1)，手动 d.Conn() 后再用 d 查询会死锁（见上一条注释）。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if err := RebuildLinks(ctx, conn, srcID, content, linkTestNow); err != nil {
			return err
		}
		// 模拟 UpdateNote 的那一步：先改标题，再改写引用。
		if _, err := conn.ExecContext(ctx, `UPDATE notes SET title = ? WHERE id = ?`, "新名", targetID); err != nil {
			return err
		}
		return RewriteWikiLinks(ctx, conn, targetID, "旧名", "新名", linkTestNow)
	}); err != nil {
		t.Fatalf("改名跟随失败：%v", err)
	}

	var got string
	if err := d.QueryRow(`SELECT content FROM notes WHERE id = ?`, srcID).Scan(&got); err != nil {
		t.Fatalf("读源笔记失败：%v", err)
	}
	if !strings.Contains(got, "[[新名]]") {
		t.Fatalf("wiki 链接应被改写，实际正文：%q", got)
	}
	if !strings.Contains(got, "[旧名](/note/hhhhhhhhhhhhhhhhhhhhhh)") {
		t.Fatalf("显式链接不应被改写，实际正文：%q", got)
	}
	// 改写后关系要重建：出链仍指向同一篇（按新标题解析）。
	ls := linksOf(t, d, srcID)
	if len(ls) != 2 {
		t.Fatalf("应仍有 2 条出链，实际 %d 条", len(ls))
	}
	for _, l := range ls {
		if !l.Target.Valid || l.Target.Int64 != targetID {
			t.Fatalf("改写后出链应仍指向目标，实际 %+v", l)
		}
	}
}

func TestSuggestPrefersPrefixAndHitsAlias(t *testing.T) {
	ctx, d := linkTestDB(t)
	addNote(t, d, "jjjjjjjjjjjjjjjjjjjjjj", "项目周报归档", "", "")
	addNote(t, d, "kkkkkkkkkkkkkkkkkkkkkk", "周报模板", "", "")
	// 别名是空格分隔的拼串：整词命中才会被服务端 instr 捞到（`go` 不得命中 `django`）。
	addNote(t, d, "llllllllllllllllllllll", "随手记", "", "项目 会议")

	got, err := SuggestNotes(ctx, d, "项目", 10)
	if err != nil {
		t.Fatalf("检索失败：%v", err)
	}
	// 前缀命中排第一、整词别名命中排第二（都在"最近更新"补位之前）；
	// "周报模板"不包含"项目"，是补位进来的，只能排在两个命中之后。
	if len(got) < 2 {
		t.Fatalf("应至少命中 2 条（标题前缀 + 别名），实际 %d 条：%+v", len(got), got)
	}
	if got[0].Title != "项目周报归档" {
		t.Fatalf("前缀命中应排第一，实际首位是 %q", got[0].Title)
	}
	if got[1].Title != "随手记" {
		t.Fatalf("整词别名命中应排第二，实际第二位是 %q", got[1].Title)
	}

	// 空查询 = 最近更新，不应报错也不应为空。
	all, err := SuggestNotes(ctx, d, "", 10)
	if err != nil {
		t.Fatalf("空查询失败：%v", err)
	}
	if len(all) != 3 {
		t.Fatalf("空查询应返回全部 3 篇，实际 %d 篇", len(all))
	}
}

func TestResolveTitlesOmitsMisses(t *testing.T) {
	ctx, d := linkTestDB(t)
	addNote(t, d, "mmmmmmmmmmmmmmmmmmmmmm", "有这篇", "", "")

	got, err := ResolveTitles(ctx, d, []string{"有这篇", "没有这篇", "  有这篇  "})
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if got["有这篇"] != "mmmmmmmmmmmmmmmmmmmmmm" {
		t.Fatalf("应解析出 uid，实际 %+v", got)
	}
	// 未命中的**不得**出现在 map 里：调用方据此画虚线，伪造 uid 会变成 404 链接。
	if _, ok := got["没有这篇"]; ok {
		t.Fatalf("未命中的标题不应出现在结果里：%+v", got)
	}
}
