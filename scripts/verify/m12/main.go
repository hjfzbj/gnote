// Command m12 —— M1.2 全文检索（5.4.4 查询端 + 5.4.5 索引开关）的黑盒验证。
//
// 用法（Windows PowerShell 与 Linux bash 完全相同）：
//
//	go run ./scripts/verify/m12
//
// 验证四组内容，逐条对应方案书：
//
//	A. 5.4.4 验收：人工标注 20 组中文短语查询，目标文档进前 20 条的比例 ≥ 90%
//	   —— 且用的是**生产实现** internal/services/searchService.go 的 BuildMatchExpr
//	   （不是 scripts/spikes 里那份 M0 烟囱的旧实现）。
//	B. 5.4.4 第 0 条：孤立引号被丢弃、FTS5 保留字符被转义 —— 查询不得报语法错误。
//	C. 5.4.4 第 7 条【M0 实测修正】：引号短语必须在 Go 侧展开为相邻 bigram 的 AND。
//	   判据是**逆序对照**：`"笔记软件"` 必须命中"笔记软件"文档、且**不得**命中
//	   "软件笔记"文档。若两者都命中，说明又退回了 FTS5 原生短语查询（旧写的 bug）。
//	D. 5.4.5：fts_enabled 开关能暂停逐行同步、rebuild 能补上、开关必须恢复。
//	E. 【审查修正 M1.2-F3】WithFTSOff：导入流程的"关→插入→rebuild→自动恢复"四步，
//	   且 fn 返回错误时也必须恢复（5.4.5 第 4 步的固有风险）。
//
// 本程序是黑盒的：只调用 internal/db 与 internal/services 的导出入口。
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"os"
	"strings"

	"notes/internal/db"
	"notes/internal/services"
)

// 5.4.4 的验收阈值：目标文档进前 20 条的比例 ≥ 90%。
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

// cases 与 M0 烟囱 `scripts/spikes/cjk-recall` 的 20 组完全一致
// （覆盖 5.4.4 第 2/3/4 条与中英混排、逆序、空格分隔等漏检形态）。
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
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	dir := "tmp/m12data"

	if err := os.RemoveAll(dir); err != nil {
		return err
	}

	st, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	failed := 0
	failed += partA(ctx, st)
	failed += partC(ctx, st)
	failed += partB(ctx, st)
	failed += partD(ctx, st)
	failed += partE(ctx, st)

	fmt.Println()
	if failed > 0 {
		return fmt.Errorf("M1.2 未通过：%d 项不符合期望（详见上方 ✗ 行）", failed)
	}
	fmt.Println("结论：M1.2 通过 —— 20 组召回达标、引号短语收紧正确、转义无语法错误、FTS 开关与 rebuild 正确、WithFTSOff 安全")
	fmt.Println("（验证数据留在 " + dir + "，可整目录删除）")
	return nil
}

// ── A. 5.4.4 召回率验收（用生产实现）──────────────────────────────────

func partA(ctx context.Context, st *db.Store) int {
	fmt.Println("=== A. 5.4.4 中文短语召回（生产 BuildMatchExpr，20 组 / 阈值 90%）===")

	rng := rand.New(rand.NewSource(20261009))
	if err := insertCorpus(ctx, st, rng); err != nil {
		fmt.Println("  ✗ 写语料失败:", err)
		return 1
	}
	fmt.Printf("  语料：%d 篇目标文档 + %d 篇干扰文档\n", len(cases), noiseDocs)

	hit := 0
	failed := 0
	for i, c := range cases {
		uid := fmt.Sprintf("target-%02d", i)
		expr := services.BuildMatchExpr(c.query)
		uids, err := searchTop(ctx, st, expr, topN)
		if err != nil {
			fmt.Printf("  ✗ 第 %2d 组 %q 查询失败: %v（expr=%s）\n", i+1, c.query, err, expr)
			failed++
			continue
		}
		rank := -1
		for pos, u := range uids {
			if u == uid {
				rank = pos + 1
				break
			}
		}
		if rank > 0 {
			hit++
		} else {
			fmt.Printf("  ✗ 第 %2d 组 %q 未进前 %d（%s | expr=%s）\n", i+1, c.query, topN, c.note, expr)
			failed++
		}
	}
	rate := float64(hit) / float64(len(cases))
	fmt.Printf("  召回：%d / %d = %.0f%%（阈值 %.0f%%）  %s\n",
		hit, len(cases), rate*100, recallThreshold*100, verdict(rate >= recallThreshold))
	if rate < recallThreshold {
		failed++
	}
	return failed
}

