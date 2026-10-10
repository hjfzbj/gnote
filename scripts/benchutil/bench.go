// Package benchutil 是 scripts/bench/ 的共用件：语料生成、P95 统计、召回用例与查询词。
//
// 与 M0 烟囱 scripts/spikes/ 的关系：
//   - 20 组召回用例与 20 组查询词**内容取自 M0 烟囱**（cjk-recall / fts-perf），
//     保证 M1.3 的基准数字与 M0 结论可比；
//   - 但烟囱是"一次性、须能原样重跑"的（15.3 / 2.4），因此这里**复制一份**而不 import，
//     每个脚本各持一份。改动 20 组用例时**必须同步三处**：
//     scripts/spikes/cjk-recall、scripts/verify/m12、scripts/benchutil。
//
// 与 scripts/verify/ 一样，本包**不在** .golangci.yml 的 errcheck 豁免名单里，
// 因此所有可忽略的返回值都必须显式写 `_, _ =`。
package benchutil

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"
)

// MinDocs 是语料篇数的下限（9.6 基准用）。
//
// seedTargets 需要为 20 组查询词 + 20 组召回目标各占一篇**互不重复**的文档。
// 取 100 而非刚好的 40，是留出余量 —— 40 篇时召回目标会挤掉查询词的注入位，
// 且语料太小本身也让索引基准失去意义。
const MinDocs = 100

// RecallCase 是一组人工标注：查询串 + 目标文档 + 该组在验证什么。
type RecallCase struct {
	Query   string
	Title   string
	Content string
	Note    string
}

// RecallCases 是 5.4.4 验收用的 20 组人工标注（阈值：目标文档进前 20 的比例 ≥ 90%）。
//
// 覆盖 5.4.4 第 2/3/4 条与中英混排、逆序、空格分隔等漏检形态。
// 内容与 scripts/verify/m12 及 M0 烟囱 cjk-recall 一致。
var RecallCases = []RecallCase{
	{Query: "笔记软件", Title: "本地优先的笔记软件", Content: "我尝试过多款笔记软件，最终选定了这一款，主要看中它可以离线使用。", Note: "连续出现（AND 也能命中）"},
	{Query: "笔记软件", Title: "工具清单", Content: "我的笔记 软件 收藏夹里躺着十几个应用，删掉的大多是联网才能用的。", Note: "空格分隔：无“记软”，AND 必漏检"},
	{Query: "笔记软件", Title: "工具清单", Content: "把软件笔记的方式改成卡片盒之后，回头翻看的时间反而变多了。", Note: "词序不同：无“记软”，AND 必漏检"},
	{Query: "笔记软件", Title: "选型记录", Content: "这款笔记 software 支持本地存储，导出格式是纯文本。", Note: "中英混排：边界 bigram 断裂"},
	{Query: "全文搜索", Title: "全文搜索的实现", Content: "全文搜索基于 FTS5 与自定义分词器，索引由触发器维护。", Note: "连续出现"},
	{Query: "数据备份", Title: "备份策略", Content: "数据 备份 每周一次，保留四份，迁移前必定先跑一次校验。", Note: "空格分隔"},
	{Query: "版本历史", Title: "历史功能", Content: "历史版本对比依赖文本差异库，压缩后存储可以省下不少空间。", Note: "词序不同"},
	{Query: "双向链接", Title: "链接设计", Content: "双向 链接 构成知识图谱，悬空链接在创建时先占位再回填。", Note: "空格分隔"},
	{Query: "标签管理", Title: "管理方案", Content: "管理 标签 的方案仍在讨论，倾向于一律放在笔记头部。", Note: "空格分隔"},
	{Query: "每日笔记", Title: "模板", Content: "每日 笔记 模板自动生成，文件名按日期排列，不额外建文件夹。", Note: "空格分隔"},
	{Query: "快捷键", Title: "键盘", Content: "快捷键位可以自定义，冲突时后定义的覆盖先定义的。", Note: "连续出现（3 字 → 2 个 bigram）"},
	{Query: "附件上传", Title: "上传", Content: "上传 附件 到服务器之前先做魔数校验，不信任扩展名。", Note: "空格分隔"},
	{Query: "导出 markdown", Title: "导出", Content: "导出 markdown 文件时内部链接会被重写，附件一并打包。", Note: "中英混排 + CJK 段与 ASCII 段 AND"},
	{Query: "回收站", Title: "回收站", Content: "回收站里恢复已删除的笔记会连带恢复它的附件与版本历史。", Note: "连续出现"},
	{Query: "编辑器", Title: "编辑器", Content: "编辑器的光标位置在重载之后需要恢复，草稿存在浏览器本地。", Note: "连续出现"},
	{Query: "深色模式", Title: "主题", Content: "深色 模式 下对比度需要重新调，代码块的配色尤其明显。", Note: "空格分隔"},
	{Query: "搜", Title: "搜", Content: "这是一个 搜 索用例，搜 索入口在右上角，搜 索结果按相关度排序。", Note: "CJK 段长度 = 1（5.4.4 第 2 条）"},
	{Query: "图谱", Title: "图谱", Content: "图谱按中心化子图展开，默认只显示两跳以内的邻居节点。", Note: "CJK 段长度 = 2（5.4.4 第 3 条）"},
	{Query: "冲突解决", Title: "并发", Content: "解决 编辑 冲突 时让用户自己选择保留哪一边，不自动合并。", Note: "词序不同"},
	{Query: "性能优化", Title: "性能", Content: "性能 优化 主要靠索引与批量写入，单条插入的开销并不明显。", Note: "空格分隔"},
}

