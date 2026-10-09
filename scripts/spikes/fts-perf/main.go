// Command fts-perf 验证 2.5 最大的单点赌注「ncruces/go-sqlite3（WASM 版 SQLite）」，
// 阈值取 9.6：
//
//	5,000 篇全量 FTS 建索引 < 45 s（折算 1 万篇 < 90 s）
//	20 组查询 P95          < 150 ms
//	1 万行列表面查询 P95    < 50 ms
//
// 语料按 9.1 的容量假设生成：中英混排、平均 5 KB。生成用固定种子，结果可复现。
// 不通过时按 2.5 触发驱动回退（mattn/go-sqlite3 或 modernc.org/sqlite）。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"

	"notes/scripts/spikes/spikeutil"
)

func main() {
	os.Exit(run())
}

type report struct {
	Docs          int     `json:"docs"`
	AvgBytes      int     `json:"avgBytes"`
	IndexBuildSec float64 `json:"indexBuildSec"`
	QueryP95Ms    float64 `json:"queryP95Ms"`
	ListRows      int     `json:"listRows"`
	ListP95Ms     float64 `json:"listP95Ms"`
	Thresholds    struct {
		IndexBuildSec float64 `json:"indexBuildSec"`
		QueryP95Ms    float64 `json:"queryP95Ms"`
		ListP95Ms     float64 `json:"listP95Ms"`
	} `json:"thresholds"`
}

