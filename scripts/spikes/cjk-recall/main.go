// Command cjk-recall —— 2.5 赌注「中文短语检索召回（5.4.4）」的烟囱测试。
//
// 判据（5.4.4 验收，M0 基准）：人工标注 20 组中文短语查询，
// **目标文档须进入前 20 条结果的比例 ≥ 90%**；不达标则调整 5.4.4 的 OR/AND 阈值。
//
// 为什么这一项必须单独测：5.4.1 只定义了**索引侧**分词，查询串会被同一个
// tokenizer 切分，相邻 token 默认 AND。只做索引侧而不做查询侧策略，
// 搜索会"看起来能用、一搜就漏"——而漏检在功能测试里几乎发现不了。
//
// 语料刻意做成"干扰文档只零散命中单个 bigram、目标文档命中完整组合"的形态，
// 以便把 5.4.4 表格里四种漏检情形（连续 / 空格分隔 / 逆序 / 中英混排）
// 隔离成可判定的用例。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"strings"

	"notes/scripts/spikes/spikeutil"
)

// 召回率阈值：20 组中至少 18 组（90%）的目标文档进入前 20。
const (
	recallThreshold = 0.90
	topN            = 20
	noiseDocs       = 280
)

// recallCase 是一组人工标注：查询串 + 目标文档 + 该组在验证什么。
type recallCase struct {
	query   string
	title   string
	content string
	note    string
}

// cases 覆盖 5.4.4 第 2 / 3 / 4 条与中英混排、逆序、空格分隔等漏检形态。
var cases = []recallCase{
	{query: "笔记软件", title: "本地优先的笔记软件", content: "我尝试过多款笔记软件，最终选定了这一款，主要看中它可以离线使用。", note: "连续出现（AND 也能命中）"},
	{query: "笔记软件", title: "工具清单", content: "我的笔记 软件 收藏夹里躺着十几个应用，删掉的大多是联网才能用的。", note: "空格分隔：无“记软”，AND 必漏检"},
	{query: "笔记软件", title: "工具清单", content: "把软件笔记的方式改成卡片盒之后，回头翻看的时间反而变多了。", note: "词序不同：无“记软”，AND 必漏检"},
	{query: "笔记软件", title: "选型记录", content: "这款笔记 software 支持本地存储，导出格式是纯文本。", note: "中英混排：边界 bigram 断裂"},
	{query: "全文搜索", title: "全文搜索的实现", content: "全文搜索基于 FTS5 与自定义分词器，索引由触发器维护。", note: "连续出现"},
	{query: "数据备份", title: "备份策略", content: "数据 备份 每周一次，保留四份，迁移前必定先跑一次校验。", note: "空格分隔"},
	{query: "版本历史", title: "历史功能", content: "历史版本对比依赖文本差异库，压缩后存储可以省下不少空间。", note: "词序不同"},
	{query: "双向链接", title: "链接设计", content: "双向 链接 构成知识图谱，悬空链接在创建时先占位再回填。", note: "空格分隔"},
	{query: "标签管理", title: "管理方案", content: "管理 标签 的方案仍在讨论，倾向于一律放在笔记头部。", note: "空格分隔"},
	{query: "每日笔记", title: "模板", content: "每日 笔记 模板自动生成，文件名按日期排列，不额外建文件夹。", note: "空格分隔"},
	{query: "快捷键", title: "键盘", content: "快捷键位可以自定义，冲突时后定义的覆盖先定义的。", note: "连续出现（3 字 → 2 个 bigram）"},
	{query: "附件上传", title: "上传", content: "上传 附件 到服务器之前先做魔数校验，不信任扩展名。", note: "空格分隔"},
	{query: "导出 markdown", title: "导出", content: "导出 markdown 文件时内部链接会被重写，附件一并打包。", note: "中英混排 + CJK 段与 ASCII 段 AND"},
	{query: "回收站", title: "回收站", content: "回收站里恢复已删除的笔记会连带恢复它的附件与版本历史。", note: "连续出现"},
	{query: "编辑器", title: "编辑器", content: "编辑器的光标位置在重载之后需要恢复，草稿存在浏览器本地。", note: "连续出现"},
	{query: "深色模式", title: "主题", content: "深色 模式 下对比度需要重新调，代码块的配色尤其明显。", note: "空格分隔"},
	{query: "搜", title: "搜", content: "这是一个 搜 索用例，搜 索入口在右上角，搜 索结果按相关度排序。", note: "CJK 段长度 = 1（5.4.4 第 2 条）"},
	{query: "图谱", title: "图谱", content: "图谱按中心化子图展开，默认只显示两跳以内的邻居节点。", note: "CJK 段长度 = 2（5.4.4 第 3 条）"},
	{query: "冲突解决", title: "并发", content: "解决 编辑 冲突 时让用户自己选择保留哪一边，不自动合并。", note: "词序不同"},
	{query: "性能优化", title: "性能", content: "性能 优化 主要靠索引与批量写入，单条插入的开销并不明显。", note: "空格分隔"},
}

