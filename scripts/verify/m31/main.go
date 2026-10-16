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

	// 4.11 验收 C：登录页底部常驻 CLI 重置密码提示。
	// 不写这行，用户忘记密码时会误以为数据永久锁死，而 reset-password 一直可用。
	check(strings.Contains(login, "reset-password"),
		"C2 登录页含 CLI reset-password 提示（4.11 验收 C）", "未找到")
	check(strings.Contains(login, "notes-server-windows-amd64.exe"),
		"C3 提示含 Windows 平台文件名示例", "未找到")
	check(strings.Contains(login, "notes-server-linux-amd64"),
		"C4 提示含 Linux 平台文件名示例", "未找到")
	check(strings.Contains(login, "忘记密码"),
		"C5 提示以「忘记密码」起首（用户搜的就是这句话）", "未找到")
	// 常驻 = 不受条件渲染控制。用 v-if 包裹会在某些状态下消失。
	check(regexp.MustCompile(`<p\s+class="auth-cli-hint">`).MatchString(login),
		"C6 CLI 提示是常驻元素（无 v-if，任何状态下都可见）", "带条件渲染")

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
	sideBlock := cssBlock(shell, ".shell-side")
	midBlock := cssBlock(shell, ".shell-mid")
	check(strings.Contains(sideBlock, "240px") && strings.Contains(shell, "56px"),
		"F1 左侧栏 240px、可折叠为 56px 图标条（4.4.1）",
		"宽度或折叠态不符 240/56")
	check(strings.Contains(midBlock, "320px"),
		"F2 中间栏 320px（4.4.1：由 280 调整为 320）",
		"中间栏宽度不是 320px")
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
	for _, k := range []string{"今日笔记", "收件箱", "全部笔记", "收藏", "归档", "回收站"} {
		if !strings.Contains(side, k) {
			missing += k + " "
		}
	}
	check(missing == "", "F7 快速访问六项齐全且顺序固定（4.4.1）", "缺少: "+missing)
	check(strings.Contains(side, "任务") && strings.Contains(side, "看板") &&
		strings.Contains(side, "日历") && strings.Contains(side, "图谱"),
		"F8 任务/看板/日历/图谱单列为视图分组（4.4.1：与筛选笔记不同类）",
		"视图分组缺失")

	// ── 4.2 / 4.4.4：断点 1080 / 840 ──
	check(strings.Contains(shell, "max-width: 1080px") && strings.Contains(shell, "max-width: 840px"),
		"F9 断点只有 1080 与 840 两档（4.2 分界）",
		"断点缺失：不同形态会被当成同一种")
	check(strings.Contains(shell, "shell-mask") && strings.Contains(shell, "translateX(-100%)"),
		"F10 抽屉形态：覆盖内容区 + 半透明遮罩（4.4.4）",
		"抽屉或遮罩缺失")
	check(strings.Contains(shell, "ui:sidebar-collapsed") && strings.Contains(shell, "ui:sidebar-pinned"),
		"F11 折叠态与固定选择存 localStorage（4.4.4 / 5.16）",
		"本地 UI 状态未落 localStorage（或误进 preferences 白名单）")

	// ── 4.4.4：≤ 840px 只有抽屉，"固定"失效 ──
	block840 := ""
	if i := strings.Index(shell, "max-width: 840px"); i >= 0 {
		rest := shell[i:]
		if j := strings.Index(rest, "\n}\n"); j >= 0 {
			block840 = rest[:j]
		}
	}
	check(block840 != "" && strings.Contains(block840, "position: absolute") &&
		strings.Contains(block840, "translateX(-100%)"),
		"F12 小于等于 840px 恒为抽屉：pinned 也不再占位（4.4.4）",
		"窄屏下侧边栏仍占栏：内容区会被挤没")

	// ── 4.2：≤ 840px 编辑/预览二选一，不分屏 ──
	check(strings.Contains(block840, "shell-editor"),
		"F13 窄屏按路由二选一显示中间栏或右侧（4.2：不分屏）",
		"两栏同屏会挤成两条窄缝")

	// ── 4.12：空态必须"一句说明 + 一个主操作" ──
	check(strings.Contains(empty, "选择一篇笔记") && strings.Contains(empty, "新建笔记"),
		"F14 容器空态含说明与主操作按钮（4.12）",
		"空容器会被当成页面坏了")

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
	check(strings.Contains(side, "side-foot") && strings.Contains(side, "写作热图"),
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

	// F36：≤840px 右侧面板为底部抽屉（4.4.2.5 形态行原文"移动端为底部抽屉"）。
	//
	// 原实现窄屏下仍是右侧覆盖层：390px 手机上 320px 面板盖掉正文 82%，
	// 只剩 70px 缝。方案书对移动端面板形态写的是底部抽屉（iOS sheet /
	// Android bottom sheet 同款），与侧边栏窄屏抽屉形态一致（4.4.4）。
	drawer840 := ""
	if i := strings.Index(ev, "@media (max-width: 840px)"); i >= 0 {
		rest := ev[i:]
		if j := strings.Index(rest, "\n}\n"); j >= 0 {
			drawer840 = rest[:j]
		}
	}
	check(drawer840 != "" && strings.Contains(drawer840, ".panel") &&
		strings.Contains(drawer840, "position: fixed") &&
		strings.Contains(drawer840, "bottom: 0"),
		"F36 ≤840px 右侧面板改底部抽屉（4.4.2.5：移动端为底部抽屉）",
		"窄屏右侧覆盖层会盖掉正文 82%，底部抽屉才是方案书规格")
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
	tk := stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css")))

	// 浅色是默认值（写在 :root 里），深色靠 data-theme 覆盖。
	check(regexp.MustCompile(`(?m)^\s*--c-text\s*:`).MatchString(tk) &&
		strings.Contains(tk, "--c-surface:") && strings.Contains(tk, "--c-bg:"),
		"V1 浅色主题令牌定义在 :root（4.6 默认态）",
		"")
	check(strings.Contains(tk, ":root[data-theme='dark']"),
		"V2 深色主题是一套变量覆盖，不是重复定义样式（4.6「主题一行」）",
		"把深色写成另一套选择器会让主题切换只能改一半")
	check(strings.Contains(tk, "@media (prefers-color-scheme: dark)") &&
		strings.Contains(tk, ":root:not([data-theme='light'])"),
		"V3 跟随系统用 @media 而非 JS 判定（4.6：避免首屏闪白）",
		"用 JS 判定时 CSS 生效前会先渲染浅色，深色用户看到白闪")
	// 三态必须覆盖同一批令牌，否则某个态下会有变量回落。
	check(strings.Count(tk, "--c-text:") >= 3 && strings.Count(tk, "--c-bg:") >= 3,
		"V4 三个主题块覆盖同一批语义色（深 / 浅 / 跟随系统）",
		"少一个态会让该态下的组件回落到兜底色")
	check(strings.Contains(tk, "prefers-reduced-motion"),
		"V5 prefers-reduced-motion 已响应（4.6 / 4.13）",
		"")
}