func run() int {
	docs := flag.Int("docs", 5000, "FTS 建索引语料篇数（9.6：5,000）")
	size := flag.Int("size", 5120, "每篇正文字节数（9.1：平均 5 KB）")
	listRows := flag.Int("list-rows", 10000, "列表面测试行数（9.6：1 万行）")
	queries := flag.Int("queries", 20, "查询组数（9.6：20 组）")
	flag.Parse()

	c := spikeutil.NewChecker("2.5/WASM-FTS-perf")
	rep := report{Docs: *docs, AvgBytes: *size, ListRows: *listRows}
	rep.Thresholds.IndexBuildSec = 45
	rep.Thresholds.QueryP95Ms = 150
	rep.Thresholds.ListP95Ms = 50

	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-ftsperf-")
	if err != nil {
		fmt.Println("无法创建临时目录:", err)
		return 1
	}
	defer cleanup()

	ctx := context.Background()

	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开数据库", false, err.Error())
		return c.ExitCode()
	}
	defer db.Close()

	if err := spikeutil.ApplyMinimalSchema(ctx, db); err != nil {
		c.Check("建立最小模式", false, err.Error())
		return c.ExitCode()
	}

	// ---------- 生成语料并批量写入（导入路径：先关开关，分片提交） ----------
	corpus := generateCorpus(*docs, *size)

	if _, err := db.Exec(`UPDATE app_meta SET value='0' WHERE key='fts_enabled'`); err != nil {
		c.Check("关闭 FTS 触发器开关", false, err.Error())
		return c.ExitCode()
	}

	const batch = 200 // 8.1：导入每 200 篇提交一次
	t0 := time.Now()
	for start := 0; start < len(corpus); start += batch {
		end := start + batch
		if end > len(corpus) {
			end = len(corpus)
		}
		err := spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
			st, err := conn.PrepareContext(ctx, `INSERT INTO notes(uid,title,content,updated_at) VALUES(?,?,?,?)`)
			if err != nil {
				return err
			}
			defer st.Close()
			for i := start; i < end; i++ {
				if _, err := st.ExecContext(ctx, corpus[i].uid, corpus[i].title, corpus[i].content, corpus[i].updatedAt); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			c.Check("批量写入语料", false, err.Error())
			return c.ExitCode()
		}
	}
	insertSec := time.Since(t0).Seconds()
	fmt.Printf("        写入 %d 篇耗时 %.1fs（分片 %d 篇/批）\n", len(corpus), insertSec, batch)

	// ---------- 全量建索引（rebuild）计时 ----------
	t0 = time.Now()
	if _, err := db.Exec(`INSERT INTO notes_fts(notes_fts) VALUES('rebuild')`); err != nil {
		c.Check("FTS rebuild", false, err.Error())
		return c.ExitCode()
	}
	rep.IndexBuildSec = time.Since(t0).Seconds()
	fmt.Printf("        FTS 建索引耗时 %.1fs\n", rep.IndexBuildSec)

	if _, err := db.Exec(`UPDATE app_meta SET value='1' WHERE key='fts_enabled'`); err != nil {
		c.Check("恢复 FTS 触发器开关", false, err.Error())
		return c.ExitCode()
	}

	c.Check("5,000 篇全量 FTS 建索引 < 45 s（9.6）",
		rep.IndexBuildSec < rep.Thresholds.IndexBuildSec,
		fmt.Sprintf("实测 %.1fs，折算 1 万篇 %.1fs", rep.IndexBuildSec, rep.IndexBuildSec*2))

	// ---------- 20 组查询 P95 ----------
	qs := make([]string, 0, *queries)
	for i := 0; i < *queries; i++ {
		qs = append(qs, queryTerms[i%len(queryTerms)])
	}
	var samples []time.Duration
	for _, q := range qs {
		t0 = time.Now()
		// 5.4.3 的查询形态：ORDER BY score, n.id（n.id 是 LIMIT/OFFSET 必需的 tie-breaker）。
		// 用别名 score 而不是再写一次 bm25()，避免重复计算。
		rows, err := db.Query(`SELECT n.uid,
				snippet(notes_fts, 1, '<mark>', '</mark>', '…', 64) AS excerpt,
				bm25(notes_fts, 10.0, 1.0, 5.0)                    AS score
			FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
			WHERE notes_fts MATCH ? AND n.deleted_at IS NULL
			ORDER BY score, n.id LIMIT 50 OFFSET 0`, q)
		if err != nil {
			c.Check("查询 "+q, false, err.Error())
			break
		}
		var cnt int
		for rows.Next() {
			var uid, sn string
			var score float64
			if err := rows.Scan(&uid, &sn, &score); err != nil {
				c.Check("扫描结果", false, err.Error())
				break
			}
			cnt++
		}
		rows.Close()
		samples = append(samples, time.Since(t0))
	}
	rep.QueryP95Ms = spikeutil.P95(samples)
	fmt.Printf("        20 组查询 P95 = %.1f ms\n", rep.QueryP95Ms)
	c.Check("20 组查询 P95 < 150 ms（9.6）", rep.QueryP95Ms < rep.Thresholds.QueryP95Ms,
		fmt.Sprintf("实测 %.1f ms", rep.QueryP95Ms))

	// ---------- 1 万行列表面查询 P95 ----------
	listDB, closeListDB, err := openListDB(ctx, *listRows)
	if err != nil {
		c.Check("准备列表面测试库", false, err.Error())
		return c.ExitCode()
	}
	defer closeListDB()

	var listSamples []time.Duration
	for i := 0; i < 50; i++ {
		offset := i * 17 % 9000
		t0 = time.Now()
		rows, err := listDB.Query(`SELECT uid, title, updated_at FROM notes
			WHERE deleted_at IS NULL AND is_archived = 0
			ORDER BY updated_at DESC, id DESC LIMIT 50 OFFSET ?`, offset)
		if err != nil {
			c.Check("列表面查询", false, err.Error())
			break
		}
		var cnt int
		for rows.Next() {
			var uid, title, up string
			if err := rows.Scan(&uid, &title, &up); err != nil {
				c.Check("扫描列表行", false, err.Error())
				break
			}
			cnt++
		}
		rows.Close()
		listSamples = append(listSamples, time.Since(t0))
	}
	rep.ListP95Ms = spikeutil.P95(listSamples)
	fmt.Printf("        1 万行列表面查询 P95 = %.1f ms\n", rep.ListP95Ms)
	c.Check("1 万行列表面查询 P95 < 50 ms（9.6）", rep.ListP95Ms < rep.Thresholds.ListP95Ms,
		fmt.Sprintf("实测 %.1f ms", rep.ListP95Ms))

	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println("        report: " + string(out))

	return c.ExitCode()
}

// queryTerms 是 20 组人工查询词（中英混排，含 2 字与 ≥3 字 CJK 段）。
var queryTerms = []string{
	"笔记软件", "知识管理", "双向链接", "sqlite 全文索引", "go 并发",
	"markdown 渲染", "版本历史", "任务看板", "每日笔记", "数据备份",
	"导入导出", "中文分词", "关系图谱", "写作统计", "快捷键",
	"codemirror", "fts5 tokenizer", "乐观锁", "附件上传", "回收站",
}

type doc struct {
	uid       string
	title     string
	content   string
	updatedAt string
}

// zhChars 用于构造词汇表，使语料具备接近真实笔记的**词汇多样性**。
//
// 这一点直接决定基准是否有效：若只循环使用 20 个固定词，任一查询的选择性都接近
// 100%（5,000 篇全部命中），FTS5 要对全部候选行算 bm25 再排序，测得的是"最坏情况"
// 而非真实分布，会误判驱动不达标。
const zhChars = "的一是不了在人有我他这个们中来上大为和国地到以说时要就出会可也你对生能而子那得于着下自之年过发后作里用道行所然家种事成方多经么去法学如都同现当没动面起看定天分还进好小部其些主样理心她本前开但因只从想实日军者意无力它与长把机十民第公此已工使情明性知全三又关点正业外将两高间由问很最重并物手应战向头文体政美相见被利什二等产或新己制身果加西斯月话合回特代内信表化老给世位次度门任常先海通教儿原东声提立及比员解水名真论处走义各入几口认条平系气题活尔更别打女变四神总何电数安少报才结反受目太再部接每场"

