// Command db 是 9.6「基准测试与门禁」中**数据库 / 后端**可测项的实测程序。
//
// 由 scripts/bench/run.mjs 调用；结果以 JSON 写到 --out，再汇总为最终报告。
// 所有进度信息走 **stderr**，stdout 保持干净，便于 run.mjs 解析。
//
// 设计原则（对应"不得出现虚假 pass"）：
//   - 每一项要么给出**实测值**并对照阈值判 pass/fail，要么明确标 **skipped** 并写明
//     「为什么现在测不了」与「归属哪个阶段」。**没有**"测不了就当通过"的分支。
//   - 只调用 internal/db 与 internal/services 的**导出**入口，不触碰内部实现（黑盒）。
//   - 语料用固定种子生成（9.6 C：可重复执行）。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"notes/internal/db"
	"notes/internal/services"
	"notes/scripts/benchutil"
)

// insertSQL 与生产写入一致：aliases / metadata 都写默认值。
const insertSQL = `INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
                   VALUES(?, ?, ?, ?, ?, ?, ?)`

// searchSQL 是 5.4.3 的搜索查询形态：
//   - snippet() 取正文列（列号 1），bm25 权重 title 10.0 / content 1.0 / aliases 5.0；
//   - ORDER BY score, n.id —— n.id 是 LIMIT/OFFSET 必需的 tie-breaker（5.4.3）。
const searchSQL = `SELECT n.uid,
       snippet(notes_fts, 1, '<mark>', '</mark>', '…', 64) AS excerpt,
       bm25(notes_fts, 10.0, 1.0, 5.0)                    AS score
FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
WHERE notes_fts MATCH ? AND n.deleted_at IS NULL
ORDER BY score, n.id
LIMIT ?`

// listSQL 与 listCursorSQL 是 5.2.1 的列表面两套写法（SELECT 列表完全相同）。
// searchNarrowSQLFmt 是 5.4.3 的搜索查询 + **5.4.3.1 的收窄条件**（%s 处填收窄子句）。
//
// 5.4.3.1 第 2 条要求：用 1 万篇语料分别测"无过滤 / 大文件夹过滤（命中 ≥ 全库 50%）/
// 小标签过滤（命中 ≤ 10 篇）"三种场景的 P95，**必须实测并留档**。
const searchNarrowSQLFmt = `SELECT n.uid,
       snippet(notes_fts, 1, '<mark>', '</mark>', '…', 64) AS excerpt,
       bm25(notes_fts, 10.0, 1.0, 5.0)                    AS score
FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
WHERE notes_fts MATCH ? AND n.deleted_at IS NULL %s
ORDER BY score, n.id
LIMIT ?`

const listSQL = `SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version
FROM notes
WHERE is_archived = 0 AND deleted_at IS NULL
ORDER BY updated_at DESC, id DESC
LIMIT ? OFFSET ?`

const listCursorSQL = `SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version
FROM notes
WHERE is_archived = 0 AND deleted_at IS NULL
  AND (updated_at, id) < (?, ?)
ORDER BY updated_at DESC, id DESC
LIMIT ?`

// ── 报告结构 ──────────────────────────────────────────────────────────

// observed 记录"场景尚未完整、但已能测到一部分"的参考值。
// 它**不参与** pass 判定 —— 只用于让跳过项也有可追溯的数字。
type observed struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
	Scope string  `json:"scope"`
}

type item struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Section   string    `json:"section"`
	Threshold string    `json:"threshold"`
	Value     *float64  `json:"value,omitempty"`
	Unit      string    `json:"unit,omitempty"`
	Status    string    `json:"status"` // pass / fail / skipped
	Detail    string    `json:"detail,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Stage     string    `json:"stage,omitempty"`
	Observed  *observed `json:"observed,omitempty"`
}

type envInfo struct {
	GOOS     string `json:"goos"`
	GOARCH   string `json:"goarch"`
	Docs     int    `json:"docs"`
	AvgBytes int    `json:"avgBytes"`
	ListRows int    `json:"listRows"`
	Seed     int64  `json:"seed"`
}

type dbReport struct {
	GeneratedAt string  `json:"generatedAt"`
	Env         envInfo `json:"env"`
	Items       []item  `json:"items"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "基准失败:", err)
		os.Exit(1)
	}
}