// ── C. 5.4.4 第 7 条：引号短语必须收紧（逆序对照）─────────────────────

func partC(ctx context.Context, st *db.Store) int {
	fmt.Println()
	fmt.Println("=== C. 5.4.4 第 7 条【M0 修正】引号短语按相邻 bigram 展开为 AND ===")

	// 两篇对照文档：正序 vs 逆序。
	docs := []struct{ uid, content string }{
		{"m12-order-a", "这是关于笔记软件的说明，笔记软件支持本地存储与离线编辑。"},
		{"m12-order-b", "把软件笔记的方式改成卡片盒之后，回头翻看的时间反而变多了。"},
	}
	for _, d := range docs {
		if err := insertNote(ctx, st, d.uid, d.uid, d.content); err != nil {
			fmt.Println("  ✗ 写对照文档失败:", err)
			return 1
		}
	}

	failed := 0
	quoted := services.BuildMatchExpr(`"笔记软件"`)
	fmt.Println("  引号查询 \"笔记软件\" →", quoted)

	// 正序文档必须命中。
	n, err := countMatchUID(ctx, st, quoted, "m12-order-a")
	if err != nil || n != 1 {
		fmt.Printf("  ✗ 正序文档未被命中（count=%d, err=%v）\n", n, err)
		failed++
	} else {
		fmt.Println("  正序文档「笔记软件」命中            OK")
	}

	// 逆序文档必须**不**命中 —— 这是修正的核心判据。
	n, err = countMatchUID(ctx, st, quoted, "m12-order-b")
	if err != nil {
		fmt.Printf("  ✗ 逆序文档查询报错: %v\n", err)
		failed++
	} else if n != 0 {
		fmt.Printf("  ✗ 逆序文档「软件笔记」被命中（count=%d）—— 说明又退回了 FTS5 原生短语查询\n", n)
		failed++
	} else {
		fmt.Println("  逆序文档「软件笔记」未命中          OK（短语语义已收紧）")
	}

	// 不加引号时必须两篇都命中（召回不受影响），否则说明修正矫枉过正。
	plain := services.BuildMatchExpr(`笔记软件`)
	fmt.Println("  无引号查询 笔记软件 →", plain)
	for _, uid := range []string{"m12-order-a", "m12-order-b"} {
		n, err := countMatchUID(ctx, st, plain, uid)
		if err != nil || n != 1 {
			fmt.Printf("  ✗ 无引号查询未命中 %s（count=%d, err=%v）\n", uid, n, err)
			failed++
		} else {
			fmt.Printf("  无引号查询命中 %s        OK（召回未受损）\n", uid)
		}
	}
	return failed
}

// ── B. 5.4.4 第 0 条：孤立引号与保留字符不得产生语法错误 ──────────────

