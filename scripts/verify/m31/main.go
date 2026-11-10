// Command m31 是第 1 批（M3.1 脚手架与认证页）的黑盒验证程序。
//
// 用法：go run ./scripts/verify/m31
//
// 它不是 *_test.go：按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，
// 断言全部通过**独立读取源码 / 构建产物**或**真实 HTTP 请求**完成，
// 不 import 任何待验证的前端模块（前端也没有可被 Go import 的形态）。
//
// 本批可自动化的部分集中在三处：
//
//	· 12 章的前后端枚举一致性（验收 B：「故意改一侧枚举常量 → CI 失败」）；
//	· 13 章 / 4.11 / 5.1 的源码级约定（验收 C 项，用读取源码实现"可复核"）；
//	· 11.1 的 SPA 回退（真实 HTTP 行为）。
//
// **无法自动化的部分**（已在 docs/M3.1_验证步骤.md 标注为手工项）：
// 视觉呈现、键盘可达性的实际体验、真机运行。
package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"notes/internal/config"
	"notes/internal/middleware"
	"notes/internal/routes"
)

var (
	total  int
	failed int
)

func main() {
	if err := run(); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Printf("\n共 %d 条判定，%d 条不符合期望\n", total, failed)
		os.Exit(1)
	}
	fmt.Printf("\n共 %d 条判定，0 条失败\n", total)
	fmt.Println("结论：M3.1 通过 —— 跨端枚举一致 / 前端配置与鉴权链路 / SPA 回退 全部符合方案书")
}

// repoRoot 定位仓库根（含 go.mod 的最近祖先）。
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("未找到仓库根（go.mod）")
}

func run() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	fmt.Println("=== A. 前后端枚举一致性（12 章 / 验收 B）===")
	partA(root)
	partT(root)
	fmt.Println("\n=== B. 前端配置与 API 层约定（13 章 / 5.1.1）===")
	partB(root)
	fmt.Println("\n=== C. 登录页与改密页（4.11 / 验收 C）===")
	partC(root)
	fmt.Println("\n=== D. 路由守卫（5.1）===")
	partD(root)
	fmt.Println("\n=== E. 构建产物与 SPA 回退（11.1 / 9.5）===")
	partE(root)
	fmt.Println("\n=== F. 三栏布局骨架（4.4.1 / 4.2 / 4.4.4：第 15 章审查补录入 M3.1）===")
	partF(root)
	partV(root)
	partW(root)
	return nil
}

// ── 断言工具 ─────────────────────────────────────────────────────────