// enWords 英文词表。
var enWords = []string{
	"sqlite", "golang", "markdown", "tokenizer", "codemirror", "mermaid", "index",
	"concurrent", "snapshot", "archive", "notes", "editor", "render", "pipeline",
	"schema", "transaction", "checkpoint", "cursor", "pagination", "attachment",
	"template", "graph", "backlink", "outline", "kanban", "calendar", "backup",
	"restore", "migration", "preference", "keybinding", "gesture", "viewport",
}

// buildVocab 构造一份固定词汇表（中英混排），规模足以让查询具有真实选择性。
func buildVocab(rng *rand.Rand, zhCount int) []string {
	vocab := make([]string, 0, zhCount+len(enWords))
	seen := make(map[string]bool, zhCount)
	runes := []rune(zhChars)
	for len(vocab) < zhCount {
		n := 2 + rng.Intn(2) // 2~3 字词
		var w strings.Builder
		for k := 0; k < n; k++ {
			w.WriteRune(runes[rng.Intn(len(runes))])
		}
		if !seen[w.String()] {
			seen[w.String()] = true
			vocab = append(vocab, w.String())
		}
	}
	vocab = append(vocab, enWords...)
	return vocab
}

// generateCorpus 用固定种子生成中英混排语料，保证多次运行结果可复现。
func generateCorpus(n, size int) []doc {
	rng := rand.New(rand.NewSource(20261008))
	vocab := buildVocab(rng, 4000)

	out := make([]doc, 0, n)
	for i := 0; i < n; i++ {
		var b strings.Builder
		for b.Len() < size {
			b.WriteString(vocab[rng.Intn(len(vocab))])
			b.WriteString(" ")
			if rng.Intn(24) == 0 {
				b.WriteString("\n\n## 小节标题\n\n")
			}
		}
		day := 1 + i%28
		month := 1 + i%12
		out = append(out, doc{
			uid:       fmt.Sprintf("uid-%06d", i),
			title:     fmt.Sprintf("第 %d 篇 %s", i, vocab[rng.Intn(len(vocab))]),
			content:   b.String(),
			updatedAt: fmt.Sprintf("2026-%02d-%02dT08:00:00Z", month, day),
		})
	}
	// 保证 20 组查询词在语料中真实存在（否则测的是"空结果"的耗时，没有意义）
	for i, q := range queryTerms {
		idx := i * (n / len(queryTerms))
		if idx >= n {
			break
		}
		out[idx].title = q
		out[idx].content = q + " " + out[idx].content
	}
	return out
}

// openListDB 建一个 1 万行的小正文库，专测列表面查询（不建 FTS，避免与上面混淆）。
// 返回的 closeFn 同时关闭连接池并删除临时目录，调用方必须 defer。
func openListDB(ctx context.Context, rows int) (*sql.DB, func(), error) {
	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-list-")
	if err != nil {
		return nil, nil, err
	}
	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	closeFn := func() { db.Close(); cleanup() }

	if err := spikeutil.ApplyMinimalSchema(ctx, db); err != nil {
		closeFn()
		return nil, nil, err
	}
	// 列表测试与 FTS 无关：关掉触发器开关，避免逐行维护索引污染计时。
	if _, err := db.Exec(`UPDATE app_meta SET value='0' WHERE key='fts_enabled'`); err != nil {
		closeFn()
		return nil, nil, err
	}
	const batch = 200
	for start := 0; start < rows; start += batch {
		end := start + batch
		if end > rows {
			end = rows
		}
		err := spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
			st, err := conn.PrepareContext(ctx, `INSERT INTO notes(uid,title,content,updated_at) VALUES(?,?,?,?)`)
			if err != nil {
				return err
			}
			defer st.Close()
			for i := start; i < end; i++ {
				up := fmt.Sprintf("2026-%02d-%02dT08:00:00Z", 1+i%12, 1+i%28)
				if _, err := st.ExecContext(ctx, fmt.Sprintf("uid-%06d", i),
					fmt.Sprintf("列表 %d", i), strings.Repeat("y", 200), up); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			closeFn()
			return nil, nil, err
		}
	}
	return db, closeFn, nil
}