func run() error {
	docs := flag.Int("docs", 10000, "FTS 语料篇数（9.6：1 万篇 < 90 s）")
	size := flag.Int("size", 5120, "每篇正文字节数（9.1：平均 5 KB）")
	listRows := flag.Int("list-rows", 10000, "列表面测试行数（9.6：1 万行）")
	seed := flag.Int64("seed", 20261008, "语料随机种子（固定 = 可复现）")
	dataDir := flag.String("data-dir", filepath.Join("tmp", "bench", "data"), "基准库目录（每次运行重建）")
	out := flag.String("out", filepath.Join("tmp", "bench", "db.json"), "JSON 输出路径")
	flag.Parse()

	ctx := context.Background()

	if err := os.RemoveAll(*dataDir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}

	// 【审查修正 M1.3-F8】语料下限校验。
	//
	// seedTargets 需要为 20 组查询词 + 20 组召回目标各占一篇**互不重复**的文档（共 40 篇）。
	// 篇数不足时后 20 组抢不到空位，目标文档根本没进库，recall 必然 0 % 并判 fail ——
	// 而报告只显示"0 / 20"，看不出是"实现有问题"还是"语料太小"。
	// 基准脚本对非法参数应当**早失败并说清原因**，而不是产出一个看似合理的坏数字。
	if *docs < benchutil.MinDocs {
		return fmt.Errorf("--docs=%d 太小：语料至少要 %d 篇，需为 %d 组查询词 + %d 组召回目标各留一篇互不重复的文档（建议用默认值 10000）",
			*docs, benchutil.MinDocs, len(benchutil.QueryTerms), len(benchutil.RecallCases))
	}

	rep := dbReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Env: envInfo{
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
			Docs: *docs, AvgBytes: *size, ListRows: *listRows, Seed: *seed,
		},
	}
	var items []item

	// ---------- 建库（这一次不计入冷启动：库还是空的） ----------
	st, err := db.OpenWithMigrations(ctx, *dataDir)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "生成语料：%d 篇 × %d 字节 …\n", *docs, *size)
	corpus := benchutil.GenerateCorpus(*docs, *size, *seed)

	// ---------- 导入路径（8.1：后台任务走任务池）+ 主池阻塞探针 ----------
	const batchSize = 200 // 8.1：导入每 200 篇提交一次
	var (
		rebuildSec   float64
		insertSec    float64
		importMaxMs  float64
		importProbes int
		importErrs   []string
	)

	fmt.Fprintf(os.Stderr, "导入 %d 篇（%d 篇/批，FTS 开关关闭）…\n", len(corpus), batchSize)
	t0 := time.Now()
	if err = db.WithFTSOff(ctx, st.TaskDB, func() error {
		probe := startProbe(ctx, st, 10*time.Millisecond)
		for start := 0; start < len(corpus); start += batchSize {
			end := start + batchSize
			if end > len(corpus) {
				end = len(corpus)
			}
			if err := db.WithWriteTx(ctx, st.TaskDB, func(conn *sql.Conn) error {
				stx, err := conn.PrepareContext(ctx, insertSQL)
				if err != nil {
					return err
				}
				defer func() { _ = stx.Close() }()
				for i := start; i < end; i++ {
					if _, err := stx.ExecContext(ctx, corpus[i].UID, corpus[i].Title,
						corpus[i].Content, "", "{}", corpus[i].UpdatedAt, corpus[i].UpdatedAt); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				probe.stop()
				return err
			}
			if (start/batchSize)%25 == 0 && start > 0 {
				fmt.Fprintf(os.Stderr, "  已写入 %d / %d 篇\n", end, len(corpus))
			}
		}
		insertSec = time.Since(t0).Seconds()

		// 探针必须在 rebuild **之前**停 —— 9.6 明确"除 FTS 重建阶段外 < 1 s"。
		probe.stop()
		importMaxMs = probe.maxMs()
		importProbes, importErrs = probe.snapshot()

		// 5.4.5 第 3 步：一次性全量建索引。
		fmt.Fprintf(os.Stderr, "FTS 全量重建（rebuild）…\n")
		t1 := time.Now()
		if err := db.RebuildFTS(ctx, st.TaskDB); err != nil {
			return err
		}
		rebuildSec = time.Since(t1).Seconds()

		// 【审查修正 M1.3-F1】列表基准要 1 万行；语料不足时补齐。
		//
		// 补齐**必须放在 rebuild 之后**（仍在 WithFTSOff 内，故 pad 行不会进 FTS）：
		// 放在之前的话，rebuild 实际索引的是 max(docs, listRows) 篇，而 fts_index 的
		// 阈值按 docs 折算 —— 两者不匹配。默认配置（都是 1 万）看不出问题，但只要
		// --docs=2000 而 --list-rows 保持默认，就会变成"索引 1 万篇、按 2,000 篇的
		// 18 s 判定"，必然 fail 且原因完全误导。
		//
		// pad 行内容是纯 ASCII 的 'y'，不含中文，不参与任何查询 / 召回测量，
		// 不进 FTS 没有副作用。
		if pad := *listRows - len(corpus); pad > 0 {
			fmt.Fprintf(os.Stderr, "  补齐 %d 行以满足列表面 1 万行（不进 FTS）\n", pad)
			if err := insertPad(ctx, st, pad); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("导入 / 重建失败: %w", err)
	}
	fmt.Fprintf(os.Stderr, "  写入 %.1f s，rebuild %.1f s\n", insertSec, rebuildSec)

	// 阈值：9.6 写的是"5,000 篇 < 45 s（折算 1 万篇 < 90 s）"，故按篇数线性折算。
	indexThreshold := 45.0 * float64(*docs) / 5000.0
	items = append(items, item{
		ID:        "fts_index",
		Title:     fmt.Sprintf("%d 篇全量 FTS 建索引 < %.0f s", *docs, indexThreshold),
		Section:   "9.6",
		Threshold: fmt.Sprintf("< %.0f s", indexThreshold),
		Value:     ptr(rebuildSec),
		Unit:      "s",
		Status:    statusOf(rebuildSec < indexThreshold),
		Detail:    fmt.Sprintf("实测 %.1f s（写入 %.1f s 不计入）", rebuildSec, insertSec),
	})

	// 9.6 另有一行"FTS 重建阶段的阻塞窗口：1 万篇 ≤ 90 s"。
	// 只有语料真是 1 万篇时才用实测值判定；否则不给折算值（折算不是实测）。
	if *docs >= 10000 {
		items = append(items, item{
			ID:        "fts_rebuild_window",
			Title:     "FTS 重建阶段的阻塞窗口 1 万篇 ≤ 90 s",
			Section:   "9.6",
			Threshold: "≤ 90 s",
			Value:     ptr(rebuildSec),
			Unit:      "s",
			Status:    statusOf(rebuildSec <= 90),
			Detail:    "与 fts_index 同一次 rebuild；窗口内业务写会被阻塞（8.1 的 503 DB_BUSY）",
		})
	} else {
		items = append(items, item{
			ID:        "fts_rebuild_window",
			Title:     "FTS 重建阶段的阻塞窗口 1 万篇 ≤ 90 s",
			Section:   "9.6",
			Threshold: "≤ 90 s",
			Status:    "skipped",
			Reason:    fmt.Sprintf("需 --docs=10000 才可直接判定；当前 %d 篇（折算值不作准出依据）", *docs),
			Stage:     "M1.3（保持 --docs 默认值即可）",
			Observed:  &observed{Value: rebuildSec, Unit: "s", Scope: fmt.Sprintf("%d 篇实测", *docs)},
		})
	}

	// ---------- 导入期主池写最大阻塞（除 FTS 重建阶段） ----------
	blockOK := importMaxMs < 1000 && len(importErrs) == 0
	// 【审查修正 M1.3-F5】写明实际导入篇数：9.6 原文是"导入 2,000 篇期间"，
	// 而本脚本按 --docs 导入（默认 1 万篇，是**更严格**的场景）。
	// 不写明的话，看报告的人无法判断测的是多少篇。
	detail := fmt.Sprintf("导入 %d 篇（%d 篇/批，走任务池）；主池探针 %d 次，最大阻塞 %.0f ms", len(corpus), batchSize, importProbes, importMaxMs)
	if len(importErrs) > 0 {
		detail += "；出现错误：" + strings.Join(importErrs, " | ")
	}
	items = append(items, item{
		ID:        "import_block_excl_rebuild",
		Title:     "导入期间主池写最大阻塞（除 FTS 重建阶段）< 1 s",
		Section:   "9.6（8.1）",
		Threshold: "< 1000 ms",
		Value:     ptr(importMaxMs),
		Unit:      "ms",
		Status:    statusOf(blockOK),
		Detail:    detail,
	})

	// ---------- 冷启动（含内存倒排表加载） ----------
	// 内存倒排表属 M2.4（mentionService），此处只测 DB 层，故**不判 pass**。
	if err := st.Close(); err != nil {
		return err
	}
	t1 := time.Now()
	st, err = db.OpenWithMigrations(ctx, *dataDir)
	if err != nil {
		return err
	}
	// 【审查修正 M2.4-F4】M2.4 已落地内存倒排表（mentionService），
	// 9.6 该项写的是"冷启动（**含内存倒排表加载**）< 3 s"，
	// 因此这里必须补上 RebuildMentionIndex 才算测到整项 —— 本项由 skipped 转为实测。
	if err := services.RebuildMentionIndex(ctx, st.DB); err != nil {
		return err
	}
	coldStartMs := float64(time.Since(t1)) / float64(time.Millisecond)
	defer func() { _ = st.Close() }()
	items = append(items, item{
		ID:        "cold_start",
		Title:     "冷启动（含内存倒排表加载）< 3 s",
		Section:   "9.6",
		Threshold: "< 3000 ms",
		Value:     ptr(coldStartMs),
		Unit:      "ms",
		Status:    statusOf(coldStartMs < 3000),
		Detail:    fmt.Sprintf("OpenWithMigrations（迁移 + 8.3 启动自检 + 分词器注册）+ RebuildMentionIndex；%d 篇", *docs),
	})

	// ---------- 20 组查询 P95 ----------
	var qSamples []time.Duration
	for _, term := range benchutil.QueryTerms {
		expr := services.BuildMatchExpr(term)
		if expr == "" {
			continue
		}
		t2 := time.Now()
		rows, err := st.DB.QueryContext(ctx, searchSQL, expr, 50)
		if err != nil {
			return fmt.Errorf("查询 %q 失败: %w", term, err)
		}
		cnt := 0
		for rows.Next() {
			var uid, sn string
			var score float64
			if err := rows.Scan(&uid, &sn, &score); err != nil {
				_ = rows.Close()
				return err
			}
			cnt++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		qSamples = append(qSamples, time.Since(t2))
	}
	queryP95 := benchutil.P95(qSamples)
	items = append(items, item{
		ID:        "query_p95",
		Title:     "20 组查询 P95 < 150 ms",
		Section:   "9.6",
		Threshold: "< 150 ms",
		Value:     ptr(queryP95),
		Unit:      "ms",
		Status:    statusOf(queryP95 < 150),
		Detail:    fmt.Sprintf("%d 组查询（5.4.3 形态，含 snippet 与 bm25）", len(qSamples)),
	})

	// ---------- 中文短语召回 ≥ 90% ----------
	hit := 0
	for i, c := range benchutil.RecallCases {
		uids, err := searchTopUIDs(ctx, st, services.BuildMatchExpr(c.Query), 20)
		if err != nil {
			return err
		}
		want := fmt.Sprintf("recall-%02d", i)
		for _, u := range uids {
			if u == want {
				hit++
				break
			}
		}
	}
	rate := float64(hit) / float64(len(benchutil.RecallCases)) * 100
	items = append(items, item{
		ID:        "recall",
		Title:     "中文短语查询召回 ≥ 90%",
		Section:   "9.6（5.4.4）",
		Threshold: "≥ 90 %",
		Value:     ptr(rate),
		Unit:      "%",
		Status:    statusOf(rate >= 90),
		Detail:    fmt.Sprintf("%d / %d 组目标文档进前 20（生产 BuildMatchExpr）", hit, len(benchutil.RecallCases)),
	})

	// ---------- 5.4.3.1 第 2 条：收窄场景的查询 P95（必须实测并留档） ----------
	//
	// 三种场景：无过滤（上面的 query_p95 已覆盖）、大文件夹（命中 ≥ 全库 50%）、
	// 小标签（命中 ≤ 10 篇）。任一超过 150 ms，按 5.4.3.1 本能力需**回退为仅在
	// scope=title 下可用**，故必须实测而不是假设。
	bigFolderID, smallTagID, hitBig, hitSmall, err := setupNarrowing(ctx, st, *docs)
	if err != nil {
		return err
	}
	type narrowScenario struct {
		id    string
		title string
		where string
		arg   int64
		hit   int
	}
	scenarios := []narrowScenario{
		{
			id:    "search_p95_folder",
			title: "大文件夹收窄（命中 ≥ 全库 50%）查询 P95 < 150 ms",
			where: `AND n.folder_id = ?`,
			arg:   bigFolderID,
			hit:   hitBig,
		},
		{
			id:    "search_p95_tag",
			title: "小标签收窄（命中 ≤ 10 篇）查询 P95 < 150 ms",
			where: `AND EXISTS (SELECT 1 FROM note_tags WHERE note_id = n.id AND tag_id = ?)`,
			arg:   smallTagID,
			hit:   hitSmall,
		},
	}
	for _, sc := range scenarios {
		sql := fmt.Sprintf(searchNarrowSQLFmt, sc.where)
		var samples []time.Duration
		for _, term := range benchutil.QueryTerms {
			expr := services.BuildMatchExpr(term)
			if expr == "" {
				continue
			}
			t2 := time.Now()
			rows, qerr := st.DB.QueryContext(ctx, sql, expr, sc.arg, 50)
			if qerr != nil {
				return fmt.Errorf("收窄查询 %q 失败: %w", term, qerr)
			}
			for rows.Next() {
				var uid, sn string
				var score float64
				if err := rows.Scan(&uid, &sn, &score); err != nil {
					_ = rows.Close()
					return err
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			samples = append(samples, time.Since(t2))
		}
		p95 := benchutil.P95(samples)
		items = append(items, item{
			ID:        sc.id,
			Title:     sc.title,
			Section:   "9.6（5.4.3.1 第 2 条）",
			Threshold: "< 150 ms（超标本能力按 5.4.3.1 回退为仅 scope=title 可用）",
			Value:     ptr(p95),
			Unit:      "ms",
			Status:    statusOf(p95 < 150),
			Detail:    fmt.Sprintf("%d 组查询；收窄后候选 %d 篇 / 全库 %d 篇", len(samples), sc.hit, *docs),
		})
	}

	// ---------- 1 万行列表面查询 P95 ----------
	var notes int
	if err := st.DB.QueryRowContext(ctx, `SELECT count(*) FROM notes`).Scan(&notes); err != nil {
		return err
	}
	// 【审查修正 M1.3-F2】样本只取**真实用法**：首页（OFFSET 0）+ 游标翻页。
	//
	// 原实现把 25 个样本做成"深 OFFSET 翻页"（offset 最大约 9940）。但按 5.2.1，
	// 列表**除首页外用游标分页**；3.3 更明确写了"搜索端点是唯一使用 LIMIT/OFFSET
	// 的端点"。也就是说，列表在深度 9940 处用 OFFSET 翻页是**产品里根本不会发生的
	// 调用**。OFFSET 越大越慢，混入后 P95 被系统性抬高，可能把本来达标的驱动
	// 误判为不达标 —— 而 9.6 对该行的"不通过的处理"是"检查索引方向与游标写法"，
	// 会照着错误方向排查。
	//
	// 按行业最佳实践，基准必须测**真实负载**（benchmark the real workload）。
	// 游标点数覆盖全表不同深度，因此"越翻越深"的场景仍然被测到。
	const (
		firstPageRuns = 5  // 首页是最热路径，多测几次
		cursorRuns    = 45 // 游标点分布全表，覆盖不同深度
	)
	cursors, err := pickCursors(ctx, st, *listRows, cursorRuns)
	if err != nil {
		return err
	}
	var listSamples []time.Duration
	for i := 0; i < firstPageRuns; i++ {
		t2 := time.Now()
		if err := drainList(ctx, st, listSQL, 50, 0); err != nil {
			return err
		}
		listSamples = append(listSamples, time.Since(t2))
	}
	for _, c := range cursors {
		t2 := time.Now()
		if err := drainCursor(ctx, st, c.updatedAt, c.id, 50); err != nil {
			return err
		}
		listSamples = append(listSamples, time.Since(t2))
	}
	listP95 := benchutil.P95(listSamples)
	items = append(items, item{
		ID:        "list_p95",
		Title:     "1 万行列表面查询 P95 < 50 ms",
		Section:   "9.6（5.2.1）",
		Threshold: "< 50 ms",
		Value:     ptr(listP95),
		Unit:      "ms",
		Status:    statusOf(listP95 < 50),
		Detail:    fmt.Sprintf("库内 %d 行；首页 %d 次 + 游标 %d 次共 %d 个样本（5.2.1 的完整 SELECT 列表）。按 5.2.1 与 3.3，列表除首页外走游标，故**不测深 OFFSET**", notes, firstPageRuns, cursorRuns, len(listSamples)),
	})

	// ---------- 1 万篇语料下无临时排序 ----------
	tempPlans, planDetails := checkNoTempSort(ctx, st)
	items = append(items, item{
		ID:        "no_temp_sort",
		Title:     "1 万篇语料下无临时排序",
		Section:   "M1 准出（15.4）",
		Threshold: "列表查询的执行计划中不出现 USE TEMP B-TREE",
		Value:     ptr(float64(len(tempPlans))),
		Unit:      "处",
		Status:    statusOf(len(tempPlans) == 0),
		Detail: "已检查：" + strings.Join(planDetails, "；") +
			"。注：搜索查询的 ORDER BY bm25(...) 需对候选集算分后排序，属 5.4.3 的设计使然，不纳入本项",
	})

	// ---------- 单篇保存 P95（5 KB 正文） ----------
	// 【阶段复核】M2.3 版本历史（internal/services/versionService.go）与 M2.4 提及扫描
	// （internal/services/mentionService.go 的 scanMentions）**都已落地**，旧注释写的
	// "当前不存在"已过期。本项仍是 skipped，但真实原因变了：本基准是 **DB 层直连**，
	// 只插 notes 表，不经过 service 层的保存链路（乐观锁 + 版本历史 + 提及扫描 + outbox），
	// 测到的不是产品里真正跑的那条路径。按"不得虚假 pass"，仍标 skipped，但写明真实缺口。
	var saveSamples []time.Duration
	// 【审查修正 M1.3-F3】按**字节**构造 5 KB 正文，不能按字符数。
	//
	// 原写法 `5120/45+1` 是按"字符数"估的，但 UTF-8 下中文占 3 字节：该句实测
	// 86 字节 × 114 次 = 9,804 字节，是目标 5120 的 **1.9 倍**。
	// 该项虽是 skipped（等 M2.3 / M2.4），但 observed 参考值失真近一倍同样是虚假数据。
	// 注意：Go 的 len(string) 返回**字节数**（本句 86 字节，不是 36 个字符），
	// 故 5120/86 = 59 次 → 5074 字节 ≈ 5 KB。用常数而非字面量，改句不会引入偏差。
	const saveBodyUnit = "这是一段用于保存基准的中文正文，长度按 9.1 的平均 5 KB 构造。"
	body := strings.Repeat(saveBodyUnit, 5120/len(saveBodyUnit))
	now := "2026-10-09T00:00:00Z"
	for i := 0; i < 50; i++ {
		uid := fmt.Sprintf("bench-save-%03d", i)
		t2 := time.Now()
		if err := db.WithWriteTx(ctx, st.DB, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, insertSQL, uid, "保存基准", body, "", "{}", now, now)
			return err
		}); err != nil {
			return err
		}
		saveSamples = append(saveSamples, time.Since(t2))
	}
	saveP95 := benchutil.P95(saveSamples)
	items = append(items, item{
		ID:        "save_p95",
		Title:     "单篇保存 P95（5 KB 正文）< 120 ms",
		Section:   "9.6",
		Threshold: "< 120 ms",
		Status:    "skipped",
		Reason:    "M2.3 版本历史与 M2.4 提及扫描已落地（internal/services/{versionService,mentionService}.go），但本基准是 DB 层直连、只插 notes 表，不经过 service 层的完整保存链路（乐观锁 + 版本历史 + 提及扫描 + outbox），故仍不足以判定整项；DB 层实测见 observed",
		Stage:     "M4.1（全量基准）：需先把基准改为走 services 的完整保存链路才能判定。注意 DB 层实测在 synchronous=FULL 下已接近甚至超过 120 ms 阈值，改判实测前须先在 Linux 复核（15.5 的 B 级验收）",
		Observed:  &observed{Value: saveP95, Unit: "ms", Scope: fmt.Sprintf("DB 层单篇 INSERT（%d 字节正文，含 FTS 触发器与 synchronous=FULL），不含提及扫描与版本历史", len(body))},
	})

	// ---------- 输出 ----------
	rep.Items = items
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	for _, it := range items {
		fmt.Fprintf(os.Stderr, "  %-8s %-10s %s\n", it.Status, it.ID, it.Title)
	}
	fmt.Fprintf(os.Stderr, "JSON 报告: %s\n", *out)
	return nil
}

// ── 阻塞探针 ──────────────────────────────────────────────────────────

// blockProbe 反复在主池上做一个最小写事务，记录**最大**耗时。
//
// 这是 9.6「导入期间主池写最大阻塞」的直接度量：主池与 taskDB 争同一个写锁，
// 探针等待的时间就是业务请求等待的时间（8.1 的 503 DB_BUSY 正由此而来）。
type blockProbe struct {
	stopCh chan struct{}
	doneCh chan struct{}
	once   sync.Once
	mu     sync.Mutex
	max    time.Duration
	errs   []string
	n      int
}

func startProbe(ctx context.Context, st *db.Store, interval time.Duration) *blockProbe {
	p := &blockProbe{stopCh: make(chan struct{}), doneCh: make(chan struct{})}
	go func() {
		defer close(p.doneCh)
		for {
			select {
			case <-p.stopCh:
				return
			default:
			}
			t0 := time.Now()
			err := db.WithWriteTx(ctx, st.DB, func(conn *sql.Conn) error {
				_, err := conn.ExecContext(ctx, `UPDATE notes SET is_favorite = 0 WHERE uid = 'uid-000000'`)
				return err
			})
			p.record(time.Since(t0), err)
			time.Sleep(interval)
		}
	}()
	return p
}

func (p *blockProbe) record(d time.Duration, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	if d > p.max {
		p.max = d
	}
	if err != nil && len(p.errs) < 3 {
		p.errs = append(p.errs, err.Error())
	}
}

// stop 幂等：批量写入出错的分支与正常分支都会调它，不能重复 close channel。
func (p *blockProbe) stop() {
	p.once.Do(func() {
		close(p.stopCh)
		<-p.doneCh
	})
}

func (p *blockProbe) maxMs() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return float64(p.max) / float64(time.Millisecond)
}

func (p *blockProbe) snapshot() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.errs))
	copy(out, p.errs)
	return p.n, out
}