func partB(ctx context.Context, st *db.Store) int {
	fmt.Println()
	fmt.Println("=== B. 5.4.4 第 0 条：孤立引号丢弃 + 保留字符转义（不得报语法错误）===")

	failed := 0

	// 空查询与纯引号：应得到空表达式，由调用方判定，而不是拼出非法 MATCH。
	for _, q := range []string{"", `"`, `""`, `" "`} {
		if got := services.BuildMatchExpr(q); got != "" {
			fmt.Printf("  ✗ 输入 %q 应得到空表达式，实际 %q\n", q, got)
			failed++
		} else {
			fmt.Printf("  输入 %-6q → 空表达式（调用方按空结果处理）  OK\n", q)
		}
	}

	// 这些输入若不做转义/丢弃，FTS5 会当成运算符并报语法错误。
	tricky := []struct {
		query string
		note  string
	}{
		{`"笔记`, "孤立左引号：必须当标点丢弃，不得原样传给 FTS5"},
		{`笔记"`, "孤立右引号：同上"},
		{`笔记(软件)`, "括号是 FTS5 保留字符"},
		{`笔记*软件`, "星号是前缀查询运算符"},
		{`笔记 ^ 软件`, "脱字符是保留字符"},
		{`NEAR(笔记 软件)`, "NEAR 是保留关键字"},
		{`笔记:软件`, "冒号是列过滤运算符"},
		{`笔记 -软件`, "减号是 NOT 运算符"},
		{`a*b`, "纯 ASCII 含保留字符"},
		{`"笔记软件" 导出`, "引号短语 + 普通词混排"},
	}
	for _, t := range tricky {
		expr := services.BuildMatchExpr(t.query)
		if expr == "" {
			fmt.Printf("  ✗ 输入 %q 得到空表达式，应有可用输出\n", t.query)
			failed++
			continue
		}
		if _, err := searchTop(ctx, st, expr, topN); err != nil {
			fmt.Printf("  ✗ 输入 %q → %s 报语法错误: %v\n", t.query, expr, err)
			failed++
		} else {
			fmt.Printf("  输入 %-18q → %-46s OK（%s）\n", t.query, expr, t.note)
		}
	}
	return failed
}

// ── D. 5.4.5：fts_enabled 开关与 rebuild ─────────────────────────────

func partD(ctx context.Context, st *db.Store) int {
	fmt.Println()
	fmt.Println("=== D. 5.4.5：开关暂停逐行同步 → rebuild 补齐 → 开关必须恢复 ===")

	failed := 0

	on, err := db.IsFTSEnabled(ctx, st.DB)
	if err != nil || !on {
		fmt.Printf("  ✗ 初始 fts_enabled 应为 1（实际 %v, err=%v）\n", on, err)
		failed++
	} else {
		fmt.Println("  初始 fts_enabled = 1                 OK")
	}

	// 1) 关开关后插入的笔记不得进 FTS。
	if err := db.SetFTSEnabled(ctx, st.DB, false); err != nil {
		fmt.Println("  ✗ 关闭开关失败:", err)
		return failed + 1
	}
	if err := insertNote(ctx, st, "m12-off-1", "斑马调度", "这是一篇在开关关闭期间写入的笔记，含独有词 斑马调度。"); err != nil {
		fmt.Println("  ✗ 插入失败:", err)
		return failed + 1
	}
	n, err := countMatchUID(ctx, st, services.BuildMatchExpr("斑马调度"), "m12-off-1")
	if err != nil || n != 0 {
		fmt.Printf("  ✗ 开关关闭期间写入的笔记仍进了 FTS（count=%d, err=%v）\n", n, err)
		failed++
	} else {
		fmt.Println("  开关关闭期间写入 → 不进 FTS         OK")
	}

	// 2) rebuild 必须把它补齐（顺带证明 aliases 是 notes 真实列，否则报 no such column）。
	if err := db.RebuildFTS(ctx, st.DB); err != nil {
		fmt.Println("  ✗ rebuild 失败:", err)
		return failed + 1
	}
	n, err = countMatchUID(ctx, st, services.BuildMatchExpr("斑马调度"), "m12-off-1")
	if err != nil || n != 1 {
		fmt.Printf("  ✗ rebuild 后仍未进 FTS（count=%d, err=%v）\n", n, err)
		failed++
	} else {
		fmt.Println("  rebuild 后 → 补齐                   OK")
	}

	// 3) 恢复开关后，新写入必须重新逐行进 FTS。
	if err := db.SetFTSEnabled(ctx, st.DB, true); err != nil {
		fmt.Println("  ✗ 恢复开关失败:", err)
		return failed + 1
	}
	if err := insertNote(ctx, st, "m12-on-1", "犀牛缓存", "这是一篇在开关恢复后写入的笔记，含独有词 犀牛缓存。"); err != nil {
		fmt.Println("  ✗ 插入失败:", err)
		return failed + 1
	}
	n, err = countMatchUID(ctx, st, services.BuildMatchExpr("犀牛缓存"), "m12-on-1")
	if err != nil || n != 1 {
		fmt.Printf("  ✗ 开关恢复后写入仍未进 FTS（count=%d, err=%v）\n", n, err)
		failed++
	} else {
		fmt.Println("  开关恢复后写入 → 逐行进 FTS         OK")
	}

	// 4) RebuildFTSGuarded 结束后开关必须为 1（5.4.5 第 4 步的 defer 约束）。
	if err := db.RebuildFTSGuarded(ctx, st.DB); err != nil {
		fmt.Println("  ✗ RebuildFTSGuarded 失败:", err)
		failed++
	}
	on, err = db.IsFTSEnabled(ctx, st.DB)
	if err != nil || !on {
		fmt.Printf("  ✗ RebuildFTSGuarded 后 fts_enabled 应为 1（实际 %v, err=%v）\n", on, err)
		failed++
	} else {
		fmt.Println("  RebuildFTSGuarded 后开关 = 1        OK")
	}
	// rebuild 是全量重建，重建后原有笔记仍应可搜到。
	for _, uid := range []string{"m12-off-1", "m12-on-1"} {
		q := services.BuildMatchExpr("斑马调度")
		if uid == "m12-on-1" {
			q = services.BuildMatchExpr("犀牛缓存")
		}
		n, err := countMatchUID(ctx, st, q, uid)
		if err != nil || n != 1 {
			fmt.Printf("  ✗ rebuild 后 %s 丢失（count=%d, err=%v）\n", uid, n, err)
			failed++
		} else {
			fmt.Printf("  rebuild 后 %s 仍可搜到        OK\n", uid)
		}
	}
	return failed
}