// 干扰词表。技术词会以较低概率混入干扰文档，制造真实竞争；
// 但随机组合几乎产生不出目标查询所需的完整 bigram 组合。
var commonWords = []string{
	"今天", "天气", "出门", "散步", "公园", "花开", "茂盛", "树叶", "落下", "秋天",
	"早晨", "咖啡", "面包", "早餐", "午餐", "晚餐", "超市", "购物", "洗衣", "打扫",
	"房间", "窗户", "阳光", "窗帘", "书桌", "椅子", "台灯", "地毯", "墙壁", "厨房",
	"冰箱", "餐具", "烹饪", "食谱", "调料", "蔬菜", "水果", "牛奶", "鸡蛋", "米饭",
	"面条", "味道", "香气", "朋友", "聚会", "聊天", "电话", "消息", "问候", "关心",
	"家人", "孩子", "学校", "老师", "作业", "考试", "成绩", "复习", "图书馆", "借阅",
	"小说", "散文", "诗歌", "作者", "章节", "情节", "人物", "结局", "音乐", "歌曲",
	"旋律", "节奏", "乐器", "钢琴", "吉他", "演唱会", "电影", "镜头", "画面", "色彩",
	"光影", "演员", "剧本", "导演", "剪辑", "旅行", "行李", "车站", "机票", "酒店",
	"景点", "门票", "地图", "方向", "风景", "照片", "相机", "快门", "记忆", "回忆",
	"时光", "岁月", "青春", "梦想", "希望", "努力", "坚持", "耐心", "勇气", "选择",
	"决定", "机会", "挑战", "困难", "方法", "经验", "教训", "成长", "变化", "开始",
	"过程", "结果", "整理", "归档", "清单", "计划", "安排", "会议", "记录", "摘要",
}

var techWords = []string{
	"数据", "备份", "恢复", "版本", "历史", "链接", "双向", "标签", "管理", "模板",
	"每日", "快捷", "键位", "附件", "上传", "导出", "删除", "编辑", "光标", "深色",
	"模式", "主题", "冲突", "性能", "优化", "索引", "变量", "服务器", "客户端", "接口",
	"缓存", "队列", "日志", "配置", "字段", "校验", "签名", "过期", "重试", "超时",
}