// QueryTerms 是 20 组人工查询词（中英混排，含 2 字与 ≥3 字 CJK 段）。
//
// 取自 M0 的 fts-perf 烟囱，用于查询 P95 与召回的选择性。
var QueryTerms = []string{
	"笔记软件",
	"知识管理",
	"双向链接",
	"sqlite 全文索引",
	"go 并发",
	"markdown 渲染",
	"版本历史",
	"任务看板",
	"每日笔记",
	"数据备份",
	"导入导出",
	"中文分词",
	"关系图谱",
	"写作统计",
	"快捷键",
	"codemirror",
	"fts5 tokenizer",
	"乐观锁",
	"附件上传",
	"回收站",
}

// Doc 是一篇语料。
type Doc struct {
	UID       string
	Title     string
	Content   string
	UpdatedAt string
}

// zhChars 用于构造词汇表，使语料具备接近真实笔记的**词汇多样性**。
//
// 这一点直接决定基准是否有效：若只循环使用 20 个固定词，任一查询的选择性都接近
// 100%（全部命中），FTS5 要对全部候选行算 bm25 再排序，测得的是"最坏情况"
// 而非真实分布，会误判驱动不达标。
const zhChars = "的一是不了在人有我他这个们中来上大为和国地到以说时要就出会可也你对生能而子那得于着下自之年过发后作里用道行所然家种事成方多经么去法学如都同现当没动面起看定天分还进好小部其些主样理心她本前开但因只从想实日军者意无力它与长把机十民第公此已工使情明性知全三又关点正业外将两高间由问很最重并物手应战向头文体政美相见被利什二等产或新己制身果加西斯月话合回特代内信表化老给世位次度门任常先海通教儿原东声提立及比员解水名真论处走义各入几口认条平系气题活尔更别打女变四神总何电数安少报才结反受目太再部接每场"

// enWords 英文词表。
var enWords = []string{
	"sqlite",
	"golang",
	"markdown",
	"tokenizer",
	"codemirror",
	"mermaid",
	"index",
	"concurrent",
	"snapshot",
	"archive",
	"notes",
	"editor",
	"render",
	"pipeline",
	"schema",
	"transaction",
	"checkpoint",
	"cursor",
	"pagination",
	"attachment",
	"template",
	"graph",
	"backlink",
	"outline",
	"kanban",
	"calendar",
	"backup",
	"restore",
	"migration",
	"preference",
	"keybinding",
	"gesture",
	"viewport",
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
			_, _ = w.WriteRune(runes[rng.Intn(len(runes))])
		}
		if !seen[w.String()] {
			seen[w.String()] = true
			vocab = append(vocab, w.String())
		}
	}
	vocab = append(vocab, enWords...)
	return vocab
}

// GenerateCorpus 用固定种子生成中英混排语料，保证多次运行结果可复现（9.6 C：可重复执行）。
//
// 同时把 20 组查询词与 20 组召回目标**注入**语料：否则查的是"空结果"的耗时，
// 召回率也永远是 0，基准没有意义。
func GenerateCorpus(n, size int, seed int64) []Doc {
	rng := rand.New(rand.NewSource(seed))
	vocab := buildVocab(rng, 4000)

	out := make([]Doc, 0, n)
	for i := 0; i < n; i++ {
		var b strings.Builder
		for b.Len() < size {
			_, _ = b.WriteString(vocab[rng.Intn(len(vocab))])
			_, _ = b.WriteString(" ")
			if rng.Intn(24) == 0 {
				_, _ = b.WriteString("\n\n## 小节标题\n\n")
			}
		}
		day := 1 + i%28
		month := 1 + i%12
		out = append(out, Doc{
			UID:       fmt.Sprintf("uid-%06d", i),
			Title:     fmt.Sprintf("第 %d 篇 %s", i, vocab[rng.Intn(len(vocab))]),
			Content:   b.String(),
			UpdatedAt: fmt.Sprintf("2026-%02d-%02dT08:00:00Z", month, day),
		})
	}
	seedTargets(out, n)
	return out
}

// seedTargets 注入查询词与召回目标，且保证两者**不占用同一篇**（否则互相覆盖）。
func seedTargets(docs []Doc, n int) {
	used := make(map[int]bool, 64)
	pick := func(base, k int) int {
		for t := 0; t < n; t++ {
			idx := base*k + t
			if idx >= n {
				idx = t
			}
			if !used[idx] {
				used[idx] = true
				return idx
			}
		}
		return -1
	}
	for i, q := range QueryTerms {
		if idx := pick(n/len(QueryTerms), i); idx >= 0 {
			docs[idx].Title = q
			docs[idx].Content = q + " " + docs[idx].Content
		}
	}
	for i, c := range RecallCases {
		if idx := pick(n/len(RecallCases), i); idx >= 0 {
			docs[idx].UID = fmt.Sprintf("recall-%02d", i)
			docs[idx].Title = c.Title
			docs[idx].Content = c.Content
		}
	}
}

// P95 取 95 分位（毫秒）。
//
// 与 M0 烟囱 spikeutil.P95 同一算法，保证数字可比：
// 升序排序后取 idx=(n-1)*95/100。
func P95(samples []time.Duration) float64 {
	if len(samples) == 0 {
		return 0
	}
	s := make([]time.Duration, len(samples))
	copy(s, samples)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	idx := (len(s)-1)*95/100 + 0
	return float64(s[idx]) / float64(time.Millisecond)
}

// Verdict 把布尔判定转成统一的中文标记，避免各处自己拼字符串。
func Verdict(ok bool) string {
	if ok {
		return "OK"
	}
	return "不符合期望"
}
