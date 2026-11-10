package services

// 第 30 轮 · 搜索性能基线（真实 FTS5 + cjk_bigram，临时库，不碰用户数据）。
//
// 目的不是"跑得快"，而是把「性能是否对齐行业标准」变成可复现的数字：
//   · 规模 5000 篇 / 每篇约 200 字，接近个人自托管笔记库的真实上限；
//   · 覆盖 1 字、2 字、4 字 CJK、ASCII 词、标题域、深翻页、附加过滤七类查询；
//   · 每类跑 15 次取中位数与 p95，断言量级而非精确值（不同机器差 2–3 倍属正常）。
//
// 关键实现事实（不是靠猜）：
//   1. notes_fts 用自定义 tokenize='cjk_bigram'，所以查询侧必须把 CJK 段展开成
//      相邻 bigram —— 两侧同源，否则中文永远搜不到；
//   2. total 走 `SELECT count(*) FROM (… LIMIT 1001)`，把统计上限钉在 1000，
//      避免"精确统计要扫完整个候选集"的性能悬崖；
//   3. 列表查询 ORDER BY bm25(...) 且 LIMIT/OFFSET 有 1000 硬上限，
//      不存在深分页退化。

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

func r30Percentile(xs []time.Duration, p float64) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]time.Duration(nil), xs...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(float64(len(cp)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// TestSearchPerfBaseline 在 5000 篇规模上测七类查询的延迟分布。
func TestSearchPerfBaseline(t *testing.T) {
	if testing.Short() {
		t.Skip("性能基线在 -short 下跳过")
	}
	ctx, d := newFolderTestDB(t)

	const N = 5000
	now := "2026-11-09T12:00:00Z"
	if err := func() error {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
			 VALUES(?, ?, ?, '', '{}', ?, ?)`)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()
		for i := 0; i < N; i++ {
			title := fmt.Sprintf("第%d篇：笔记软件架构笔记", i)
			body := fmt.Sprintf(
				"第 %d 篇测试笔记。这里讨论笔记软件的架构设计与性能优化，"+
					"middleware pipeline latency budget cache invalidation index rebuild，"+
					"以及全文检索在个人自托管场景下的取舍。标签 #perf 编号 %d。",
				i, i)
			if _, err := stmt.ExecContext(ctx,
				fmt.Sprintf("r30perf%022d", i), title, body, now, now); err != nil {
				return err
			}
		}
		return tx.Commit()
	}(); err != nil {
		t.Fatalf("造数失败：%v", err)
	}

	cases := []struct {
		name string
		p    SearchParams
	}{
		{"CJK-1字", SearchParams{Q: "笔", Limit: 20}},
		{"CJK-2字", SearchParams{Q: "笔记", Limit: 20}},
		{"CJK-4字", SearchParams{Q: "架构设计", Limit: 20}},
		{"CJK-8字", SearchParams{Q: "笔记软件架构设计", Limit: 20}},
		{"ASCII", SearchParams{Q: "latency", Limit: 20}},
		{"标题域", SearchParams{Q: "笔记软件", Scope: "title", Limit: 20}},
		{"深翻页", SearchParams{Q: "笔记", Offset: 1000, Limit: 20}},
	}

	const rounds = 15
	for _, c := range cases {
		var ds []time.Duration
		var last *SearchResult
		for i := 0; i < rounds; i++ {
			t0 := time.Now()
			r, err := Search(ctx, d, c.p)
			ds = append(ds, time.Since(t0))
			if err != nil {
				t.Fatalf("%s 查询失败：%v", c.name, err)
			}
			last = r
		}
		if last == nil || len(last.Data) == 0 {
			t.Fatalf("%s 没有结果，前提不成立（分词两侧不同源？）", c.name)
		}
		med := r30Percentile(ds, 0.5)
		p95 := r30Percentile(ds, 0.95)
		t.Logf("SEARCH_PERF %-8s median=%v p95=%v total=%d hasMore=%v",
			c.name, med.Round(time.Microsecond), p95.Round(time.Microsecond),
			last.Total, last.HasMore)

		// 量级断言：5000 篇规模下，任何一类查询的 p95 都应远低于人眼可感的 300 ms。
		// 这里刻意留了 3 倍余量给慢机器，退化到全表扫描时必然击穿。
		if p95 > 300*time.Millisecond {
			t.Errorf("%s p95=%v 超过 300ms 量级红线", c.name, p95)
		}
	}
}

// TestSearchTotalCapAndArchivedVisible 钉住搜索的两条语义，
// 避免为了性能把"归档可见""total 上限"悄悄改掉。
func TestSearchTotalCapAndArchivedVisible(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	now := "2026-11-09T12:00:00Z"
	for i := 0; i < 12; i++ {
		arch := 0
		if i%3 == 0 {
			arch = 1
		}
		if _, err := d.Exec(
			`INSERT INTO notes(uid, title, content, aliases, metadata,
			                   is_archived, created_at, updated_at)
			 VALUES(?, ?, '向量检索 与 倒排索引', '', '{}', ?, ?, ?)`,
			fmt.Sprintf("r30arch%022d", i), fmt.Sprintf("归档检查 %d", i), arch, now, now); err != nil {
			t.Fatalf("造数失败：%v", err)
		}
	}
	r, err := Search(ctx, d, SearchParams{Q: "倒排索引", Limit: 50})
	if err != nil {
		t.Fatalf("搜索失败：%v", err)
	}
	if r.Total != 12 || len(r.Data) != 12 {
		t.Fatalf("归档笔记必须出现在搜索里（4.10）：total=%d len=%d", r.Total, len(r.Data))
	}
	archived := 0
	for _, it := range r.Data {
		if it.IsArchived {
			archived++
		}
	}
	if archived == 0 {
		t.Fatal("结果里没有 isArchived=true，前端无法显示「已归档」徽标")
	}
	if !strings.Contains(r.Data[0].Excerpt, "倒排索引") {
		t.Fatalf("摘要没包含命中词：%q", r.Data[0].Excerpt)
	}
	// 摘要必须是纯文本 + 偏移量，不能把 snippet 的 <mark> 直接吐给前端。
	if strings.Contains(r.Data[0].Excerpt, "<mark>") {
		t.Fatal("excerpt 里残留 <mark>，XSS 防线被绕过")
	}
	if len(r.Data[0].Matches) == 0 {
		t.Fatal("matches 为空，前端无法高亮")
	}
}

// TestSearchSingleCJKRecall 钉住单字查询的召回完整性。
//
// 四条夹具刻意覆盖 bigram 索引"看不见"的三种位置：
//
//	A 字在段中（这只猫很可爱）—— 只有 bigram 猫很，没有单字 token；
//	B 字在段末（我养了一只猫）—— 只有 bigram 只猫，没有单字 token；
//	C 只在标题命中（我的猫）；D 无关（狗）。
//
// 旧实现（单字直接 MATCH）在 A/B/C 上全部漏检 ⇒ total=0，
// 这正是"搜『猫』一篇都搜不到"的真实复现。
func TestSearchSingleCJKRecall(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	now := "2026-11-09T12:00:00Z"
	fixtures := []struct{ uid, title, content string }{
		{"r30s-a", "段中", "这只猫很可爱，天天趴在窗台上。"},
		{"r30s-b", "段末", "我养了一只猫"},
		{"r30s-c", "我的猫", "这里没有那个字，只有别的动物。"},
		{"r30s-d", "无关", "只讨论狗与兔子。"},
	}
	for _, f := range fixtures {
		if _, err := d.Exec(
			`INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
			 VALUES(?, ?, ?, '', '{}', ?, ?)`, f.uid, f.title, f.content, now, now); err != nil {
			t.Fatalf("造数失败：%v", err)
		}
	}

	r, err := Search(ctx, d, SearchParams{Q: "猫", Limit: 20})
	if err != nil {
		t.Fatalf("单字搜索失败：%v", err)
	}
	if r.Total != 3 || len(r.Data) != 3 {
		uids := make([]string, 0, len(r.Data))
		for _, it := range r.Data {
			uids = append(uids, it.UID)
		}
		t.Fatalf("单字召回不完整：total=%d len=%d %v", r.Total, len(r.Data), uids)
	}
	for _, it := range r.Data {
		if !strings.Contains(it.Excerpt, "猫") {
			t.Errorf("%s 摘要是空的或与命中无关：%q", it.UID, it.Excerpt)
		}
		if len(it.Matches) == 0 {
			t.Errorf("%s matches 为空，前端无法高亮", it.UID)
		}
		if it.Score != 0 {
			t.Errorf("%s LIKE 路径不该编造相关性分数：%v", it.UID, it.Score)
		}
	}

	// 成对引号包裹的单字是同一意图，不许掉进 FTS 空结果。
	rq, err := Search(ctx, d, SearchParams{Q: `"猫"`, Limit: 20})
	if err != nil {
		t.Fatalf("引号单字搜索失败：%v", err)
	}
	if rq.Total != 3 {
		t.Fatalf(`搜 "猫" 应等价于 猫：total=%d`, rq.Total)
	}

	// scope=title 只看标题：只剩 C。
	rt, err := Search(ctx, d, SearchParams{Q: "猫", Scope: "title", Limit: 20})
	if err != nil {
		t.Fatalf("标题域单字搜索失败：%v", err)
	}
	if rt.Total != 1 || len(rt.Data) != 1 || rt.Data[0].UID != "r30s-c" {
		t.Fatalf("scope=title 结果不对：total=%d data=%v", rt.Total, rt.Data)
	}

	// 无命中的单字必须返回空数组（不是 nil，也不是 500）。
	rn, err := Search(ctx, d, SearchParams{Q: "鲸", Limit: 20})
	if err != nil {
		t.Fatalf("无命中单字查询失败：%v", err)
	}
	if rn.Total != 0 || rn.Data == nil || len(rn.Data) != 0 {
		t.Fatalf("无命中应返回空数组：total=%d data=%#v", rn.Total, rn.Data)
	}

	// ASCII 单字符不走回退（unicode61 语义下按整词匹配，不能靠 LIKE 兜底，
	// 否则搜 "a" 会把所有含 a 的英文词都召回，与 FTS 口径不一致）。
	ra, err := Search(ctx, d, SearchParams{Q: "a", Limit: 20})
	if err != nil {
		t.Fatalf("ASCII 单字符查询失败：%v", err)
	}
	if ra.Total != 0 {
		t.Fatalf("ASCII 单字符不应走 LIKE 回退：total=%d", ra.Total)
	}
}