func check(ok bool, name, detail string) {
	total++
	if ok {
		fmt.Printf("  %-64s OK\n", name)
		return
	}
	failed++
	fmt.Printf("  %-64s ✗ %s\n", name, detail)
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// ── A. 前后端枚举一致性（12 章）────────────────────────────────────────

// goConsts 从 internal/shared/types.go 提取 `Name = "value"` 形式的常量。
func goConsts(src string) map[string]string {
	out := map[string]string{}
	re := regexp.MustCompile(`(?m)^\s*([A-Z][A-Za-z0-9_]*)\s*=\s*"([^"]+)"\s*$`)
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// goStringSlice 提取 `var Xxx = []string{ A, B, C }` 中的常量名列表。
//
// 【审查修正 M3.1-R11】必须**同时支持单行与多行**写法。
//
// 原实现只按换行切分。而 types.go 里 NoteStatuses / Actions 是**单行**写的
// （`var Actions = []string{ActionCreate, ActionUpdate, ...}`），整行被当成一个
// 元素 "ActionCreate, ActionUpdate, ..."，于是：
//
// A6 / A8 断言"各 3 项 / 各 4 项" → 实际长度都是 1 → 失败；
// A9 拿这个带逗号的整串去常量表查 → 查不到 → 报"仅后端=[]"。
//
// 报错信息完全指向不了真因，排查成本极高。这里改为：按换行切 → 去掉行内 `//`
// 注释 → 再按逗号切 → 逐段 trim → 过滤空串，两种写法都得到正确结果。
func goStringSlice(src, name string) []string {
	re := regexp.MustCompile(`(?s)var\s+` + name + `\s*=\s*\[\]string\{(.*?)\}`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(m[1], "\n") {
		// 去掉行注释（本函数只解析常量名，不含字符串字面量，按首个 // 截断是安全的）。
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			out = append(out, part)
		}
	}
	return out
}

// resolveNames 把常量名列表解析成值，并**单独返回解析失败的名字**。
//
// 【审查修正 M3.1-R11】原来查不到就静默丢弃，A9 报"仅后端=[]"——
// 看不出是"值真的不一致"还是"名字根本没解析出来"。现在未知名字会被显式列出。
func resolveNames(names []string, consts map[string]string) (vals []string, unknown []string) {
	for _, n := range names {
		if v, ok := consts[n]; ok {
			vals = append(vals, v)
		} else {
			unknown = append(unknown, n)
		}
	}
	return vals, unknown
}

// isUpperSnake 判断一个常量值是否为错误码形态（3.2：全大写 + 下划线 / 数字）。
//
// 用它把错误码与 status（"active"）/ action（"create"）区分开：
// types.go 里三类常量写法相同，只靠值形态可分。
func isUpperSnake(s string) bool {
	if s == "" {
		return false
	}
	hasLetter := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			hasLetter = true
		case r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	// 至少一个大写字母：避免把纯数字串算成错误码（当前没有，但规则要写死）。
	return hasLetter
}

// tsConsts 从 shared/types.ts 的 `export const X = { KEY: 'value' }` 提取键值对。
func tsConsts(src, objName string) map[string]string {
	out := map[string]string{}
	re := regexp.MustCompile(`(?s)export const ` + objName + ` = \{(.*?)\} as const`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		return out
	}
	item := regexp.MustCompile(`(?m)^\s*([A-Z][A-Z0-9_]*):\s*'([^']+)',\s*$`)
	for _, it := range item.FindAllStringSubmatch(m[1], -1) {
		out[it[1]] = it[2]
	}
	return out
}

func values(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func diff(a, b []string) (onlyA, onlyB []string) {
	sa := map[string]bool{}
	for _, v := range a {
		sa[v] = true
	}
	sb := map[string]bool{}
	for _, v := range b {
		sb[v] = true
	}
	for _, v := range a {
		if !sb[v] {
			onlyA = append(onlyA, v)
		}
	}
	for _, v := range b {
		if !sa[v] {
			onlyB = append(onlyB, v)
		}
	}
	return onlyA, onlyB
}

func partA(root string) {
	goSrc := readFile(filepath.Join(root, "internal/shared/types.go"))
	tsSrc := readFile(filepath.Join(root, "shared/types.ts"))

	// 守卫：两边文件都必须存在且解析出**非空**结果。
	// 缺了这条守卫，解析失败会得到两个空集合，"相等"成立 —— 那就是虚假通过。
	check(goSrc != "", "A0 internal/shared/types.go 存在（12 章后端侧真源）", "文件缺失")
	check(tsSrc != "", "A0 shared/types.ts 存在（12 章前端侧真源）", "文件缺失")
	if goSrc == "" || tsSrc == "" {
		return
	}

	goAll := goConsts(goSrc)
	tsErr := tsConsts(tsSrc, "ErrorCode")

	// 【审查修正 M3.1-R4】错误码常量必须与 status / action 常量**分开比对**。
	//
	// goConsts 抓的是 types.go 里全部 `Name = "value"`，共 28 项 = 21 个错误码
	// + 3 个 status + 4 个 action。原先直接把这 28 项整体与前端 ErrorCode
	//（21 项）比对，于是 "active" / "create" 之类被报成"仅后端有" ——
	// **两边都正确的代码也会被判失败**。这是"脚本自身有缺陷"类的误报，
	// 危害在于把正确实现说成不一致。
	//
	// 判别依据：3.2 的错误码恒为全大写（UPPER_SNAKE），status / action 恒为小写。
	errVals := []string{}
	for _, v := range goAll {
		if isUpperSnake(v) {
			errVals = append(errVals, v)
		}
	}
	sort.Strings(errVals)

	check(len(errVals) >= 20, "A1 后端错误码常量可解析且数量足够", fmt.Sprintf("n=%d", len(errVals)))
	check(len(tsErr) >= 20, "A1 前端 ErrorCode 可解析且数量足够", fmt.Sprintf("n=%d", len(tsErr)))

	tsVals := values(tsErr)
	onlyGo, onlyTs := diff(errVals, tsVals)
	check(len(onlyGo) == 0 && len(onlyTs) == 0,
		"A2 前后端错误码集合完全一致（12 章验收 B）",
		fmt.Sprintf("仅后端有=%v 仅前端有=%v", onlyGo, onlyTs))

	// 12 章验收 B 的实操：故意改一侧 → 本断言失败。
	// 这里顺带钉住两个具体码，防止"两边同时漏同一个码"仍判相等。
	check(goAll["Forbidden"] == "FORBIDDEN" && tsErr["FORBIDDEN"] == "FORBIDDEN",
		"A3 FORBIDDEN 两侧都在（M2.8-A21 补录的 403 码）",
		fmt.Sprintf("go=%q ts=%q", goAll["Forbidden"], tsErr["FORBIDDEN"]))
	check(goAll["JobNotFound"] == "JOB_NOT_FOUND" && tsErr["JOB_NOT_FOUND"] == "JOB_NOT_FOUND",
		"A4 JOB_NOT_FOUND 两侧都在（M2.12-E1 补录）",
		fmt.Sprintf("go=%q ts=%q", goAll["JobNotFound"], tsErr["JOB_NOT_FOUND"]))

	// 后端 ErrorCodes 切片必须与错误码常量集合一致：切片是 CI 比对用的全量集合，
	// 若漏列某个常量，比对范围就比实际小 —— 漏掉的码永远查不出来。
	listed := goStringSlice(goSrc, "ErrorCodes")
	listedVals, listedUnknown := resolveNames(listed, goAll)
	sort.Strings(listedVals)
	check(len(listedUnknown) == 0,
		"A5 后端 ErrorCodes 切片里的名字均可解析为常量",
		fmt.Sprintf("无法解析=%v（解析器有问题，不是代码不一致）", listedUnknown))
	lo, lt := diff(errVals, listedVals)
	check(len(lo) == 0 && len(lt) == 0,
		"A5 后端 ErrorCodes 切片覆盖全部错误码常量",
		fmt.Sprintf("常量有但切片缺=%v 切片有但常量缺=%v", lo, lt))

	// 笔记状态
	goStatus := goStringSlice(goSrc, "NoteStatuses")
	tsStatus := tsConsts(tsSrc, "NoteStatus")
	check(len(goStatus) == 3 && len(tsStatus) == 3,
		"A6 笔记状态两侧各 3 项", fmt.Sprintf("go=%v ts=%v", goStatus, tsStatus))
	// A6 就先钉住"名字可解析"：解析不出名字时，A7 的"仅后端=[]"指向不了真因。
	goStatusVals, statusUnknown := resolveNames(goStatus, goAll)
	check(len(statusUnknown) == 0,
		"A6b NoteStatuses 切片里的名字均可解析为常量",
		fmt.Sprintf("无法解析=%v（解析器有问题，不是代码不一致）", statusUnknown))
	lo2, lt2 := diff(goStatusVals, values(tsStatus))
	check(len(lo2) == 0 && len(lt2) == 0,
		"A7 笔记状态取值一致", fmt.Sprintf("仅后端=%v 仅前端=%v", lo2, lt2))

	// 动作枚举
	goAct := goStringSlice(goSrc, "Actions")
	tsAct := tsConsts(tsSrc, "Action")
	check(len(goAct) == 4 && len(tsAct) == 4,
		"A8 动作枚举两侧各 4 项", fmt.Sprintf("go=%v ts=%v", goAct, tsAct))
	goActVals, actUnknown := resolveNames(goAct, goAll)
	check(len(actUnknown) == 0,
		"A8b Actions 切片里的名字均可解析为常量",
		fmt.Sprintf("无法解析=%v（解析器有问题，不是代码不一致）", actUnknown))
	lo3, lt3 := diff(goActVals, values(tsAct))
	check(len(lo3) == 0 && len(lt3) == 0,
		"A9 动作枚举取值一致", fmt.Sprintf("仅后端=%v 仅前端=%v", lo3, lt3))
}

// ── B. 前端配置与 API 层（13 章 / 5.1.1）──────────────────────────────

func partB(root string) {
	ts := readFile(filepath.Join(root, "web/tsconfig.json"))
	vc := readFile(filepath.Join(root, "web/vite.config.ts"))
	cli := readFile(filepath.Join(root, "web/src/api/client.ts"))

	// 13 章验收 C①：`@shared` 的 tsconfig paths 与 Vite alias **两处都配**。
	// 只配一处时：只配 tsconfig → 类型能过但打包报"模块找不到"；
	// 只配 alias → IDE 报类型错误。
	check(strings.Contains(ts, `"@shared/*"`) && strings.Contains(ts, `"../shared/*"`),
		"B1 tsconfig paths 配置了 @shared/* → ../shared/*", "未配置")
	check(strings.Contains(vc, "'@shared'") && strings.Contains(vc, "'../shared'"),
		"B2 Vite alias 配置了 @shared → ../shared", "未配置")

	// 13 章：tsconfig 的 include 必须覆盖 ../shared/*.ts，
	// 否则 shared/ 不在任何自动化检查范围内（M2.6-R8 的教训：key 命名漂移没人发现）。
	check(strings.Contains(ts, "../shared/*.ts"),
		"B3 tsconfig include 覆盖 ../shared/*.ts（否则类型检查漏掉真源）", "未包含")

	check(cli != "", "B4 web/src/api/client.ts 存在（13 章唯一出入口）", "文件缺失")
	if cli == "" {
		return
	}

	// 5.1.1：非 GET/HEAD 必须带 X-Notes-Client，缺失后端返回 403。
	check(strings.Contains(cli, "X-Notes-Client"),
		"B5 api 层统一加 CSRF 头 X-Notes-Client（5.1.1）", "未找到")
	// CSRF 头只加在非 GET/HEAD 上：给 GET 也加不违规，但**漏给非 GET 加**会 403。
	check(regexp.MustCompile(`method !== 'GET' && method !== 'HEAD'`).MatchString(cli),
		"B6 CSRF 头只在非 GET/HEAD 上添加", "未做方法判定")

	// 13 章：401 → 清状态跳登录。
	check(strings.Contains(cli, "onUnauthorized") && strings.Contains(cli, "res.status === 401"),
		"B7 401 统一处理（13 章：跳登录，不重试）", "未找到")

	// 8.1：503 DB_BUSY 自动重试；5.12.3：DATABASE_CORRUPT 同为 503 但**绝不重试**。
	check(strings.Contains(cli, "DB_BUSY") && strings.Contains(cli, "retriable"),
		"B8 DB_BUSY 自动重试（8.1）", "未找到")
	check(strings.Contains(cli, "DATABASE_CORRUPT") && strings.Contains(cli, "绝不能重试"),
		"B9 DATABASE_CORRUPT 不重试（5.12.3：绝不在损坏库上重试写入）", "未找到")

	// 13 章：错误码到 UI 的映射只此一处 —— 反证：页面组件不得各自 switch 错误码。
	pages, _ := filepath.Glob(filepath.Join(root, "web/src/views/*.vue"))
	bad := []string{}
	for _, p := range pages {
		s := readFile(p)
		if regexp.MustCompile(`switch\s*\(\s*\w*[Cc]ode`).MatchString(s) {
			bad = append(bad, filepath.Base(p))
		}
	}
	check(len(bad) == 0,
		"B10 页面组件未各自 switch 错误码（13 章：映射只在 api 层）",
		fmt.Sprintf("违例=%v", bad))

	// 409 的 UI 分派（交 VersionDiffView）与 DB_BUSY 重试失败后的 Toast 提示
	// 分属 M3.3 的组件，**不在本批范围**。但这两条契约里"本批就该有的那一半"
	// 必须钉住，否则等 M3.3 接手时无从判断 client.ts 是否已被改坏：
	//   · 409 绝不自动重试（重试一次写请求等于放大冲突，且会把服务端内容覆盖掉）；
	//   · 409 必须把服务端最新内容（server 字段）透传给调用方，否则冲突弹窗
	//     拿不到"对方的版本"，退化成只能盲选。
	check(regexp.MustCompile(`get retriable\(\)[^}]*DB_BUSY`).MatchString(cli),
		"B11 仅 DB_BUSY 可重试（409 等一律不重试）", "retriable 判定不符合预期")
	check(regexp.MustCompile(`server\s*=\s*body\.server`).MatchString(cli) &&
		regexp.MustCompile(`res\.status,\s*server`).MatchString(cli),
		"B12 409 的 server 载荷透传给调用方（3.1 冲突弹窗依赖它）", "未透传")

	// 13 章验收 B：构建入口可用；且构建顺序必须是"前端先、Go 后"
	//（npm run build 缺了会让 //go:embed 在编译期直接失败，11.1 / 11.2.1）。
	mk := readFile(filepath.Join(root, "Makefile"))
	check(mk != "", "B13 Makefile 存在（13 章：统一构建入口）", "文件缺失")
	if mk != "" {
		check(strings.Contains(mk, "build-local:") && strings.Contains(mk, "dist-fallback"),
			"B14 build-local 先做 web/dist 兜底（13.1.4）", "缺少 dist-fallback 依赖")
		// 【审查修正 M3.1-R7】顺序必须在 **build-local 的 recipe 段内**比较。
		//
		// 直接对全文取 strings.Index 会踩坑：Makefile 头部注释里就写着
		// "缺 web/dist 则 go build 直接失败"，于是 "go build" 的下标比
		// 真正的 "npm run build" 命令还小 —— 顺序被判成颠倒，而实际是对的。
		// 与 D7 是同一类问题：注释位置不等于代码/命令位置。
		seg := makefileTarget(mk, "build-local")
		iNpm := strings.Index(seg, "npm run build")
		iGo := strings.Index(seg, "go build")
		check(iNpm >= 0 && iGo >= 0 && iNpm < iGo,
			"B15 build-local 中 npm run build 先于 go build（11.2.1 顺序不可颠倒）",
			fmt.Sprintf("npm@%d go@%d seg=%q", iNpm, iGo, seg))
	}
}

// makefileTarget 取出 Makefile 中某个目标的 recipe 段（不含目标行本身）。
//
// 终止条件：遇到下一行**行首无空白**的非空行（顶层目标或注释），
// recipe 一律以 Tab 缩进，据此区分。
func makefileTarget(mk, target string) string {
	lines := strings.Split(mk, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, target+":") {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var out []string
	for _, l := range lines[start+1:] {
		if l == "" {
			continue
		}
		if !strings.HasPrefix(l, "\t") && !strings.HasPrefix(l, " ") {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// ── C. 登录页与改密页（4.11 / 验收 C）─────────────────────────────────

func partC(root string) {
	login := readFile(filepath.Join(root, "web/src/views/LoginView.vue"))
	cp := readFile(filepath.Join(root, "web/src/views/ChangePasswordView.vue"))
	setup := readFile(filepath.Join(root, "web/src/views/SetupView.vue"))

	check(login != "", "C1 LoginView.vue 存在", "文件缺失")
	if login == "" {
		return
	}

	// 【预览版发布 · 信息泄露收敛】原 4.11 验收 C「登录页底部常驻 CLI 重置密码
	// 提示」已被产品口径取代：登录页是唯一免鉴权可见的页面，把可执行文件名、
	// 目标平台/CPU 架构、内部 CLI 子命令、"重启服务"这类部署形态摆在这里，
	// 等于向每个访问者递一份服务器结构说明。重置密码的操作说明移到 README
	// 「运维与故障排查」章节（面向部署者）。以下 C2~C6 全部反转为反向判据。
	//
	// 只检查模板段：设计说明注释里允许出现旧写法的描述，否则会假红。
	tpl := login
	if i := strings.Index(tpl, "<template>"); i >= 0 {
		tpl = tpl[i:]
	}
	noLeak := func(items []string, name string) {
		for _, s := range items {
			if strings.Contains(tpl, s) {
				check(false, name, "仍暴露: "+s)
				return
			}
		}
		check(true, name, "")
	}
	noLeak([]string{"reset-password", "notes-server-", "linux-amd64", "windows-amd64", ".exe"},
		"C2 登录页不暴露 CLI 子命令 / 可执行文件名 / 平台架构")
	noLeak([]string{"可执行文件", "重启服务", "数据目录", "数据库文件"},
		"C3 登录页不暴露部署形态描述")
	noLeak([]string{"DATA_DIR", "notes.db", "uploads/", "JWT_SECRET", "SQLite", "/api/"},
		"C4 登录页不暴露数据目录 / 数据库 / 内部端点")
	noLeak([]string{"auth-cli-hint"},
		"C5 旧 CLI 提示元素已整体删除（含样式）")
	check(strings.Contains(tpl, `type="password"`) && strings.Contains(tpl, "auth-submit"),
		"C6 登录页保留密码输入与提交按钮", "认证要素缺失")

	// 4.11：401 → 红字「密码错误」；429 → 禁用按钮 + 倒计时（Retry-After 驱动）。
	check(strings.Contains(login, "密码错误"),
		"C7 401 显示「密码错误」（4.11）", "未找到")
	check(strings.Contains(login, "RATE_LIMITED") && strings.Contains(login, "cooldown"),
		"C8 429 进入倒计时且禁用提交（4.11）", "未找到")
	check(strings.Contains(login, "retryAfter") && strings.Contains(login, "Retry-After"),
		"C9 倒计时由 Retry-After 驱动（不自造秒数）", "未找到")

	check(strings.Contains(cp, "所有设备已下线"),
		"C10 改密成功提示「所有设备已下线」（4.11：token_version 递增的必然结果）", "未找到")
	check(strings.Contains(setup, "/api/auth/setup"),
		"C11 /setup 页走 POST /api/auth/setup（5.1）", "未找到")
}

// ── D. 路由守卫（5.1）────────────────────────────────────────────────

func partD(root string) {
	r := readFile(filepath.Join(root, "web/src/router/index.ts"))
	check(r != "", "D1 web/src/router/index.ts 存在", "文件缺失")
	if r == "" {
		return
	}
	check(strings.Contains(r, "beforeEach"),
		"D2 路由守卫用 beforeEach（5.1 前端路由守卫）", "未找到")
	check(strings.Contains(r, "needsSetup"),
		"D3 守卫判定首次设置模式（无密码 → /setup）", "未找到")
	check(strings.Contains(r, "authenticated"),
		"D4 守卫判定认证态", "未找到")
	check(strings.Contains(r, "/login"),
		"D5 未认证重定向 /login（5.1）", "未找到")
	// 已认证却停在 /login 或 /setup 必须回首页：setup 端点成功后永久关闭，
	// 留在那里再提交必是 403。
	check(regexp.MustCompile(`to\.path === '/login' \|\| to\.path === '/setup'`).MatchString(r),
		"D6 已登录访问 /login 或 /setup → 回首页", "未找到")
	// 守卫的判定顺序：needsSetup 必须在 authenticated 之前。
	//
	// 【审查修正 M3.1-R5】原先取 `strings.Index(r, "needsSetup")`，而该串**首次出现
	// 在文件顶部的注释里**，测的是注释位置而不是代码顺序 —— 把代码里的两个分支
	// 对调、注释不动，这条照样通过。必须按代码中的实际引用 `st.needsSetup` 定位。
	iSetup := strings.Index(r, "st.needsSetup")
	iAuth := strings.Index(r, "st.authenticated")
	check(iSetup > 0 && iAuth > 0 && iSetup < iAuth,
		"D7 needsSetup 判定先于 authenticated（顺序不可换）",
		fmt.Sprintf("setup@%d auth@%d", iSetup, iAuth))
	// needsSetup / authenticated 来自 status 端点，而不是读 Cookie（httpOnly 读不到）。
	check(strings.Contains(r, "/api/auth/status"),
		"D8 认证态取自 GET /api/auth/status（Cookie 是 httpOnly，读不到）", "未找到")

	// ── V6：status 查询失败必须**区分失败性质** ──────────────────────────
	//
	// 5.1 明文："仅 **401**（登录态失效）跳 `/login`；**网络层失败**
	// （服务未起 / 离线 / 超时）一律**放行** —— 5.17 的离线流程靠本地草稿与
	// outbox 承接"。
	//
	// 这是**测试覆盖审查**发现的缺口：D2–D8 钉住了守卫的跳转与判定顺序，
	// 唯独没有钉"网络层失败要放行"。而这条一旦写反，用户离线打开页面会被
	// 直接踢到登录页 —— 反复输密码毫无进展，真正该看到的草稿恢复提示
	// 被这道跳转吞掉。
	check(strings.Contains(r, "e.status === 401") && strings.Contains(r, "return true"),
		"V6 status 查询失败时：仅 401 跳登录，网络层失败放行（5.1）",
		"不区分性质时，离线打开页面会被踢到登录页，5.17 的草稿恢复入口被吞掉")
	// 反过来钉住：不得写成 catch 里一律跳登录。
	check(!regexp.MustCompile(`(?s)catch \(e\) \{\s*return \{ path: '/login'`).MatchString(r),
		"V7 守卫的 catch 里不得无条件跳登录（5.1：网络层失败必须放行）",
		"无条件跳登录会让服务未起被误判为需要登录")
}

// ── E. 构建产物与 SPA 回退（11.1 / 9.5）───────────────────────────────

func partE(root string) {
	dist := filepath.Join(root, "web/dist")
	idx := filepath.Join(dist, "index.html")
	if _, err := os.Stat(idx); err != nil {
		// 不算通过：构建产物缺失意味着 11.1 的 embed 必然失败，
		// 静默跳过会让"没构建"看起来和"构建失败"一样无法区分。
		check(false, "E0 web/dist/index.html 存在（需先 npm run build）",
			"缺失：请先执行 npm ci && npm run build --prefix web")
		return
	}
	check(true, "E0 web/dist/index.html 存在（需先 npm run build）", "")

	// 9.5：首屏主包 < 250 KB gzip。
	//
	// 口径按 2.3 / 13 章：**入口的静态 import 闭包**，不是所有产物的总和。
	// 重型依赖（mermaid / katex / cytoscape）是异步 chunk，不计入首屏。
	gzipSize, entries, err := entryClosureGzip(dist)
	check(err == nil, "E1 解析构建 manifest 计算首屏闭包", fmt.Sprintf("err=%v", err))
	if err == nil {
		check(gzipSize < 250*1024,
			"E2 首屏主包 gzip < 250 KB（9.5）",
			fmt.Sprintf("%d 字节，入口=%v", gzipSize, entries))
	}

	// 11.1 SPA 回退：未知路径必须回退 index.html，
	// 否则直接访问 /note/<uid> 或刷新会 404。
	//
	// **必须走真实路由**（routes.New + 真实 dist），不能在验证脚本里"复刻"一份
	// 回退逻辑：复刻等于用副本验自己，serveSPA 真出问题时这条仍绿。
	back, detail, err := spaFallback(dist)
	check(err == nil, "E3 起真实路由验证 SPA 回退", fmt.Sprintf("err=%v", err))
	if err == nil {
		check(back, "E4 未知路径回退 index.html（11.1）", detail)
	}

	// 10 章 CSP：回退页里的 <script nonce> 必须等于**本次响应**的 CSP nonce。
	//
	// 第五十六轮补：此前只有 "/" 那条路径做了占位符替换，回退分支直接
	// http.ServeFileFS 透传原文 —— 于是 /note/<uid> 深链拿到的页面里 nonce
	// 仍是 `__CSP_NONCE__`，三个内联脚本（主题引导 / 启动护栏 / nomodule 守卫）
	// 全被浏览器拦掉，而首页看起来一切正常。
	nonceOK, nonceDetail, err := spaNonceReplaced(dist)
	check(err == nil, "E5 起真实路由验证深链 nonce 替换", fmt.Sprintf("err=%v", err))
	if err == nil {
		check(nonceOK, "E6 / 与 /note/<uid> 回退页的内联 nonce 等于响应头 CSP nonce（10 章）", nonceDetail)
	}
}

// entryClosureGzip 读 .vite/manifest.json，算入口的静态 import 闭包 gzip 体积。
func entryClosureGzip(dist string) (int, []string, error) {
	mb, err := os.ReadFile(filepath.Join(dist, ".vite/manifest.json"))
	if err != nil {
		return 0, nil, err
	}
	var mf map[string]struct {
		File    string   `json:"file"`
		IsEntry bool     `json:"isEntry"`
		Imports []string `json:"imports"`
	}
	if err := json.Unmarshal(mb, &mf); err != nil {
		return 0, nil, err
	}
	var names []string
	var queue []string
	for k, v := range mf {
		if v.IsEntry {
			queue = append(queue, k)
		}
	}
	seen := map[string]bool{}
	totalGz := 0
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		v := mf[k]
		names = append(names, v.File)
		n, err := gzipFileSize(filepath.Join(dist, v.File))
		if err != nil {
			return 0, nil, err
		}
		totalGz += n
		// CSS 与 JS 都算首屏；动态 import 不在 imports 里（它在 dynamicImports）。
		queue = append(queue, v.Imports...)
	}
	sort.Strings(names)
	return totalGz, names, nil
}

func gzipFileSize(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	var buf strings.Builder
	zw := gzip.NewWriter(&buf)
	if _, err := io.Copy(zw, f); err != nil {
		_ = zw.Close()
		return 0, err
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	return buf.Len(), nil
}

// spaFallback 用**真实的 gin 路由**验证 11.1 的 SPA 回退。
//
// 为什么不能用"复刻一份回退逻辑"的替身：那样测的是副本，serveSPA 真出问题时
// 这条断言依然绿 —— 和"用被测代码自带的校验函数验它自己"是同一个坑。
// 这里走 routes.New（生产同一条装配路径），Dist 传真实构建出的 web/dist。
//
// DB 传 nil 是安全的：/note/<uid> 命中 serveSPA，不会触达任何查库 handler；
// 本函数也**只请求这一个路径**，不碰 /api/*。
func spaFallback(dist string) (bool, string, error) {
	eng := routes.New(routes.Deps{
		DB:     nil,
		Secret: "m31-verify-secret",
		Cfg:    &config.Config{DataDir: dist, Port: "0"},
		Dist:   os.DirFS(dist),
	})
	srv := httptest.NewServer(eng)
	defer srv.Close()

	// 22 字符 base64url 形态的 uid，模拟直接访问 /note/<uid> 或刷新。
	resp, err := http.Get(srv.URL + "/note/some-uid-22chars-abc")
	if err != nil {
		return false, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, "", err
	}
	body := string(b)
	ok := resp.StatusCode == 200 && strings.Contains(strings.ToLower(body), "<!doctype html>")
	detail := fmt.Sprintf("status=%d len=%d", resp.StatusCode, len(b))
	if !ok {
		// 带上响应开头，便于区分"返回 404"与"回退了但内容不对"。
		if len(body) > 120 {
			body = body[:120]
		}
		detail += " body=" + body
	}
	return ok, detail, nil
}

// spaNonceReplaced 用真实路由比对"CSP 响应头 nonce"与"页面内联脚本的 nonce 属性"。
//
// 为什么必须走真实路由：占位符替换发生在 serveSPA 的**两条不同分支**里
// （/ 直接命中 index.html，深链走回退），复刻一份判断逻辑等于用副本验自己。
//
// 两个路径都测，是因为它们曾经走岔过：回退分支忘了替换，而首页是好的 ——
// 只测 "/" 的断言会全程绿灯。
func spaNonceReplaced(dist string) (bool, string, error) {
	eng := routes.New(routes.Deps{
		DB:     nil,
		Secret: "m31-verify-secret",
		Cfg:    &config.Config{DataDir: dist, Port: "0"},
		Dist:   os.DirFS(dist),
	})
	srv := httptest.NewServer(eng)
	defer srv.Close()

	// 32 个 hex 字符 —— NewNonce 的输出形态。
	nonceRe := regexp.MustCompile(`'nonce-([0-9a-f]{32})'`)
	for _, p := range []string{"/", "/note/some-uid-22chars-abc"} {
		/*
		 * **必须显式带 Accept: text/html**。CSP 中间件只给 HTML 导航下发响应头
		 * （静态资源带 CSP 无意义），判定依据就是 Accept 里有没有 text/html。
		 * `http.Get` 不带 Accept，服务端于是不下发 CSP 头，这条断言会以
		 * "响应头里没有 CSP nonce" 假红 —— 浏览器必然带 Accept，测试也得带。
		 */
		req, err := http.NewRequest(http.MethodGet, srv.URL+p, nil)
		if err != nil {
			return false, "", err
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false, "", err
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return false, "", err
		}
		m := nonceRe.FindStringSubmatch(resp.Header.Get("Content-Security-Policy"))
		if m == nil {
			return false, p + "：响应头里没有 CSP nonce", nil
		}
		body := string(b)
		if strings.Contains(body, middleware.NoncePlaceholder) {
			return false, p + "：页面里仍残留 " + middleware.NoncePlaceholder + " 占位符", nil
		}
		if !strings.Contains(body, `nonce="`+m[1]+`"`) {
			return false, p + "：页面 nonce 属性与响应头 nonce 不一致", nil
		}
		// index.html 里带 nonce 的内联脚本恒为 3 个（主题引导 / 启动护栏 / nomodule 守卫）。
		// 少一个说明模板被改坏了，这里一并钉住"数量"，避免"只剩一个也算过"。
		if n := strings.Count(body, `nonce="`+m[1]+`"`); n < 3 {
			return false, fmt.Sprintf("%s：带 nonce 的内联脚本只有 %d 个（应为 3）", p, n), nil
		}
	}
	return true, "/ 与 /note/<uid> 两条路径的 nonce 均与响应头一致", nil
}

// stripComments 去掉 // 与 HTML 注释。
//
// 与 m35 同一口径：源码里的注释常完整复述方案（"240px""抽屉"等词都会出现），
// 未剥离时"存在性"判据会被注释满足 —— 实现改坏照样绿。
func stripComments(s string) string {
	s = regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(s, "")
	var b strings.Builder
	for _, ln := range strings.Split(s, "\n") {
		if i := strings.Index(ln, "//"); i >= 0 {
			ln = ln[:i]
		}
		b.WriteString(ln)
		b.WriteString("\n")
	}
	return b.String()
}

// cssBlock 取出某个选择器的规则体（到下一个 `}` 为止）。
func cssBlock(src, selector string) string {
	i := strings.Index(src, selector)
	if i < 0 {
		return ""
	}
	rest := src[i+len(selector):]
	j := strings.Index(rest, "{")
	if j < 0 {
		return ""
	}
	rest = rest[j+1:]
	k := strings.Index(rest, "}")
	if k < 0 {
		return rest
	}
	return rest[:k]
}

// mediaBlock 取出某个媒体查询的规则体（花括号配对，不依赖块的书写顺序）。
//
// 【M3 第 4 批 · 移动优先】断点表达式从 `max-width`（桌面优先）统一为 `min-width`
// （验收文档条目 24 / 31：1080 属 Tablet Landscape，桌面断点必须写 1081）。
// 旧判据按 `max-width: 840px` 后的 `\n}\n` 截块，移动优先后该锚点不存在，
// 且新结构里同一形态的规则可能跨多个断点块，故改为按查询串定位 + 括号配对。
func mediaBlock(src, query string) string {
	i := strings.Index(src, "@media ("+query+")")
	if i < 0 {
		return ""
	}
	rest := src[i:]
	j := strings.Index(rest, "{")
	if j < 0 {
		return ""
	}
	rest = rest[j+1:]
	depth := 1
	for k := 0; k < len(rest); k++ {
		switch rest[k] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:k]
			}
		}
	}
	return rest
}

// stripMedia 删掉所有 @media 块，剩下的是**基础态**规则。
//
// 移动优先后"≤840 的形态"由基础态表达，而基础态规则不一定都在第一个 @media
// 之前（文件里媒体查询与基础规则是交错的），故必须整段删除媒体块而非截头。
func stripMedia(src string) string {
	var b strings.Builder
	for {
		i := strings.Index(src, "@media")
		if i < 0 {
			b.WriteString(src)
			return b.String()
		}
		b.WriteString(src[:i])
		rest := src[i:]
		j := strings.Index(rest, "{")
		if j < 0 {
			return b.String()
		}
		rest = rest[j+1:]
		depth := 1
		end := -1
		for k := 0; k < len(rest) && end < 0; k++ {
			switch rest[k] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = k
				}
			}
		}
		if end < 0 {
			return b.String()
		}
		src = rest[end+1:]
	}
}

// stripCssComments 删除 CSS 块注释。m31 的 stripComments 只剥 HTML 与 `//`
// 行注释，**不剥** `/* */` —— 布局判据若跑在含注释文本上，注释里复述的旧值
// （如"宽 240 恒定"）会让判据失去牙口。仅对确认无 `/*` 属性值的 .vue 使用
// （本函数只用于 AppShell.vue 与 NoteEditorView.vue 的样式段）。
func stripCssComments(s string) string {
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(s, "")
}

// partF 三栏布局骨架（4.4.1 / 4.2 / 4.4.4）。
//
// 【第 15 章审查补录】这三节此前**未被 15.4 任何子阶段认领**：M3.1 的范围只写了
// 4.11 / 5.1 / 13 章 / 12 章 / 11.1，于是"左 240 / 中 320 / 右自适应"无处落地，
// 断点表与侧边栏形态也随之失去载体。现补入 M3.1（第 1 批）：布局骨架与路由守卫
// 同为"其余页面的地基"。
//
// 判据一律钉在**结构与数值**上，不钉文件是否存在 —— 文件在但宽度写错照样是漏项。
func partF(root string) {
	shell := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	side := stripComments(readFile(filepath.Join(root, "web/src/components/SidebarNav.vue")))
	rt := stripComments(readFile(filepath.Join(root, "web/src/router/index.ts")))
	empty := stripComments(readFile(filepath.Join(root, "web/src/views/EmptyView.vue")))

	// ── 4.4.1：三栏宽度 240 / 320 / 自适应 ──
	//
	// 【M3 第 4 批 · 移动优先】宽度规则随断点分层：基础态侧边栏是 280px 抽屉、
	// 中栏隐藏；240 / 320 落在 ≥1081px 的 Desktop 块里。故判据改取 **Desktop
	// 媒体块**（剥离注释后），不再取文件中第一个 `.shell-side` —— 那已是抽屉形态。
	// 语义不变：Desktop 档左栏必须 240 且可折叠为 56，中栏必须 320。
	shellCss := stripCssComments(shell)
	desk := mediaBlock(shellCss, "min-width: 1081px")
	check(desk != "" && strings.Contains(desk, "240px") && strings.Contains(desk, "56px"),
		"F1 左侧栏 240px、可折叠为 56px 图标条（4.4.1）",
		"Desktop 档宽度或折叠态不符 240/56")
	check(desk != "" && strings.Contains(desk, "320px"),
		"F2 中间栏 320px（4.4.1：由 280 调整为 320）",
		"Desktop 档中间栏宽度不是 320px")
	check(strings.Contains(cssBlock(shell, ".shell-main"), "flex: 1 1 auto"),
		"F3 右侧主区域自适应（flex:1 1 auto，4.4.1）",
		"右侧未取自适应")

	// ── 4.4.1：右侧是**互斥的视图容器**，不是编辑器专属画布 ──
	check(strings.Contains(rt, "AppShell.vue") && strings.Contains(rt, "children:"),
		"F4 路由以 AppShell 为父级、视图为 children（4.4.1 视图容器）",
		"三栏外壳未进路由：列表与编辑器仍会各自全屏")
	check(strings.Contains(rt, "path: 'note/:uid'") && strings.Contains(rt, "EmptyView.vue"),
		"F5 容器两态：空态 + 编辑器，且 /note/:uid URL 不变",
		"容器取值缺失，或路由被改成顶层 /note（会改变对外 URL）")

	// ── 4.4.1：快速访问六项 + 视图独立分组 ──
	check(strings.Contains(side, "QUICK") && strings.Contains(side, "VIEWS"),
		"F6 快速访问与视图分两组（4.4.1：六项固定、视图单列）",
		"分组缺失")
	missing := ""
	for _, k := range []string{"每日笔记", "收件箱", "全部笔记", "收藏", "归档", "回收站"} {
		if !strings.Contains(side, k) {
			missing += k + " "
		}
	}
	check(missing == "", "F7 快速访问六项齐全且顺序固定（4.4.1）", "缺少: "+missing)
	check(strings.Contains(side, "任务") && strings.Contains(side, "看板") &&
		strings.Contains(side, "日历") && strings.Contains(side, "图谱"),
		"F8 任务/看板/日历/图谱单列为视图分组（4.4.1：与筛选笔记不同类）",
		"视图分组缺失")

	// ── 4.2 / 4.4.4：断点 600 / 840 / 1081 ──
	//
	// 【M3 第 4 批 · 移动优先】表达式统一为 min-width（验收文档条目 24：基础态 =
	// 最小屏，断点只做增强；条目 31：1080 属 Tablet Landscape，桌面断点写 1081）。
	// 三档各自改变一种形态：600 = 单列→双栏、840 = 抽屉→可固定、1081 = 双栏→三栏。
	// 仍跑在含注释文本上无妨：断言的是"三个查询串同时存在"，注释复述不会凑齐三者。
	check(strings.Contains(shell, "min-width: 600px") && strings.Contains(shell, "min-width: 840px") &&
		strings.Contains(shell, "min-width: 1081px"),
		"F9 断点 600 / 840 / 1081 三档齐全（4.2 分界，移动优先 min-width）",
		"断点缺失：不同形态会被当成同一种")
	check(strings.Contains(shell, "shell-mask") && strings.Contains(shell, "translateX(-100%)"),
		"F10 抽屉形态：覆盖内容区 + 半透明遮罩（4.4.4）",
		"抽屉或遮罩缺失")
	check(strings.Contains(shell, "ui:sidebar-collapsed") && strings.Contains(shell, "ui:sidebar-pinned"),
		"F11 折叠态与固定选择存 localStorage（4.4.4 / 5.16）",
		"本地 UI 状态未落 localStorage（或误进 preferences 白名单）")

	// ── 4.4.4：≤ 840px 只有抽屉，"固定"失效 ──
	//
	// 【M3 第 4 批 · 移动优先】"≤840 为抽屉"改由**基础态**表达：`.shell-side`
	// 基础态即 position:absolute + translateX(-100%)，占位形态（position:relative）
	// 只出现在 ≥840 的媒体块里 —— 于是 ≤839px 即便 pinned 也不占位。判据因此断言
	// "抽屉在基础态 + 占位只在 ≥840"，与旧写法（查 max-width:840 块）语义等价。
	//
	// 必须取 `.shell-side` 的**规则体**再断言：基础态里 `.shell-mask` 同样带
	// `position: absolute`，在整个基础态文本上做 Contains 会互相打掩护（变异
	// `position: relative` 后依旧全绿的那种假绿）。
	base := stripMedia(shellCss)
	land := mediaBlock(shellCss, "min-width: 840px")
	baseSide := cssBlock(base, ".shell-side")
	check(baseSide != "" && strings.Contains(baseSide, "position: absolute") &&
		strings.Contains(baseSide, "translateX(-100%)") &&
		land != "" && strings.Contains(land, "position: relative"),
		"F12 小于等于 840px 恒为抽屉：pinned 也不再占位（4.4.4）",
		"窄屏下侧边栏仍占栏：内容区会被挤没")

	// ── 4.2：窄屏编辑/预览二选一，不分屏 ──
	//
	// 【第四十四轮 · 判据换锚】原判据钉 `.shell-editor .shell-main` /
	// `.shell:not(.shell-editor) .shell-mid` —— 那是"只有编辑器才算第三栏有内容"
	// 时代的写法。第二十七轮已改为 `.shell-main-open`（编辑器 ∨ 九个视图路由），
	// 起因是 `/tags`、`/templates` 在 390px 下 `.shell-main` 恒为 `display:none`，
	// 点「标签管理」后管理器一个像素都看不见。判据一直停在旧选择器上，成了假红。
	//
	// 实质没变：窄屏同一时刻只显示一栏（有东西要显示就显示第三栏，否则第二栏）。
	check(strings.Contains(base, ".shell-main-open .shell-main") &&
		strings.Contains(base, ".shell:not(.shell-main-open) .shell-mid"),
		"F13 窄屏按路由二选一显示中间栏或右侧（4.2：不分屏）",
		"两栏同屏会挤成两条窄缝")

	// ── 4.12：空态 = 一句说明 + **指路文案**（不再自带主操作按钮）──
	//
	// 【入口统一】原判据要求空态含"新建笔记"按钮。收口后全应用只有**中间栏顶部
	// 一枚常驻新建按钮**：原先三处入口（列表顶部 / 右侧空态 / 欢迎引导）同一个
	// 动作出现三次，且出现的组合随"是否有笔记 / 当前筛选"此消彼长 —— 新建一篇后
	// 另外两处同时消失，用户据此以为"新建失败了"。4.1 第 5 条：一个视图里的主操作
	// 只应有一处。故空态与欢迎引导改为**指路文案**（"点击列表顶部的「+」"）。
	//
	// 判据随之反转：说明文字**必须还在**（空容器会被当成页面坏了），
	// 按钮**必须不在**（按钮回来说明入口又分叉了）。
	check(strings.Contains(empty, "选择一篇笔记") && strings.Contains(empty, "列表顶部") &&
		!strings.Contains(empty, "<button"),
		"F14 容器空态=一句说明 + 指路文案，不自带主操作按钮（4.12 / 4.1 第 5 条）",
		"空容器会被当成页面坏了；或空态又长出一枚按钮，与列表顶部那枚重复")

	// ── 4.4.1：左栏四段齐全（① 快速访问 ② 文件夹树 ③ 标签 ④ 底部固定）──
	//
	// 只做①不做②③，等于"骨架搭好了但导航半残"：用户点不到文件夹与标签，
	// 而这两项是 5.15.1 / 5.15.2 已交付后端能力的唯一前端入口。
	check(strings.Contains(side, "/api/folders/tree") && strings.Contains(side, "/api/tags"),
		"F15 左栏②文件夹树与③标签接上真实端点（5.15.1 / 5.15.2）",
		"未接端点：左栏只有静态占位")
	check(strings.Contains(side, "noteCount"),
		"F16 树与标签都显示笔记数（4.4.1 / 5.15.2）",
		"缺 noteCount")
	// 【第四十四轮 · 判据换锚】底部段里的"写作热图"在 M3 第 5 批就不再是文字，
	// 改成了挂 `WritingStatsPanel` 组件（真正画热图）。判据仍按字面找那四个字，
	// 而它只剩在注释里 —— stripComments 之后一个字都不剩，于是长期假红。
	// 钉组件本身：文字可以被改写，组件不会凭空出现。
	check(strings.Contains(side, "side-foot") && strings.Contains(side, "WritingStatsPanel"),
		"F17 ④底部固定段：写作热图迷你 + 设置（4.4.1）",
		"底部段缺失")

	// ── 选中文件夹 / 标签必须真的收窄列表 ──
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	sh := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	check(strings.Contains(lv, "folderId") && strings.Contains(lv, "tagId") &&
		strings.Contains(lv, "p.set('folderId'"),
		"F18 列表按 folderId / tagId 收窄（服务端过滤，6.2）",
		"不传参数：点了文件夹列表纹丝不动")
	check(strings.Contains(lv, "setScope") && strings.Contains(sh, "setScope"),
		"F19 左栏选中经 AppShell 转发到列表（4.4.1）",
		"事件未接通")
	check(strings.Contains(lv, "setListContext"),
		"F20 收窄时同步 listContext（4.10：Ctrl+K 的 chip 默认值）",
		"不同步会导致搜索范围与列表不一致")

	// ── 【第二轮审查补录】4.4.1 中间栏顶部第②行：排序下拉 ──
	//
	// 后端 sort / order 白名单早已就绪（6.2），缺的是前端入口 —— 没有入口，
	// "创建时间""标题"两种排法在界面上无处可点。
	for _, k := range []string{"updated", "created", "title"} {
		if !strings.Contains(lv, k) {
			check(false, "F21 排序三键齐全（4.4.1：修改时间 / 创建时间 / 标题）", "缺少 "+k)
			return
		}
	}
	check(true, "F21 排序三键齐全（4.4.1：修改时间 / 创建时间 / 标题）", "")
	check(strings.Contains(lv, "sortOrder") && strings.Contains(lv, "'asc'"),
		"F22 升降序可切（4.4.1：每项支持升序 / 降序）",
		"只能降序：order 参数永远发不出去")
	check(strings.Contains(lv, "order") && strings.Contains(lv, "sortKey"),
		"F23 排序真的作为参数发出（6.2 的 sort / order）",
		"状态有了但没进请求：切了排序列表纹丝不动")

	// ── 【第二轮审查补录】4.4.4 验收 C①：切换视图时编辑器保持挂载 ──
	check(strings.Contains(sh, "KeepAlive"),
		"F24 右侧容器用 KeepAlive 保持视图挂载（4.4.4 C①）",
		"不用 KeepAlive：切一次视图草稿与光标全丢")
	check(strings.Contains(ev, "onDeactivated") && strings.Contains(ev, "flushOnLeave"),
		"F25 停用时同样 flush 保存（KeepAlive 下 onBeforeUnmount 不触发）",
		"加了 KeepAlive 却漏了 deactivated 的 flush：切走时改动不进服务端")

	// ── 【第四轮代码审查补录】4.6 z-index 分档：内容 0 / 吸顶 10 / 抽屉 100 / 模态 1000 / Toast 1100 ──
	//
	// 原实现把 Toast 写在 200、冲突弹窗写在 100、升级告警写在 300 —— 结果是
	// **Toast 被模态与右键菜单盖住**（4.12 的全局反馈看不见），冲突弹窗与抽屉
	// 同档（100），胜负取决于 DOM 顺序。这是"写了但写错档"的典型。
	app := stripComments(readFile(filepath.Join(root, "web/src/App.vue")))
	cd := stripComments(readFile(filepath.Join(root, "web/src/components/ConflictDialog.vue")))
	pk := stripComments(readFile(filepath.Join(root, "web/src/components/PickerDialog.vue")))
	check(strings.Contains(app, "z-index: var(--z-toast, 1100)"),
		"F26 Toast 在 1100 档（4.6：Toast 必须是最上层）",
		"Toast 被盖住等于 4.12 的全局反馈失效")
	check(strings.Contains(cd, "z-index: var(--z-modal, 1000)"),
		"F27 冲突弹窗在 1000 档（4.6：模态 1000）",
		"弹窗被抽屉 / 浮层盖住时用户看不到 409")
	check(strings.Contains(app, "z-index: var(--z-modal, 1000)"),
		"F28 升级告警模态在 1000 档（4.6）",
		"")
	check(strings.Contains(pk, "z-index: var(--z-modal, 1000)"),
		"F29 目标选择对话框在 1000 档（4.6）",
		"")
	// 顺带钉住：档位令牌本身必须存在，否则上面的 var() 会全部回落。
	tk := stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css")))
	check(strings.Contains(tk, "--z-sticky: 10") && strings.Contains(tk, "--z-drawer: 100") &&
		strings.Contains(tk, "--z-modal: 1000") && strings.Contains(tk, "--z-toast: 1100"),
		"F30 4.6 的四级 z-index 令牌齐全（吸顶 10 / 抽屉 100 / 模态 1000 / Toast 1100）",
		"令牌缺失会让所有 var() 静默回落到默认值")

	// ── 【第八轮实机测试补录】用户报的三项 UI 问题（折叠按钮 / 第三列宽度控制 / 整体响应式）──
	//
	// 本轮三个现象各有独立根因，且都不是"样式没写"而是"写错了位置 / 判错了依据"。
	// 实测证据在 scripts/ui/probe.mjs（CDP + setDeviceMetricsOverride 七档视口
	// 盒模型探针），下面每条钉住的是**实现手段**——换一种写法蒙混不过去。

	// F31：窄屏抽屉必须有打开入口。
	//
	// 原实现抽屉做得齐全（遮罩 + translateX(-100%) + pinned 记忆），却**没有
	// 任何打开入口**：≤1080px 时侧边栏 translated 到屏外，用户点不到导航，
	// 整体不可用。抽屉不是"有就行的"，要有呼出它的把手。
	//
	// 钉 `class="list-burger"`（带引号的属性）而不是裸类名：CSS 里也有
	// `.list-burger` 规则，只删模板按钮、留样式，裸类名判据会假绿
	//（第六轮教训：判据要钉到元素本身）。
	check(strings.Contains(lv, `class="list-burger"`) && strings.Contains(lv, "gnote:open-sidebar") &&
		strings.Contains(lv, `@click="openSidebar"`),
		"F31 窄屏抽屉有打开入口：列表栏汉堡按钮派发 gnote:open-sidebar（4.4.4）",
		"抽屉做好了却没有入口：≤1080px 时导航整体失效")

	// F32：抽屉要能 Esc 关。
	//
	// 4.13「键盘可达」：模态 / 抽屉类浮层必须能用键盘关闭。原实现只能点
	// 遮罩或再点汉堡，键盘用户打开后没有出路。
	check(strings.Contains(shell, "addEventListener('gnote:open-sidebar', onOpenSidebar)") &&
		strings.Contains(shell, "if (e.key === 'Escape' && drawerOpen.value)"),
		"F32 抽屉可 Esc 关闭（AppShell 监听 keydown，4.13 键盘可达）",
		"打开后只能点鼠标：键盘用户没有关抽屉的出路")

	// F33：三个 position:fixed 浮层必须 Teleport 到 body。
	//
	// 本轮实测的真 bug：≤1080px 时 .shell-side 有 transform: translateX(-100%)，
	// 变换祖先**篡夺**了后代 fixed 元素的包含块 —— 900px 视口下删除对话框
	// 实测 left = -264（整个跑到屏幕外），而构建 / 类型检查 / 单元测试全绿。
	// 浮层逃逸变换与滚动祖先的标准解法就是 Teleport to="body"。
	cf := stripComments(readFile(filepath.Join(root, "web/src/components/ConfirmDialog.vue")))
	cm := stripComments(readFile(filepath.Join(root, "web/src/components/ContextMenu.vue")))
	check(strings.Contains(cf, "<Teleport to=\"body\">") &&
		strings.Contains(cm, "<Teleport to=\"body\">") &&
		strings.Contains(pk, "<Teleport to=\"body\">"),
		"F33 三个 fixed 浮层 Teleport 到 body（变换祖先不篡夺包含块）",
		"浮层留在 .shell-side 内会被 translateX 篡夺包含块，定位到屏幕外")

	// F34：折叠按钮归位到侧边栏自己的标题行。
	//
	// 原实现把按钮 position:absolute 挂在 .shell-side **外沿**
	//（right:-1px + translateX(100%)）：展开态按钮与侧边栏之间留下 17px
	// 空白，还遮挡第二列 19px。按钮是侧边栏自己的控件，就该在它的标题行里。
	//
	// 同 F31：钉带引号的 class 属性（模板）而非裸类名（CSS 里也有）。
	check(strings.Contains(side, `class="side-collapse"`) && strings.Contains(side, "emit('toggle-collapse')") &&
		strings.Contains(side, "side-head"),
		"F34 折叠按钮在侧边栏标题行内（side-head + side-collapse）",
		"按钮挂到栏外沿：与侧边栏留空白、遮挡第二列")

	// F35：SidebarNav 必须真的 import ConfirmDialog。
	//
	// 本轮实测的真 bug：模板里用了 <ConfirmDialog> 却从未 import —— Vue
	// 生产构建把它当**原生自定义元素**渲染（<confirmdialog> 空元素），
	// 不报错、构建通过、typecheck 全绿，但删除文件夹 / 标签的确认对话框
	// **完全不弹**。这类"静默降级"只有钉住 import 本身才防得住。
	check(strings.Contains(side, "import ConfirmDialog from './ConfirmDialog.vue'"),
		"F35 SidebarNav import 了 ConfirmDialog（防生产构建静默降级）",
		"未 import 的组件被渲染成原生自定义元素，功能全失且无任何报错")

	// F36：右侧面板基础态为底部抽屉（4.4.2.5 形态行原文"移动端为底部抽屉"）。
	//
	// 原实现窄屏下仍是右侧覆盖层：390px 手机上 320px 面板盖掉正文 82%，
	// 只剩 70px 缝。方案书对移动端面板形态写的是底部抽屉（iOS sheet /
	// Android bottom sheet 同款），与侧边栏窄屏抽屉形态一致（4.4.4）。
	//
	// 【M3 第 4 批 · 移动优先】底部抽屉改为**基础态**（`position: fixed` +
	// `bottom: 0` 落在所有 @media 之外），≥841px 才升级为右侧停靠形态 ——
	// 与旧写法（把抽屉规则塞进 max-width:840 块）等价，且断点体系统一。
	evCss := stripCssComments(ev)
	evBase := stripMedia(evCss)
	check(strings.Contains(evBase, ".panel") && strings.Contains(evBase, "position: fixed") &&
		strings.Contains(evBase, "bottom: 0"),
		"F36 基础态右侧面板为底部抽屉（4.4.2.5：移动端为底部抽屉）",
		"窄屏右侧覆盖层会盖掉正文 82%，底部抽屉才是方案书规格")

	// ── F37：新建即编辑（`?mode=edit`）的声明与消费位置 ──────────────
	//
	// 实测抓到的真 bug：`consumeEditIntent()` 被调用两处（onMounted 与换篇分支）
	// 却**从未定义** —— tsc 不覆盖 .vue、Vite 不做类型检查，构建与 typecheck
	// 全绿，运行期一进"新建"流程就 `ReferenceError`，`?mode=edit` 永不生效：
	// 用户新建完仍停在**空白预览态**，还得再点一次「编辑」才写得进去。
	// 同类"用了却没声明"已踩三次（`activeLineTimer` / `emit` / 本次）。
	//
	// 同时钉**消费位置**：初值必须在 `watch(mode…)` 注册之前落到 `mode`，
	// 否则会与 onMounted 里那次 `buildEditor()` 叠成"建了又拆再建"。
	//
	// 锚点用 `watch(mode,`（带逗号）而不是 `watch(mode`：本文件的 `/** */`
	// 块注释里多处复述"必须在 watch(mode) 注册之前"（本仓的 stripComments 只剥
	// `//` 与 HTML 注释，**不剥块注释**），裸串会把注释里的那处当成真代码，
	// 索引落在赋值之前 → 判据恒红。
	evDecl := strings.Index(ev, "function consumeEditIntent(): void {")
	evAssign := strings.Index(ev, "route.query.mode === NEW_NOTE_EDIT_QUERY")
	evWatch := strings.Index(ev, "watch(mode,")
	check(evDecl >= 0 && strings.Count(ev, "consumeEditIntent()") >= 2 &&
		evAssign >= 0 && evWatch > evAssign,
		"F37 新建即编辑：consumeEditIntent 有定义，且 ?mode=edit 的初值消费早于 watch(mode) 注册",
		"只调用不定义 → 运行期 ReferenceError、?mode=edit 永久失效；或消费晚于 watch 注册 → 建了又拆再建")

	// ── F38：折叠态不得阉割导航（文件夹 / 标签入口留存 + 可恢复）──────
	//
	// 原实现折叠后只剩快速访问与视图两组图标，文件夹树与标签列表**整体消失**，
	// 且没有任何恢复入口 —— 用户被卡在 56px 图标条里，"折叠"等于"功能少一半"。
	// 层级树压不进 56px 是事实，但**入口**不该消失：点它恢复展开态即可。
	check(strings.Contains(side, `title="文件夹（展开后查看层级）"`) &&
		strings.Contains(side, `title="标签（展开后查看）"`) &&
		strings.Contains(side, "emit('expand')") &&
		strings.Contains(shell, `@expand="collapsed = false"`),
		"F38 折叠态保留文件夹/标签入口且点击可恢复展开（4.4.4：折叠 ≠ 功能阉割）",
		"折叠后入口消失又无恢复路径，用户被卡在图标条里")

	// ── F39：新建笔记入口全应用唯一 ────────────────────────────────
	//
	// 修复前有**三处**入口（中间栏顶部 / 右侧空态 / 欢迎引导），且出现的组合随
	// "是否有笔记 / 当前筛选"变化 —— 新建一篇后另外两处同时消失，用户据此以为
	// "新建失败了"。4.1 第 5 条：一个视图里的主操作只应有一处。
	// 空态与欢迎引导改为**指路文案**（"点击列表顶部的「+」"），不再自带按钮。
	//
	// 【第九轮】三个按钮统一成无背景图标（`.list-icon-btn`），类名从
	// `class="list-new"` 变成 `class="list-icon-btn list-new"`。判据跟着改成
	// **完整 class 属性**（CSS 里的 `.list-new {` 不会误满足，F39 原有牙口不变）。
	lvCode := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	wgCode := stripComments(readFile(filepath.Join(root, "web/src/components/WelcomeGuide.vue")))
	check(strings.Count(lvCode, `class="list-icon-btn list-new"`) == 1 &&
		!strings.Contains(empty, "<button") && !strings.Contains(wgCode, "<button"),
		"F39 新建笔记入口全应用唯一：中间栏顶部常驻一枚，空态/欢迎引导只指路不放按钮（4.1 第 5 条）",
		"存在第二处新建入口：其出现条件随数据变化，会让用户以为新建失败")
}

// partT：【第十四轮代码审查补录】SFC 块结构守卫 + 图标按钮语义。
//
// 本轮发现的是两种**新形态**：
//
//	① 代码写在 Vue SFC 的 `<style>` **之后**（不在任何块内）——它在文件里、看着
//	   像实现了，但 SFC 编译器根本不解析它，等于没写。第 11 轮是"JS 在、CSS 不在"
//	   （跨文件），本轮是"代码在、位置不对"（跨块）。
//	② 图标按钮只有"×"这类符号文本，无 `aria-label`（4.13「语义」）。
func partT(root string) {
	// ── T1/T2：SFC 块外不得残留代码 ────────────────────────────────
	//
	// 这条对**所有** .vue 做全量扫描，是通用守卫：下次再有人把代码写到
	// `</style>` 之后，跑脚本就过不去。
	orphans := []string{}
	for _, f := range []string{
		"web/src/App.vue",
		"web/src/components/AppShell.vue",
		"web/src/components/ConnectionBar.vue",
		"web/src/components/ConfirmDialog.vue",
		"web/src/components/ConflictDialog.vue",
		"web/src/components/ContextMenu.vue",
		"web/src/components/FilterChip.vue",
		"web/src/components/FloatingToolbar.vue",
		"web/src/components/InfoPanel.vue",
		"web/src/components/NoteCard.vue",
		"web/src/components/NotePreview.vue",
		"web/src/components/PickerDialog.vue",
		"web/src/components/PropertyPanel.vue",
		"web/src/components/SearchPanel.vue",
		"web/src/components/SidebarNav.vue",
		"web/src/components/WelcomeGuide.vue",
		"web/src/views/NoteEditorView.vue",
		"web/src/views/NoteListView.vue",
		"web/src/views/NoteStubView.vue",
		"web/src/views/EmptyView.vue",
		"web/src/views/HomeView.vue",
		"web/src/views/LoginView.vue",
		"web/src/views/SetupView.vue",
		"web/src/views/ChangePasswordView.vue",
	} {
		src := readFile(filepath.Join(root, f))
		last := 0
		for _, tag := range []string{"</style>", "</script>", "</template>"} {
			if i := strings.LastIndex(src, tag); i >= 0 {
				if e := i + len(tag); e > last {
					last = e
				}
			}
		}
		if strings.TrimSpace(src[last:]) != "" {
			orphans = append(orphans, f)
		}
	}
	check(len(orphans) == 0,
		"T1 所有 SFC 在最后一个块标签之后没有残留代码（异常清单："+strings.Join(orphans, ", ")+"）",
		"写在 </style> 之后的代码不属任何块，SFC 编译器不解析 —— 在文件里但等于没写")

	shell := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	check(strings.Contains(shell, "onBeforeUnmount(() => {") &&
		strings.Contains(shell, "removeEventListener('gnote:open-folder'"),
		"T2 AppShell 卸载时移除 window 上的 'gnote:open-folder' 监听器",
		"监听器挂 window 上不随组件消失，热更新/重建时会重复注册")

	// ── T3：Toast 关闭按钮必须有 aria-label ────────────────────────
	app := stripComments(readFile(filepath.Join(root, "web/src/App.vue")))
	check(strings.Contains(app, `aria-label="关闭提示"`),
		"T3 Toast 关闭按钮有 aria-label（4.13「语义」：图标按钮必须有 aria-label）",
		"按钮内容是乘号字符，读屏无从知道它是关闭")
}

// partV：【测试覆盖审查补录】4.6 设计令牌的**深 / 浅 / 跟随系统三态**。
//
// 15.4 的 M3.1 实现范围里明确写了「4.6（设计令牌落地：`web/src/styles/tokens.css`
// 的深/浅/跟随系统三态）」，但脚本此前只钉了 z-index 那四个令牌（F30），
// **没有钉三态本身**——也就是说"深色主题整块被删掉"不会有任何一个判据变红。
//
// 这是覆盖审查的典型缺口：范围里写了，实现也做了，但没有任何断言看着它。
func partV(root string) {
	// 【第四十四轮】`stripComments` 只剥 `<!-- -->` 与 `//` **行**注释 —— 那是为
	// Vue/TS 写的。CSS 用的是 `/* */`，而 tokens.css 里的块注释极密（每个主题块
	// 前面一整段取值理由），不剥干净会出现两种假判据：
	//   · 正向：注释里写着 `--c-text:` → 计数被判成"这个主题块存在"（假绿）；
	//   · 反向：`--c-outline: #59636e;   /* 6.1:1 */` 按 `;` 切开后，第二段的名字
	//     变成 `/* 6.1:1 vs #ffffff */ --c-outline-active`，不以 `--` 开头
	//     → 被判成"主题块里有非变量声明"（假红，就是这次踩到的）。
	// 所以先剥 CSS 块注释，再做任何逐声明判断。
	tk := stripCssComments(stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css"))))

	// 浅色是默认值（写在 :root 里），深色靠 data-theme 覆盖。
	check(regexp.MustCompile(`(?m)^\s*--c-text\s*:`).MatchString(tk) &&
		strings.Contains(tk, "--c-surface:") && strings.Contains(tk, "--c-bg:"),
		"V1 浅色主题令牌定义在 :root（4.6 默认态）",
		"")
	// 【第四十四轮 · 判据换锚】原判据钉 `:root[data-theme='dark']` —— 那是
	// "浅 / 深两套主题"时代的写法。第二十轮起改为**六套具体主题**
	// （paper / graphite / sand / graphite-dark / midnight / espresso），
	// 根元素上只出现**已解析的具体 id**，"跟随系统"降级为用户设置。
	//
	// 判据守的实质没变：深色不是"另写一套样式"，而是同一批**变量**的覆盖。
	// 故改为钉"每个非默认主题各一个属性块，且块里只出现自定义属性"——
	// 一旦有人在主题块里写 `background: #fff` 之类，非变量属性不会随主题切换，
	// 且没有任何报错（这正是"主题切换只能改一半"的症状）。
	themeIDs := []string{"graphite", "sand", "graphite-dark", "midnight", "espresso"}
	themeOK := true
	for _, id := range themeIDs {
		body := cssBlock(tk, ":root[data-theme='"+id+"']")
		if strings.TrimSpace(body) == "" {
			themeOK = false
			break
		}
		for _, decl := range strings.Split(body, ";") {
			d := strings.TrimSpace(decl)
			if d == "" {
				continue
			}
			name := strings.TrimSpace(strings.SplitN(d, ":", 2)[0])
			// color-scheme 是**规范允许**的非自定义属性（原生控件配色），
			// 其余一律必须是 `--*`。
			if !strings.HasPrefix(name, "--") && name != "color-scheme" {
				themeOK = false
				break
			}
		}
		if !themeOK {
			break
		}
	}
	check(themeOK,
		"V2 主题是同一批变量的覆盖块（六套各一块，块内只有自定义属性）（4.6「主题一行」）",
		"主题块里出现非变量声明：那一处不随主题切换，且没有任何报错")
	// 【第四十四轮 · 判据反转】原判据要求 tokens.css 里必须有
	// `@media (prefers-color-scheme: dark)`。第二十轮的主题契约把这条**明令禁止**
	// 了（禁令原文写在 tokens.css 文件头与设计书 4.6）：同一份深色值会有两处定义，
	// 改一处漏一处没有任何机制能兜住。跟随系统改为**用户设置**，由 theme.ts 在
	// 运行时用 `matchMedia` 解析成具体主题 id 再写 `data-theme`。
	//
	// 所以判据反转：媒体查询必须**不存在**，`matchMedia` 必须存在。
	// 首屏免闪白由 index.html 的内联脚本保证（check_p 的 P4 另有一条）。
	th := stripComments(readFile(filepath.Join(root, "web/src/theme.ts")))
	check(!strings.Contains(tk, "@media (prefers-color-scheme") &&
		strings.Contains(th, "matchMedia"),
		"V3 跟随系统由 theme.ts 运行时解析，令牌文件里不得再抄第二份深色（4.6 禁令）",
		"媒体查询里抄一份深色值 = 两份真源；缺 matchMedia 则改系统外观时页面不跟随")
	// 三态必须覆盖同一批令牌，否则某个态下会有变量回落。
	check(strings.Count(tk, "--c-text:") >= 3 && strings.Count(tk, "--c-bg:") >= 3,
		"V4 三个主题块覆盖同一批语义色（深 / 浅 / 跟随系统）",
		"少一个态会让该态下的组件回落到兜底色")
	check(strings.Contains(tk, "prefers-reduced-motion"),
		"V5 prefers-reduced-motion 已响应（4.6 / 4.13）",
		"")
}

// mqBlock 返回某个 @media 规则块的文本（按花括号深度配对取第一个匹配）。
//
// 为什么不能只 `strings.Contains(src, query)`：判据必须钉在**块内容**上。
// "文件里有 `@media (min-width: 1081px)` 这串字"是完全不设防的 —— 把块里的
// 规则全删掉，文件里那串查询串还在，判据照样全绿。
func mqBlock(src, query string) string {
	k := strings.Index(src, query)
	if k < 0 {
		return ""
	}
	rest := src[k:]
	open := strings.Index(rest, "{")
	if open < 0 {
		return ""
	}
	rest = rest[open+1:]
	depth := 1
	for j := 0; j < len(rest); j++ {
		switch rest[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:j]
			}
		}
	}
	return rest
}

// partW：【第九轮 UI 修复】布局性能（固定画布 + 纯平移）、信息面板不丢、
// 列表图标按钮 / 菜单 hover、刷新不闪、"新建编辑 / 打开预览"、大纲识别、
// 左栏计数刷新。
//
// 这一组判据存在的理由是**上一轮的教训**：源码级"这里有段逻辑"能全绿，功能
// 却可以是坏的（M3.5 的 14 项手工项一实跑就暴露 3 个 P0）。故这里每条都钉
// **具体实现手段**（哪个变量、哪条 transform、哪个守卫），配合 acc-ui9.mjs 的
// CDP 实测几何互为印证 —— 单靠一边都不够。
func partW(root string) {
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	sh := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	side := stripComments(readFile(filepath.Join(root, "web/src/components/SidebarNav.vue")))

	// ── W1~W4：桌面档固定画布 + 纯平移（4.14.4）──────────────────────
	//
	// 用户实测：「折叠第一栏时第三栏整体变宽，然后重排重绘」。原因是 1081–1439
	// 这一档当时仍是弹性布局，折叠改的是 `flex-basis`（240 → 56），于是三栏
	// 重新分配宽度 —— 第三栏（CM6 + 预览）的**布局宽度真的变了**。
	// 修法：把原先只在 ≥1440 生效的"固定画布"下移到整个桌面档。
	desk := mqBlock(sh, "@media (min-width: 1081px)")
	//
	// 【第十三轮 · 判据换锚】原先钉 `--rail-shift-max: 560px`，但那个变量随重构
	// 移到了基础态 `.shell` 上（1081 块外），判据因此假红。**固定画布的本质**
	// 不是某个变量写在哪，而是"三栏在桌面档全部绝对定位、定宽、折叠只平移"，
	// 故改钉这四件事本身。
	check(len(desk) > 0 &&
		strings.Contains(desk, ".shell-side") && strings.Contains(desk, "position: absolute") &&
		strings.Contains(desk, ".shell-mid") && strings.Contains(desk, "width: 320px") &&
		strings.Contains(desk, "transform: translateX(var(--rail-shift, 0px))") &&
		strings.Contains(desk, "width: 100%"),
		"W1 桌面档固定画布：三栏绝对定位定宽，第三栏折叠只改 --rail-shift（4.14.4）",
		"1081 块里缺绝对定位 / 定宽 / 平移 —— 折叠会退回 flex 重排")
	//
	// 【M3 第 4 批 · UI 修复】W2 由"宽度恒为 --note-base + 居中补偿"改为
	// "宽度 = min(舒适宽度, 可见宽)、位置恒居左"。
	//
	// 旧口径的代价是：折叠两栏腾出来的那一段宽度**正文永远用不上**（宽度被钉死在
	// 全展开时的可见宽），且折叠后正文跑到"更宽画布"的正中 —— 用户实测反馈
	// "折叠后正文位置不对"。新口径下折叠前后面板都能给得起 800px 时，宽度一次都不
	// 变（仍零重排）；只有"折叠前给不起、折叠后给得起"这一档才重排 —— 那是用户
	// 明确要求的语义，不是缺陷。
	check(strings.Contains(desk,
		"width: min(var(--content-max-width), calc(100% - var(--rail-shift, 0px)))") &&
		strings.Contains(desk, ".shell-main :deep(.body-main.body-full)") &&
		strings.Contains(desk, "width: calc(100% - var(--rail-shift, 0px))"),
		"W2 正文列宽度 = min(舒适宽度, 可见宽)、铺满态 = 可见宽，位置恒居左（4.14.4）",
		"宽度钉死成旧的 --note-base：折叠腾出的宽度用不上；做居中补偿：折叠后正文跑到画布正中")
	//
	// 【第十二轮】W2b：窄宽模式的**左移量** = max(0, 可见宽 − 面板预留 − 舒适宽)。
	//
	// 语义：正文右缘正好贴住信息面板左缘（面板展开时不遮正文）；放不下就靠最左。
	// 预留必须是**常量**（不随面板开合变化），否则开合面板时正文会左右跳。
	// 铺满态 / 分屏态必须显式归零 —— 那两档的前提"窄宽且未占满"已不成立。
	// 【第四十四轮 · 判据去字面值】原判据钉 `--panel-reserve: 348px` 这个**字面值**，
	// 而它后来改成常量表达式 `calc(320px + var(--tap-min))`（= 368，随触摸目标
	// 48px 走）—— 值一改，判据就假红，而它守的那件事（预留必须是常量、不随面板
	// 开合变化）一个字没变。这正是"逐字相等必假红"的典型。
	//
	// 改为钉**形态**：预留由 320（面板）+ 触摸目标组成，且**不引用**任何面板开合
	// 状态（`--panel-open` / `panelVisible` / `infoOpen` 之类）。
	reserve := ""
	if m := regexp.MustCompile(`--panel-reserve:\s*([^;]+);`).FindStringSubmatch(desk); m != nil {
		reserve = strings.TrimSpace(m[1])
	}
	check(strings.Contains(reserve, "320px") && strings.Contains(reserve, "--tap-min") &&
		!strings.Contains(reserve, "panel-open") && !strings.Contains(reserve, "info-open") &&
		strings.Contains(desk,
			"calc(100% - var(--rail-shift, 0px) - var(--panel-reserve, 0px) - var(--content-max-width))") &&
		strings.Contains(desk, "margin-left: 0"),
		"W2b 窄宽模式左移 max(0, 可见宽 − 面板预留 − 舒适宽)；预留为常量、铺满 / 分屏归零（4.14.4）",
		"缺左移：面板展开必然遮住正文；按面板是否展开来算：开合面板时正文左右跳")
	//
	// 【第十二轮】W14：条内补偿**只走 transform**，不得用 padding / width。
	//
	// padding-right 是布局属性：每折叠一次三条 bar 各自重排一次，而盒子平移是
	// 合成的、瞬时完成的 → 错开一帧就是用户实测的"变宽后抖动 / 重影"。
	//
	// 【第十三轮 · 否定式精确化】原来直接断言"整块里不得出现 padding-right:
	// rail-shift"，而**分屏例外**合法地用了它（分屏要按比例瓜分可见宽，只能
	// 靠布局属性），于是判据误伤。改为：出现时它的宿主规则必须是分屏那一条。
	//
	// 为什么用**逐个匹配**而不是 `strings.Index` 取第一处：1081 块里的注释
	// （"旧写法是给三条 bar 加 padding-right…"）同样含这个串，取第一处会命中
	// 注释、永远判红。故每处匹配都要能证明自己的宿主是分屏那条规则。
	//
	// 两道过滤，缺一不可：
	//   ① `(?m)^\s+padding-right:` —— 只要**行首缩进后紧跟属性**的声明形态。
	//      1081 块的注释里复述过旧写法（"给三条 bar 加 `padding-right: …`"，
	//      带反引号、不在行首），不过滤会把它当成真实声明；
	//   ② 命中处的前文必须是分屏那条规则 —— 分屏是唯一合法的例外。
	padOK := true
	padRe := regexp.MustCompile(`(?m)^\s+padding-right:\s*var\(--rail-shift`)
	for _, loc := range padRe.FindAllStringIndex(desk, -1) {
		from := loc[0] - 240
		if from < 0 {
			from = 0
		}
		if !strings.Contains(desk[from:loc[0]], "split-pane") {
			padOK = false
		}
	}
	check(strings.Contains(desk, ".shell-main :deep(.tb-row)") &&
		strings.Contains(desk, "translateX(calc(-0.5 * var(--rail-shift, 0px)))") &&
		strings.Contains(desk, ".shell-main :deep(.title-right)") &&
		strings.Contains(desk, "translateX(calc(-1 * var(--rail-shift, 0px))") &&
		padOK,
		"W14 标题栏 / 工具栏 / 状态栏的折叠补偿走 transform，不用 padding（分屏例外除外）",
		"padding-right 是布局属性：折叠时三条 bar 各重排一次，与盒子平移错开一帧 → 抖动 / 重影")
	// 折叠带 160ms transform 过渡：瞬时跳变会被读成"闪了一下"。
	// 它安全的前提是 W14（全程只有 transform 在动，没有宽度 / padding 参与）。
	check(strings.Contains(desk, "transition: transform 160ms"),
		"W14b 折叠走 160ms transform 过渡（不是瞬时跳变，也不碰宽度）",
		"瞬时跳变被读成闪烁；改成过渡宽度 / padding 则每帧重排，正是第 22 条砍掉的形态")
	//
	// ── 【第十三轮】W16：流内元素**不得依赖盒子右缘** ──────────────────
	//
	// 第三栏盒子比可见区宽出 `--rail-shift`（4.14.4 固定画布），盒子右缘那一段
	// 在屏幕外。于是任何"被 flex 推到行末"的流内元素都会偏出屏幕：
	//   · 预览态标题 `flex: 1` 撑满整行 → 把「预览中（只读）」顶到行末；
	//   · 状态栏 `space-between`（右段已绝对定位脱离流）→ 把「已保存」顶到行末。
	//
	// 这两条都是"改一个 CSS 属性就能复现、且只在特定折叠状态下可见"的错位，
	// 人工回归极容易漏，故钉在源码级。
	//
	// 【第十三轮 · 否定式限定作用域】原来断言"NoteEditorView 全文不得出现
	// space-between"，但别的容器（与折叠无关）用它完全合法，而且 m31 的
	// stripComments **不剥 `/* */` 块注释** —— 注释里复述"原来用了
	// space-between"也会被算进来（第 47 条踩过同一个坑）。改判 `.statusbar`
	// 规则块本身。
	// 判据写成**声明形态的正则**（`justify-content:` + 值）：注释里提到的
	// `` `space-between` `` 带反引号、且不带属性名，不会被误匹配。
	// `.statusbar` 也要锚行首：全文第一处出现是 `.editor-focus .statusbar`
	// （聚焦态的隐藏规则），取它会拿到一条与布局无关的声明块。
	sbBlock := cssBlock(ev, "\n.statusbar")
	// `.title-text` 同样要锚在行首：媒体查询里还有一条缩进的
	// `.title-input, .title-text { max-width: 768px }`（见 m33 H6 的同一处修正）。
	check(strings.Contains(cssBlock(ev, "\n.title-text"), "flex: 0 1 auto") &&
		!regexp.MustCompile(`justify-content:\s*space-between`).MatchString(sbBlock) &&
		regexp.MustCompile(`justify-content:\s*flex-start`).MatchString(sbBlock),
		"W16 流内元素不依赖盒子右缘：预览态标题 flex:0 1 auto、状态栏不用 space-between",
		"标题 flex:1 会把「预览中（只读）」顶到盒子右缘；space-between 会把「已保存」顶出去 —— 折叠态必然偏出屏幕")

	// 【第十二轮】W15：选区浮层**持续跟随锚点**（取代第十一轮的"重测一次"）。
	check(strings.Contains(ev, "function requestAnchor()") &&
		strings.Contains(ev, "anchorRaf = requestAnimationFrame(tick)") &&
		strings.Contains(ev, "anchorUntil = performance.now()"),
		"W15 选区浮层可见期间持续跟随锚点（有界 rAF 循环，非一次性重测）",
		"只在信号到来时重测一次：160ms 过渡中途的那一帧会被抓成最终位置，浮层仍偏离")
	check(strings.Contains(desk, ".panel-zone") &&
		strings.Contains(desk, "transform: translateX(calc(-1 * var(--rail-shift, 0px)))"),
		"W3 面板停靠区反向平移贴可见区右缘（折叠后不推出屏幕）",
		"缺反向平移：.panel-zone 的 right:0 相对宽盒子，折叠后面板落在屏幕外")
	check(strings.Contains(desk, ".shell-collapsed .shell-side") &&
		strings.Contains(desk, "clip-path: inset(0 184px 0 0)"),
		"W4 左栏折叠用 clip-path 裁剪而非改宽度（裁剪不进布局，零重排）",
		"折叠若改 width/flex-basis，会触发三栏重新分配宽度")
	check(!strings.Contains(sh, "@media (min-width: 1440px)") &&
		!strings.Contains(ev, "@media (min-width: 1440px)"),
		"W5 挤压式不复活：任何宽度下都不许让面板入流改正文宽度（4.4.2.5 现口径）",
		"≥1440px 挤压块回来了 —— 开合面板会让正文列宽度真的变化（实测 1600 下 1576→1228）")

	// ── W5b：铺满态（全屏预览）**不得再给内容列加上限** ────────────────
	//
	// 可见宽由 `.body-main` 的 `width: var(--note-base)` 独占表达，铺满只需摘掉
	// 内容列的 800px 上限。
	//
	// 这里原先是 `max-width: var(--note-visible)`，而 `--note-visible` 的值是
	// `calc(100% - 536px)` —— **自定义属性里的百分比在使用处的包含块上解析**：
	// 用在 `.body-main` 上得 1040（对），再往下用在 `.np-body` 上时包含块已经变成
	// `.body-main`，1040 − 536 = **504**，比窄栏的 800 还窄（第九轮实测抓到）。
	// 故判据要钉"没有上限"，不是"等于某个派生变量"。
	check(strings.Contains(desk, ".shell-main :deep(.np-body:not(.narrow)) { max-width: none; }"),
		"W5b 铺满态不加内容列上限（可见宽由 .body-main 独占表达，避免百分比二次扣减 504）",
		"写成 max-width: var(--note-visible) 会让铺满态只有 504px（百分比在使用处二次扣减）；漏掉这条则铺满被 800px 钳住")

	// ── W6：第二栏顶部三枚按钮统一为无背景图标 ────────────────────────	//
	// 三枚按钮原先各写一套（`.list-btn` / `.list-menu-btn` / 独立的 selectbar
	// 按钮），尺寸与底色不一致，一排看过去像三个不同层级的控件。
	iconBlk := ""
	if i := strings.Index(lv, ".list-icon-btn {"); i >= 0 {
		if e := strings.Index(lv[i:], "}"); e >= 0 {
			iconBlk = lv[i : i+e]
		}
	}
	// 【第四十四轮 · 判据去字面值 + 去精确计数】
	//
	// ① `strings.Count(...) == 3` 是"逐字相等"的变种：第四十一轮给容器上下文加了
	//    第 4 枚（「从模板」），计数断言立刻过期、长期假红，而它守的实质（三枚**语义**
	//    按钮同规格）一点没坏。
	// ② `width: 28px` 也过期了 —— M3 第 4 批把触摸目标统一到 `--tap-min`（48px，
	//    与 P137 同源）。钉字面值等于把"可点区域够大"这件事反向钉死。
	//
	// 改为钉**角色 + 规格**：新建 / 多选 / 菜单三枚必须都挂 `.list-icon-btn`，
	// 且该规则必须是"无底无边框 + 触摸目标尺寸"。
	check(iconBlk != "" &&
		strings.Contains(lv, "list-icon-btn list-new") &&
		strings.Contains(lv, "list-icon-btn list-select-toggle") &&
		strings.Contains(lv, "list-icon-btn list-menu-btn") &&
		strings.Contains(iconBlk, "width: var(--tap-min)") &&
		strings.Contains(iconBlk, "background: transparent") &&
		strings.Contains(iconBlk, "border: 0") &&
		strings.Contains(lv, "ListChecks") && strings.Contains(lv, "SquareCheckBig") &&
		strings.Contains(lv, "Ellipsis"),
		"W6 新建/选择/菜单三枚按钮同规格无背景（触摸目标尺寸 / 透明底 / 无边框），选择态图标切换",
		"三枚按钮未统一到 .list-icon-btn，或选择态/菜单图标缺失（@lucide/vue 里 MoreHorizontal 已改名 Ellipsis）")

	// ── W7：一级项展开二级（向右级联）────────────────────────────────
	//
	// 原实现必须点一下才展开。而组名旁带「›」箭头本身就是"可展开"的暗示，
	// 行业口径（原生菜单 / Notion / Bear）都是悬停即展开。
	// 必须同时钉 `@mouseleave` 复位：否则鼠标移出菜单后子面板还开着。
	//
	// 【M3 第 4 批 · UI 修复】子菜单由**手风琴（向下展开）**改为**级联（向右展开）**。
	//
	// 手风琴会改变菜单自身的高度，鼠标位置随之从"组名"跳到别处 —— 悬停态与目标项
	// 一起移动，这就是"抖动"。级联是菜单控件的行业最佳实践（macOS / Windows 原生
	// 菜单、VS Code、Notion、Bear）：子菜单浮在父项右侧，父菜单高度一动不动。
	// 另钉翻转分支：右侧空间不足时必须翻到左边，否则子菜单被视口裁掉一半。
	//
	// 【第五十六轮 · 判据反转】第四轮起这里钉的是 `@mouseenter="barSub = 'sort'"`
	// 这种**裸写状态**的形态。第五十四轮把交互改成三态协作（pointerdown 立标记 /
	// focus 只在非指针交互时展开 / click 认出"本次已由 hover 展开"就保持展开），
	// 三条写状态的处理器换成具名函数 `onSubmenuGroupEnter` / `onSubmenuParentFocus`
	// / `onSubmenuParentClick` —— 旧断言因此恒红。
	//
	// 反转后的判据钉**契约**而不是钉写法：三条输入路径都在（hover / focus / click），
	// 且**反向禁止**裸写 `@focus="barSub = …"` 与 `@mouseenter="barSub = 'sort'"`
	// 复活 —— 它们正是"必须点两下"的成因（pointerdown → focus → enter → click 里，
	// 前两者先置位、click 再当成切换关掉，净效果为零）。
	check(strings.Contains(lv, `@mouseenter="onSubmenuGroupEnter('sort')"`) &&
		strings.Contains(lv, `@mouseenter="onSubmenuGroupEnter('view')"`) &&
		strings.Contains(lv, `@mouseleave="barSub = null"`) &&
		strings.Contains(lv, `@pointerdown="onSubmenuParentDown"`) &&
		strings.Contains(lv, `@focus="onSubmenuParentFocus('sort')"`) &&
		strings.Contains(lv, `@click="onSubmenuParentClick('sort')"`) &&
		strings.Contains(lv, `@click="onSubmenuParentClick('view')"`) &&
		strings.Contains(lv, `'list-menu-parent-open': barSub === 'sort'`) &&
		strings.Contains(lv, `class="list-submenu"`) &&
		strings.Contains(lv, "left: 100%") &&
		strings.Contains(lv, "submenuFlip") &&
		!strings.Contains(lv, `@focus="barSub = `) &&
		!strings.Contains(lv, `@mouseenter="barSub = 'sort'"`),
		"W7 一级菜单项：悬停 / 键盘 / 一次点按都能展开二级，向右级联、空间不足翻左、移出复位",
		"裸 @focus / @mouseenter 写 barSub 会让触屏点一下的净效果为零（要两下）；缺 mouseleave 则移出后子菜单不关")
	// W7b：菜单项名称**不得再拼接当前值**（旧实现是"排序方式  修改时间↓"）。
	// 一行里出现两个名词，用户读不出点它会发生什么；当前值已由子菜单的 ✓ 承担，
	// 再写一遍就是同一信息的第二处真源。
	check(!strings.Contains(lv, "mi-hint") && !strings.Contains(lv, "sortText"),
		"W7b 菜单项名称只写名称本身，不再拼当前值（当前项由子菜单 ✓ 承担）",
		"把当前值拼进菜单项名称 = 同一信息的第二处真源，改一处必漏另一处")

	// ── 【第十一轮】W12：折叠后重测选区坐标（浮层跟着正文走）──────────
	//
	// `selRect` 是 `coordsAtPos()` 的**视口坐标快照**，只在"选区变化"时更新；
	// 折叠只改 transform、选区一个字没动 —— "选区未变则早退"的闸门正好把它
	// 挡住，于是正文左移了、浮层停在旧坐标（用户报的"菜单不跟着正文走，
	// 重新选一段才正常"）。判据两头钉：早退闸门要能绕过（force 参数），
	// rail-shift 变化时要真的调用它。
	check(strings.Contains(ev, "function syncSelectionRect(force = false)") &&
		strings.Contains(ev, "watch(railShiftPx, () => {") &&
		strings.Contains(ev, "syncSelectionRect(true)"),
		"W12 折叠 / 沉浸切换后强制重测选区坐标（浮层跟随正文，不靠重新选一次）",
		"缺 force 参数或 railShiftPx 监听：折叠后选区浮层停在旧坐标")

	// ── 【第四十四轮反转】W13：沉浸模式与"有没有打开笔记"解绑 ──────────
	//
	// 原判据钉的是 `if (!open && zenMode.value) zenMode.value = false` ——
	// "离开笔记就清 zenMode"。它存在的唯一理由是：`zenMode` 只在 `editorOpen`
	// 为真时生效，空态下用户既看不见也无从退出，于是必须清掉，否则下次点「新建」
	// 会看到两栏莫名消失。
	//
	// 第四十四轮把沉浸模式改成**所有场景可用**（用户要求：不能在打开一篇笔记时
	// 才让用），那个"不可见状态"不存在了 —— 那条 watch 反而有害：在沉浸态从
	// 笔记页切到「标签管理」会被无故踢出沉浸模式。
	//
	// 所以判据**反向**：绑定必须消失，且 `shell-zen` 类不得再被 `editorOpen` 门控。
	// 漏改任一处，症状分别是"切个视图就退出沉浸"与"在标签管理里点沉浸什么都不发生"。
	check(!strings.Contains(sh, "if (!open && zenMode.value) zenMode.value = false"),
		"W13 沉浸模式不再随「离开笔记」自动退出（它已是全场景可用的布局状态）",
		"仍保留 editorOpen→清 zenMode 的 watch：沉浸态切到管理视图会被无故踢出")
	check(strings.Contains(sh, "'shell-zen': zenMode,") &&
		!strings.Contains(sh, "'shell-zen': zenMode && editorOpen"),
		"W13b shell-zen 类不再被 editorOpen 门控（全部场景生效）",
		"仍写成 `zenMode && editorOpen`：在管理视图里进沉浸没有效果")

	// ── W8：新建 → 编辑，打开已有 → 预览（两种入口语义分离）──────────
	//
	// KeepAlive 复用实例，`mode` 是组件级状态 —— 上一轮停在编辑态时点另一篇
	// 会**继承编辑态**，用户的预览诉求被吞掉。换篇且没有 `?mode=edit` 必须回预览。
	check(strings.Contains(ev, "if (n !== o && route.query.mode !== NEW_NOTE_EDIT_QUERY) {\n      setMode('preview')"),
		"W8 打开已有笔记强制回预览，只有 ?mode=edit（新建）进编辑",
		"换篇分支缺 setMode('preview')：从编辑态点另一篇会继承编辑态")

	// ── W9：大纲"这篇笔记还没有标题"的真 bug ──────────────────────────
	//
	// 双层根因：
	//   ① 补写 panelContent 时还要求 `&& view`，而 `view` 只在编辑态存在 ——
	//      预览态（默认）下这次补写**永远不执行**；
	//   ② 换篇只 load 正文，没同步 panelContent，大纲停在上篇的内容上。
	//
	// 【第十三轮 · 判据方向修正】这里原先钉的是**两个旧写法本身**
	// （`if (!panelContent.value) …` 只在空时补、`if (outlineVisible.value) …`
	// 换篇时才同步）—— 它们正是第十二轮修掉的两个 bug，判据却要求它们存在。
	// 现改钉修好后的形状：两处都**无条件**写，不判 view、不判空。
	check(strings.Contains(ev, "panelContent.value = currentText()") &&
		!strings.Contains(ev, "if (!panelContent.value) panelContent.value = currentText()") &&
		strings.Contains(ev, "panelContent.value = n.content") &&
		!strings.Contains(ev, "if (outlineVisible.value) panelContent.value = n.content"),
		"W9 大纲：补正文 / 换篇同步都不带守卫（预览态 view 为 null 也要生效）",
		"带守卫会让预览态永不补正文 → 大纲恒显示\"还没有标题\"；换篇不同步则显示上一篇的标题")

	// ── W10：切筛选不闪骨架屏 / 不插"加载中"行（stale-while-revalidate）──
	var reloadBody string
	if i := strings.Index(lv, "function reload(): void {"); i >= 0 {
		if e := strings.Index(lv[i:], "\n}"); e >= 0 {
			reloadBody = lv[i : i+e]
		}
	}
	check(strings.Contains(lv, "const showSkeleton = computed(() => !loadedOnce.value)") &&
		!strings.Contains(reloadBody, "items.value = []") &&
		strings.Contains(reloadBody, "querySeq += 1"),
		"W10 切筛选保留旧列表（stale-while-revalidate）：不清空 items、骨架屏只认 loadedOnce",
		"reload 清空 items/loadedOnce 会让列表闪成骨架屏再长回来（用户报的\"黑影、抖动\"）")
	check(strings.Contains(lv, "if (seq !== querySeq) return"),
		"W11 列表请求有竞态守卫（连点两个筛选不会谁也没写进 items）",
		"缺 querySeq 比对：两次 in-flight 响应乱序落地，列表可能永久为空")

	// ── W12：左栏文件夹计数随数据变更刷新 ─────────────────────────────
	//
	// 根因：`/api/folders/tree` 只在挂载时拉一次，移入笔记后没人通知它重拉 ——
	// 文件夹计数恒为 0。用全局自定义事件（与既有 `gnote:open-folder` 同惯例）
	// 在"数据变了"的三个源头广播，侧栏 120ms 合并后重拉。
	check(strings.Count(lv, "new CustomEvent('gnote:notes-changed')") >= 1 &&
		strings.Count(ev, "new CustomEvent('gnote:notes-changed')") >= 1 &&
		strings.Contains(side, "addEventListener('gnote:notes-changed'") &&
		strings.Contains(side, "removeEventListener('gnote:notes-changed'"),
		"W12 数据变更广播 gnote:notes-changed，侧栏订阅并在卸载时移除（文件夹计数不再恒为 0）",
		"只在挂载时拉一次文件夹树 → 移入笔记后计数不动；或监听器挂在 window 上没移除")
}