func main() {
	ctx := context.Background()
	dbPath, cleanup, err := spikeutil.TempDB("cjk-recall-")
	if err != nil {
		fmt.Printf("建临时库失败: %v\n", err)
		panic(err)
	}
	defer cleanup()

	d, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		fmt.Printf("打开数据库失败: %v\n", err)
		panic(err)
	}
	defer d.Close()

	if err := spikeutil.ApplyMinimalSchema(ctx, d); err != nil {
		fmt.Printf("建表失败: %v\n", err)
		panic(err)
	}

	rng := rand.New(rand.NewSource(20261009))

	// 目标文档先插入，拿到的 rowid 就是后续断言用的 id。
	targetIDs := make([]int64, len(cases))
	if err := spikeutil.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		for i, c := range cases {
			res, err := conn.ExecContext(ctx,
				`INSERT INTO notes (uid, title, content, aliases) VALUES (?, ?, ?, '')`,
				fmt.Sprintf("target-%02d", i), c.title, c.content)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			targetIDs[i] = id
		}
		for i := 0; i < noiseDocs; i++ {
			title := "随笔 " + fmt.Sprint(i)
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO notes (uid, title, content, aliases) VALUES (?, ?, ?, '')`,
				fmt.Sprintf("noise-%04d", i), title, noiseDoc(rng)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		fmt.Printf("写入语料失败: %v\n", err)
		panic(err)
	}
	fmt.Printf("语料：%d 篇目标文档 + %d 篇干扰文档\n", len(cases), noiseDocs)

	ck := spikeutil.NewChecker("2.5/中文短语检索召回（5.4.4）")

	hit := 0
	for i, c := range cases {
		expr := spikeutil.BuildMatchExpr(c.query)
		ids, err := searchTop(ctx, d, expr, topN)
		if err != nil {
			ck.Check(fmt.Sprintf("第 %d 组 %q（%s）", i+1, c.query, c.note), false, "查询失败: "+err.Error()+" expr="+expr)
			continue
		}
		rank := -1
		for pos, id := range ids {
			if id == targetIDs[i] {
				rank = pos + 1
				break
			}
		}
		if rank > 0 {
			hit++
			ck.Check(fmt.Sprintf("第 %2d 组 %q 目标文档进前 %d（第 %d 名）", i+1, c.query, topN, rank), true,
				fmt.Sprintf("%s | MATCH %s", c.note, expr))
		} else {
			ck.Check(fmt.Sprintf("第 %2d 组 %q 目标文档进前 %d", i+1, c.query, topN), false,
				fmt.Sprintf("%s | MATCH %s | 前 %d 名无目标文档（目标 id=%d）", c.note, expr, len(ids), targetIDs[i]))
		}
	}

	rate := float64(hit) / float64(len(cases))
	fmt.Printf("\n召回：%d / %d = %.0f%%（阈值 %.0f%%）\n", hit, len(cases), rate*100, recallThreshold*100)
	ck.Check(fmt.Sprintf("召回率 ≥ %.0f%%", recallThreshold*100), rate >= recallThreshold,
		fmt.Sprintf("实际 %.0f%%（%d/%d）", rate*100, hit, len(cases)))

	// ---- 5.4.4 第 7 条：双引号短语查询（观察项，不计入上面的 20 组）----
	//
	// 5.4.1 的逐字 bigram 天然重叠，而 FTS5 要求重叠 token 带 TOKEN_COLOCATED
	// （否则静默丢弃除最后两个以外的全部 token）。带上 COLOCATED 后同段 CJK bigram
	// **共享同一个 position**，于是 FTS5 原生短语查询不再表达“相邻同序”。
	// 即 5.4.1 与 5.4.4 第 7 条存在冲突，此处实测其真实行为。
	//
	// 用**逆序短语**做对照才能判定语义：`"软件笔记"` 在只含 `笔记软件` 的文档上：
	//   - 若短语查询真的表达“相邻同序” → 不应命中；
	//   - 若命中 → 说明 COLOCATED 让短语退化成了 AND（只要求 token 都出现，不管顺序）。
	fmt.Println()
	r1 := probePhrase(ctx, d, `"笔记软件"`, targetIDs[0], "正序短语（文档含“笔记软件”）")
	r2 := probePhrase(ctx, d, `"软件笔记"`, targetIDs[0], "逆序短语（文档只含“笔记软件”）")
	if r1 > 0 && r2 > 0 {
		fmt.Println("\n  → 结论：两者都命中，说明 CJK 上的 FTS5 原生短语查询**退化为 AND**，")
		fmt.Println("    不表达“相邻同序”。因果链是：")
		fmt.Println("      5.4.1 逐字 bigram → token 区间天然重叠")
		fmt.Println("      → FTS5 要求重叠 token 带 TOKEN_COLOCATED（否则静默丢弃，M0 已证实）")
		fmt.Println("      → 同段 bigram 共享同一 position")
		fmt.Println("      → 短语查询失去“相邻同序”语义")
		fmt.Println("    故 5.4.4 第 7 条按此修正：**已修正**（M0 烟囱跑完后已回填方案书并落地生产代码）")
		fmt.Println("    —— 引号短语在 Go 侧按相邻 bigram 展开为 AND 组合，而不是交给 FTS5 原生短语查询")
		fmt.Println("    （转义仍照做）。**生产实现见 internal/services/searchService.go 的 BuildMatchExpr**；")
		fmt.Println("    本烟囱里的 spikeutil.BuildMatchExpr 是修正前的旧写法，**刻意保留**以便")
		fmt.Println("    将来升级 SQLite 驱动时原样重跑（15.3 / 2.4），严禁复制到生产代码。")
	}

	ck.Done()
}

// probePhrase 返回目标文档的排名（1 起，未命中为 -1）。
func probePhrase(ctx context.Context, d *sql.DB, expr string, targetID int64, label string) int {
	ids, err := searchTop(ctx, d, expr, topN)
	fmt.Printf("[观察] %s  %s → ", label, expr)
	if err != nil {
		fmt.Printf("报错 %v\n", err)
		return -1
	}
	rank := -1
	for pos, id := range ids {
		if id == targetID {
			rank = pos + 1
			break
		}
	}
	if rank > 0 {
		fmt.Printf("命中第 %d 名\n", rank)
		return rank
	}
	fmt.Printf("未命中（返回 %d 条）\n", len(ids))
	return -1
}

// searchTop 按 bm25 排序返回前 n 条 rowid（bm25 越小越相关，故升序）。
func searchTop(ctx context.Context, d *sql.DB, expr string, n int) ([]int64, error) {
	if expr == "" {
		return nil, fmt.Errorf("空 MATCH 表达式")
	}
	rows, err := d.QueryContext(ctx, `
		SELECT n.id
		FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
		WHERE notes_fts MATCH ?
		ORDER BY bm25(notes_fts, 10.0, 1.0, 5.0)
		LIMIT ?`, expr, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// noiseDoc 生成一篇干扰文档：以通用词为主，少量混入技术词制造竞争。
func noiseDoc(rng *rand.Rand) string {
	var sb strings.Builder
	size := 120 + rng.Intn(80)
	for i := 0; i < size; i++ {
		var w string
		if rng.Intn(100) < 15 {
			w = techWords[rng.Intn(len(techWords))]
		} else {
			w = commonWords[rng.Intn(len(commonWords))]
		}
		sb.WriteString(w)
		// 少数字间加空格，模拟真实写作里的中英/标点混排
		if rng.Intn(5) == 0 {
			sb.WriteString(" ")
		} else if rng.Intn(12) == 0 {
			sb.WriteString("，")
		} else if rng.Intn(20) == 0 {
			sb.WriteString("。")
		}
	}
	return sb.String()
}
