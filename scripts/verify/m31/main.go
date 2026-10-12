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
	fmt.Println("\n=== B. 前端配置与 API 层约定（13 章 / 5.1.1）===")
	partB(root)
	fmt.Println("\n=== C. 登录页与改密页（4.11 / 验收 C）===")
	partC(root)
	fmt.Println("\n=== D. 路由守卫（5.1）===")
	partD(root)
	fmt.Println("\n=== E. 构建产物与 SPA 回退（11.1 / 9.5）===")
	partE(root)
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