// ── 辅助 ──────────────────────────────────────────────────────────────

func insertPad(ctx context.Context, st *db.Store, n int) error {
	const batchSize = 200
	for start := 0; start < n; start += batchSize {
		end := start + batchSize
		if end > n {
			end = n
		}
		if err := db.WithWriteTx(ctx, st.TaskDB, func(conn *sql.Conn) error {
			stx, err := conn.PrepareContext(ctx, insertSQL)
			if err != nil {
				return err
			}
			defer func() { _ = stx.Close() }()
			for i := start; i < end; i++ {
				if _, err := stx.ExecContext(ctx, fmt.Sprintf("pad-%06d", i), "补齐行",
					strings.Repeat("y", 200), "", "{}", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func searchTopUIDs(ctx context.Context, st *db.Store, expr string, n int) ([]string, error) {
	rows, err := st.DB.QueryContext(ctx, searchSQL, expr, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var uids []string
	for rows.Next() {
		var uid, sn string
		var score float64
		if err := rows.Scan(&uid, &sn, &score); err != nil {
			return nil, err
		}
		uids = append(uids, uid)
	}
	return uids, rows.Err()
}

type cursor struct {
	updatedAt string
	id        int64
}

func pickCursors(ctx context.Context, st *db.Store, rows, runs int) ([]cursor, error) {
	out := make([]cursor, 0, runs)
	for i := 0; i < runs; i++ {
		off := (i * 397) % maxInt(rows-60, 1)
		var c cursor
		if err := st.DB.QueryRowContext(ctx,
			`SELECT updated_at, id FROM notes WHERE is_archived = 0 AND deleted_at IS NULL
			 ORDER BY updated_at DESC, id DESC LIMIT 1 OFFSET ?`, off).Scan(&c.updatedAt, &c.id); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func drainList(ctx context.Context, st *db.Store, q string, limit, offset int) error {
	rows, err := st.DB.QueryContext(ctx, q, limit, offset)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scanListRow(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func drainCursor(ctx context.Context, st *db.Store, updatedAt string, id int64, limit int) error {
	rows, err := st.DB.QueryContext(ctx, listCursorSQL, updatedAt, id, limit)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scanListRow(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// scanListRow 必须把 5.2.1 SELECT 列表的 13 列全部读掉：少读一列会让驱动提前
// 关闭语句，测出来的就不是真实耗时。
func scanListRow(rows *sql.Rows) error {
	var (
		id       int64
		uid      string
		title    string
		excerpt  string
		isPinned int
		isFav    int
		isArch   int
		icon     sql.NullString
		cover    sql.NullString
		folderID sql.NullInt64
		created  string
		updated  string
		version  int
	)
	return rows.Scan(&id, &uid, &title, &excerpt, &isPinned, &isFav, &isArch,
		&icon, &cover, &folderID, &created, &updated, &version)
}

// checkNoTempSort 用 EXPLAIN QUERY PLAN 检查列表查询是否走了索引排序。
//
// 只检查**列表**的排序模板 —— M1 准出说的是"1 万篇语料下无临时排序"，
// 指的就是列表不能靠临时 B 树排 1 万行。
// 覆盖 002_indexes.sql 定义的全部列表排序路径：updated（首页 + 游标）、created、
// title 升 / 降序（两个索引）、folder 筛选。
// 搜索的 ORDER BY bm25(...) 必然排序（候选集要先算分），属设计使然，不纳入。
func checkNoTempSort(ctx context.Context, st *db.Store) ([]string, []string) {
	plans := []struct{ name, q string }{
		{"列表·updated（首页）", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE is_archived = 0 AND deleted_at IS NULL
			ORDER BY updated_at DESC, id DESC LIMIT 50`},
		{"列表·updated（游标）", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE is_archived = 0 AND deleted_at IS NULL AND (updated_at, id) < ('2026-06-15T08:00:00Z', 999999)
			ORDER BY updated_at DESC, id DESC LIMIT 50`},
		{"列表·created", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE is_archived = 0 AND deleted_at IS NULL
			ORDER BY created_at DESC, id DESC LIMIT 50`},
		// 【审查修正 M1.3-F6】title 有**两个**索引（002_indexes.sql 的 idx_notes_title 与
		// idx_notes_title_d），升序与降序必须各查一次 —— 只查 ASC 就下"无临时排序"的
		// 结论是覆盖不全，可能给出假绿（本项是 M1 准出项，不能假绿）。
		{"列表·title 升序", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE is_archived = 0 AND deleted_at IS NULL
			ORDER BY title COLLATE NOCASE ASC, id ASC LIMIT 50`},
		{"列表·title 降序", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE is_archived = 0 AND deleted_at IS NULL
			ORDER BY title COLLATE NOCASE DESC, id DESC LIMIT 50`},
		// 5.2.1："筛选不改变 SELECT 列表"，文件夹筛选列表走 idx_notes_folder。
		{"列表·文件夹筛选", `EXPLAIN QUERY PLAN SELECT id FROM notes
			WHERE folder_id = 1 AND deleted_at IS NULL
			ORDER BY updated_at DESC, id DESC LIMIT 50`},
	}
	var temp []string
	var details []string
	for _, p := range plans {
		found, err := planUsesTempBTree(ctx, st, p.q)
		if err != nil {
			details = append(details, fmt.Sprintf("%s：检查失败 %v", p.name, err))
			temp = append(temp, p.name)
			continue
		}
		if found {
			temp = append(temp, p.name)
			details = append(details, fmt.Sprintf("%s：出现临时排序", p.name))
		} else {
			details = append(details, fmt.Sprintf("%s：无临时排序", p.name))
		}
	}
	return temp, details
}

func planUsesTempBTree(ctx context.Context, st *db.Store, q string) (bool, error) {
	rows, err := st.DB.QueryContext(ctx, q)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, parent, notUsed int64
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			return false, err
		}
		if strings.Contains(strings.ToUpper(detail), "TEMP B-TREE") {
			return true, nil
		}
	}
	return false, rows.Err()
}

func ptr(v float64) *float64 { return &v }

func statusOf(ok bool) string {
	if ok {
		return "pass"
	}
	return "fail"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// setupNarrowing 构造 5.4.3.1 第 2 条要求的两种收窄场景，返回 (大文件夹 id, 小标签 id,
// 文件夹命中篇数, 标签命中篇数, error)。
//
// 大文件夹：把 **≥ 全库 50%** 的笔记归入同一个文件夹（选择性低，候选集大，
//
//	要扫大量被过滤掉的行才能凑够 50 条 —— 这正是 5.4.3.1 担心的放大效应）。
//
// 小标签：只给 **≤ 10 篇**打同一个标签（选择性高，可能扫完整个候选集才确认结果不足）。
func setupNarrowing(ctx context.Context, st *db.Store, docs int) (int64, int64, int, int, error) {
	var folderID int64
	err := st.DB.QueryRowContext(ctx, `SELECT id FROM folders ORDER BY id LIMIT 1`).Scan(&folderID)
	if err != nil {
		if err != sql.ErrNoRows {
			return 0, 0, 0, 0, err
		}
		res, err := st.DB.ExecContext(ctx,
			`INSERT INTO folders(name, parent_id, sort_order, is_system, created_at)
			 VALUES('bench-big', NULL, 0, 0, '2026-01-01T00:00:00Z')`)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		folderID, err = res.LastInsertId()
		if err != nil {
			return 0, 0, 0, 0, err
		}
	}
	half := docs/2 + 1
	if _, err := st.DB.ExecContext(ctx,
		`UPDATE notes SET folder_id = ?
		  WHERE id IN (SELECT id FROM notes ORDER BY id LIMIT ?)`, folderID, half); err != nil {
		return 0, 0, 0, 0, err
	}
	var hitBig int
	if err := st.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM notes WHERE folder_id = ?`, folderID).Scan(&hitBig); err != nil {
		return 0, 0, 0, 0, err
	}

	res, err := st.DB.ExecContext(ctx,
		`INSERT INTO tags(name, color, created_at) VALUES('bench-small', '#888888', '2026-01-01T00:00:00Z')`)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	tagID, err := res.LastInsertId()
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if _, err := st.DB.ExecContext(ctx,
		`INSERT OR IGNORE INTO note_tags(note_id, tag_id)
		 SELECT id, ? FROM notes ORDER BY id LIMIT 8`, tagID); err != nil {
		return 0, 0, 0, 0, err
	}
	var hitSmall int
	if err := st.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM note_tags WHERE tag_id = ?`, tagID).Scan(&hitSmall); err != nil {
		return 0, 0, 0, 0, err
	}
	return folderID, tagID, hitBig, hitSmall, nil
}