// ── E. 【审查修正 M1.2-F3】WithFTSOff：导入流程的安全用法 ─────────────────

func partE(ctx context.Context, st *db.Store) int {
	fmt.Println()
	fmt.Println("=== E. 【审查修正 M1.2-F3】WithFTSOff：关→插入→rebuild→自动恢复 ===")

	failed := 0

	// 模拟 5.11.5 的真实导入形状：关开关 → 批量插入 → rebuild → 自动恢复。
	// 注意这里**没有**任何显式的"恢复开关"代码 —— 恢复由 WithFTSOff 的 defer 保证。
	var innerErr error
	if err := db.WithFTSOff(ctx, st.DB, func() error {
		for i := 0; i < 3; i++ {
			uid := fmt.Sprintf("m12-import-%d", i)
			if err := insertNote(ctx, st, uid, uid,
				fmt.Sprintf("导入的第 %d 篇笔记，含独有词 骆%d驼。", i, i)); err != nil {
				return err
			}
		}
		// 插入期间不得进 FTS。
		n, err := countMatchUID(ctx, st, services.BuildMatchExpr("骆0驼"), "m12-import-0")
		if err != nil {
			return err
		}
		if n != 0 {
			innerErr = fmt.Errorf("插入期间就进了 FTS（count=%d）—— 开关未生效", n)
			return innerErr
		}
		return db.RebuildFTS(ctx, st.DB) // 第 3 步
	}); err != nil && innerErr == nil {
		fmt.Println("  ✗ WithFTSOff 失败:", err)
		failed++
	}
	if innerErr != nil {
		fmt.Println("  ✗", innerErr)
		failed++
	} else {
		fmt.Println("  插入期间不进 FTS                   OK")
	}

	// 关键：fn 返回后开关必须已恢复为 1（无需调用方记得写 defer）。
	on, err := db.IsFTSEnabled(ctx, st.DB)
	if err != nil || !on {
		fmt.Printf("  ✗ WithFTSOff 返回后 fts_enabled 应为 1（实际 %v, err=%v）\n", on, err)
		failed++
	} else {
		fmt.Println("  WithFTSOff 返回后开关 = 1          OK（调用方无需记得恢复）")
	}

	// rebuild 应已覆盖导入的三篇。
	for i := 0; i < 3; i++ {
		uid := fmt.Sprintf("m12-import-%d", i)
		n, err := countMatchUID(ctx, st, services.BuildMatchExpr(fmt.Sprintf("骆%d驼", i)), uid)
		if err != nil || n != 1 {
			fmt.Printf("  ✗ rebuild 后 %s 未进 FTS（count=%d, err=%v）\n", uid, n, err)
			failed++
		} else {
			fmt.Printf("  rebuild 后 %s 已进 FTS          OK\n", uid)
		}
	}

	// 最要紧的一条：**fn 返回错误时也必须恢复**（5.4.5 第 4 步的固有风险）。
	// 用 errors.New 而非 fmt.Errorf：后者无格式化动词会被 staticcheck 的 S1039 拦下。
	_ = db.WithFTSOff(ctx, st.DB, func() error { return errors.New("导入中途失败（模拟）") })
	on, err = db.IsFTSEnabled(ctx, st.DB)
	if err != nil || !on {
		fmt.Printf("  ✗ fn 返回错误后 fts_enabled 应为 1（实际 %v, err=%v）—— 不恢复等于此后所有保存都不进 FTS\n", on, err)
		failed++
	} else {
		fmt.Println("  fn 返回错误后开关仍 = 1            OK（静默丢失风险已消除）")
	}
	return failed
}

// ── 公用辅助 ──────────────────────────────────────────────────────────

const insertSQL = `INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
                   VALUES(?, ?, ?, '', '{}', '2026-10-09T00:00:00Z', '2026-10-09T00:00:00Z')`

func insertNote(ctx context.Context, st *db.Store, uid, title, content string) error {
	_, err := st.DB.ExecContext(ctx, insertSQL, uid, title, content)
	return err
}

func insertCorpus(ctx context.Context, st *db.Store, rng *rand.Rand) error {
	for i, c := range cases {
		if err := insertNote(ctx, st, fmt.Sprintf("target-%02d", i), c.title, c.content); err != nil {
			return err
		}
	}
	for i := 0; i < noiseDocs; i++ {
		if err := insertNote(ctx, st, fmt.Sprintf("noise-%04d", i),
			"随笔 "+fmt.Sprint(i), noiseDoc(rng)); err != nil {
			return err
		}
	}
	return nil
}

// searchTop 按 bm25 排序返回前 n 条 uid（bm25 越小越相关，故升序）。
// 次序必须与 5.4.3 一致：ORDER BY score, n.id —— n.id 是必需的 tie-breaker，
// 否则同分多行次序不稳定，翻页会出现重复行或漏行。
func searchTop(ctx context.Context, st *db.Store, expr string, n int) ([]string, error) {
	if expr == "" {
		return nil, fmt.Errorf("空 MATCH 表达式")
	}
	rows, err := st.DB.QueryContext(ctx, `
		SELECT n.uid
		FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
		WHERE notes_fts MATCH ?
		ORDER BY bm25(notes_fts, 10.0, 1.0, 5.0), n.id
		LIMIT ?`, expr, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // errcheck：本项目对 scripts/verify 不豁免，显式忽略

	var uids []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		uids = append(uids, u)
	}
	return uids, rows.Err()
}

// countMatchUID 判定某一篇笔记是否命中该 MATCH 表达式（0 或 1）。
func countMatchUID(ctx context.Context, st *db.Store, expr string, uid string) (int, error) {
	var n int
	err := st.DB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
		WHERE notes_fts MATCH ? AND n.uid = ?`, expr, uid).Scan(&n)
	return n, err
}

// noiseDoc 生成一篇干扰文档：以通用词为主，少量混入技术词制造竞争。
//
// **刻意与 M0 烟囱 `scripts/spikes/cjk-recall` 的实现逐行一致**（含随机数消耗顺序）：
// 召回率是 5.4.4 的验收指标，语料不同则分数不可比。保持一致才能让这里的
// "20/20" 与 M0 记录的 20/20 是同一件事。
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
		_, _ = sb.WriteString(w) // errcheck：显式忽略
		// 少数字间加空格 / 标点，模拟真实写作里的中英混排
		if rng.Intn(5) == 0 {
			_, _ = sb.WriteString(" ")
		} else if rng.Intn(12) == 0 {
			_, _ = sb.WriteString("，")
		} else if rng.Intn(20) == 0 {
			_, _ = sb.WriteString("。")
		}
	}
	return sb.String()
}

func verdict(ok bool) string {
	if ok {
		return "OK"
	}
	return "不符合期望"
}
