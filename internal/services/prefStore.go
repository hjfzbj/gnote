package services

// 5.16 偏好读写（GET/PUT /api/preferences）。
//
// **key 白名单由服务端硬编码校验，白名单外一律 400 INVALID_ARGUMENT**
// （5.16 原文："不接受任意 key 写入"）。这不是洁癖：preferences 表同时承载着
// 备份目录、清理天数等运维参数，一旦允许任意 key 写入，一个越权请求就能把
// `backup_dir` 改到别处，备份会静默写到错误的位置且长期不被发现。

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// ── 白名单 ───────────────────────────────────────────────────────────

// 主题三偏好（第二十轮主题体系重构，方案书 4.6.1）。
//
// 模型对齐 VS Code：`theme` 是当前设置（6 个主题 id 或 system 跟随系统）；
// `theme_light` / `theme_dark` 是"跟随系统"时按 OS 深浅选用的那一对
// （VS Code 的 workbench.preferredLightColorTheme / preferredDarkColorTheme）。
// 三者的 id 集合必须与前端 web/src/theme.ts 的 THEMES 注册表一致 ——
// 前端是唯一真源，这里是它的服务端镜像，改一处必须改另一处。
var prefKeys = map[string]func(string) (string, error){
	"theme":           enumPref("theme", "paper", "graphite", "sand", "graphite-dark", "midnight", "espresso", "system"),
	"theme_light":     enumPref("theme_light", "paper", "graphite", "sand"),
	"theme_dark":      enumPref("theme_dark", "graphite-dark", "midnight", "espresso"),
	"list_view_mode":  enumPref("list_view_mode", "card", "list", "compact"),
	"kanban_group_by": kanbanGroupByPref,
	"keybindings":     keybindingsPref,
	"typewriter_mode": boolPref("typewriter_mode"),
	/*
	 * 【第六十一轮】排版四件套 + 默认打开方式。
	 *
	 * 改这三条之前先看体检结果：`editor_font_size` 在白名单里躺了十几轮，
	 * **前端从来没有把它写进任何 CSS 变量** —— 设置里点"大（18px）"除了把
	 * 一个数字存进库，屏幕上什么都不会变（典型的"假设置"，比没有更糟：
	 * 用户会以为是自己看错了）。本轮把四个值全部接到 `state/typography.ts`，
	 * 由它写进 `:root` 的 `--ed-*` / `--content-max-width`。
	 *
	 * 取值范围按行业口径：
	 *   · 字号 13–22（Apple Notes 是滑杆、Obsidian 14–30、Bear 12–26；
	 *     中文正文低于 13 会糊、高于 22 一行放不下 45 字，故取中间这段）；
	 *   · 字体三档 sans/serif/mono（Notion 的 Default/Serif/Mono 同构）；
	 *   · 行距 1.5/1.7/2.0（排版学 1.4–2.0，中文取偏上）；
	 *   · 行宽 720/800/960/全宽（Bringhurst 45–75 字符；800 是本项目既有默认）。
	 */
	"editor_font_size":   intRangePref("editor_font_size", 13, 22),
	"editor_font_family": enumPref("editor_font_family", "sans", "serif", "mono"),
	"editor_line_height": enumPref("editor_line_height", "1.5", "1.7", "2"),
	"editor_line_width":  enumPref("editor_line_width", "720", "800", "960", "100%"),
	/*
	 * 【第十三轮】窄宽模式的正文列宽度（用户可调）。
	 *
	 * 行业标准最佳舒适阅读行宽：Bringhurst《The Elements of Typographic Style》
	 * 45–75 字符；中文 16px 正文约 30–45 字/行 ≈ 480–720px；英文 16px 约
	 * 600–900px。取 640–960 覆盖中英文舒适区，默认 800（本项目既有默认）。
	 *
	 * 与 `editor_line_width` 的分工：后者是"当前模式"（窄宽值或 100%），
	 * 由工具栏按钮切换；本项是"窄宽模式下正文列有多宽"，由设置窗体调整。
	 */
	"editor_narrow_width": intRangePref("editor_narrow_width", 640, 960),
	"default_open_mode":   enumPref("default_open_mode", "preview", "edit"),
	/*
	 * 【第六十三轮】对标行业笔记/写作软件后补齐的编辑器项（010 迁移）。
	 *
	 *   · editor_paragraph_spacing / editor_first_line_indent：Bear 官方 FAQ 与
	 *     Ulysses 的 General/Typography 都把"段落间距 / 首行缩进"列为排版设置
	 *     （Ulysses 默认段落间距 0，因为用户习惯用空行分段）。单位是 em，前端
	 *     拼进 CSS 变量后作用于阅读态段落。
	 *   · strict_line_breaks：Obsidian Editor 页的 "Strict line breaks"，控制阅读
	 *     视图里单个换行是否可见（Markdown 规范默认忽略单换行）。
	 *   · show_line_numbers：Obsidian Editor 页的 "Show line numbers"，编辑态行号。
	 *   · spellcheck：Obsidian Editor 页的 "Spellcheck"，浏览器原生拼写检查开关。
	 *
	 * 只补这五项：括号自动补全 / Markdown 自动配对 / 智能列表 / Vim / Tab 宽度
	 * 属于代码编辑器范畴，笔记软件非必需，按"设置项太多也不好"不予纳入。
	 */
	"editor_paragraph_spacing": enumPref("editor_paragraph_spacing", "0", "0.5", "1"),
	"editor_first_line_indent": enumPref("editor_first_line_indent", "0", "2"),
	"strict_line_breaks":       boolPref("strict_line_breaks"),
	"show_line_numbers":        boolPref("show_line_numbers"),
	"spellcheck":               boolPref("spellcheck"),
	"daily_word_goal":          intRangePref("daily_word_goal", 0, 100000),
	"timezone":                 timezonePref,
	"history_enabled":          boolPref("history_enabled"),
	"history_retain_days":      intRangePref("history_retain_days", 1, 365),
	"history_max_versions":     intRangePref("history_max_versions", 1, 200),
	"history_dedup_minutes":    intRangePref("history_dedup_minutes", 0, 1440),
	"trash_retain_days":        intRangePref("trash_retain_days", 1, 365),
	"attachment_retain_days":   intRangePref("attachment_retain_days", 1, 365),
	"backup_enabled":           boolPref("backup_enabled"),
	"backup_interval_hours":    intRangePref("backup_interval_hours", 1, 168),
	"backup_retain_count":      intRangePref("backup_retain_count", 1, 30),
	"backup_dir":               backupDirPref,
}

// prefIntKeys 是读取侧需要转成整数的 key。
var prefIntKeys = map[string]bool{
	"daily_word_goal":        true,
	"editor_font_size":       true,
	"editor_narrow_width":    true,
	"history_retain_days":    true,
	"history_max_versions":   true,
	"history_dedup_minutes":  true,
	"trash_retain_days":      true,
	"attachment_retain_days": true,
	"backup_interval_hours":  true,
	"backup_retain_count":    true,
}

// prefBoolKeys 是读取侧需要转成布尔的 key。
var prefBoolKeys = map[string]bool{
	"typewriter_mode":    true,
	"history_enabled":    true,
	"backup_enabled":     true,
	"strict_line_breaks": true,
	"show_line_numbers":  true,
	"spellcheck":         true,
}

// prefJSONKeys 是读取侧要原样回传 JSON 的 key。
var prefJSONKeys = map[string]bool{"keybindings": true}

// ── 校验器 ───────────────────────────────────────────────────────────

func enumPref(name string, allowed ...string) func(string) (string, error) {
	return func(v string) (string, error) {
		for _, a := range allowed {
			if v == a {
				return v, nil
			}
		}
		return "", apierr.New(apierr.InvalidArgument,
			name+" 只能是 "+joinOr(allowed))
	}
}

func boolPref(name string) func(string) (string, error) {
	return func(v string) (string, error) {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", apierr.New(apierr.InvalidArgument, name+" 必须是 true 或 false")
		}
		return strconv.FormatBool(b), nil
	}
}

func intRangePref(name string, lo, hi int) func(string) (string, error) {
	return func(v string) (string, error) {
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", apierr.New(apierr.InvalidArgument, name+" 必须是整数")
		}
		if n < lo || n > hi {
			return "", apierr.New(apierr.InvalidArgument,
				name+" 必须在 "+strconv.Itoa(lo)+" – "+strconv.Itoa(hi)+" 之间")
		}
		return strconv.Itoa(n), nil
	}
}

// backupDirPref 校验 5.16 的 `backup_dir`：路径白名单（5.12.1 / 7.4）。
//
// 【审查修正 M2.6-F5｜光判"Clean 后不含 .."不足以阻止穿越】
// 5.16 表格对该项的校验只写了"`filepath.Clean` 后不含 `..`"。但 **Clean 会把
// `..` 直接消掉**：`{DATA_DIR}/../evil` → Clean → `evil`，`/data/../etc` → `/etc`。
// 也就是说字面规则在真正的穿越用例上**判不出问题**，它只能拦住"Clean 消不掉"
// 的那一种（如 `a/../../b` 在根之上）。按行业最佳实践（路径校验要先规范化、
// 再判规范化结果的形态，而不是在原始串上找 `..`），本函数补两条：
//  1. Clean 后仍含 `..` 段 → 400（保留字面规则）；
//  2. Clean 后的结果必须是**绝对路径**，或以 `{DATA_DIR}` 占位符开头 → 否则 400。
//     这条拦的是"穿越后变成一个相对路径、备份静默落到进程 cwd 下"这类意外；
//     它同时也保证备份目录要么明确指定、要么锚定在数据目录，不会出现歧义。
//
// 允许保留 `{DATA_DIR}` 占位符：7.4 规定默认值就是 `'{DATA_DIR}/backups'` 这个带
// 占位符的串，展开发生在**读取侧**（备份服务，属 5.12.1 / M2.10）。本函数只做
// 校验与规范化，不展开 —— 展开两处各做一次必然产生不一致。
//
// 另：`..` 的判断要按**路径段**而不是子串 —— `..hidden` 是合法目录名，
// 用 `strings.Contains(v, "..")` 会把它误杀。
func backupDirPref(v string) (string, error) {
	if v == "" || strings.ContainsRune(v, 0) {
		return "", apierr.New(apierr.InvalidArgument, "backup_dir 不能为空")
	}
	cleaned := filepath.Clean(v)
	slashed := filepath.ToSlash(cleaned)
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", apierr.New(apierr.InvalidArgument, "backup_dir 不得包含 .. 路径段")
		}
	}
	if !filepath.IsAbs(cleaned) && !strings.HasPrefix(slashed, "{DATA_DIR}") {
		return "", apierr.New(apierr.InvalidArgument,
			"backup_dir 必须是绝对路径，或以 {DATA_DIR} 开头")
	}
	return cleaned, nil
}

// kanbanGroupByPref 校验 5.16 的 `tag` 或 `meta:<属性名>`。
func kanbanGroupByPref(v string) (string, error) {
	if _, ae := ParseGroupBy(v); ae != nil {
		return "", ae
	}
	return v, nil
}

// timezonePref 校验 IANA 时区名（time.LoadLocation 可解析）。
func timezonePref(v string) (string, error) {
	if _, err := time.LoadLocation(v); err != nil {
		return "", apierr.New(apierr.InvalidArgument, "时区必须是可解析的 IANA 时区名")
	}
	return v, nil
}

// keybindingActionWhitelist 是 5.13.1 键位表的动作名白名单。
//
// 后端必须与前端共用同一份动作名，否则用户存进去的键位在前端永远读不出来
// （前端按动作名查表）。这份表即 5.13.1 表格的第一列。
var keybindingActionWhitelist = map[string]bool{
	"save":           true,
	"search":         true,
	"commandPalette": true,
	"newNote":        true,
	"quickCapture":   true,
	"findInNote":     true,
	"replaceInNote":  true,
	"focusMode":      true,
	"togglePreview":  true,
	"toggleSidebar":  true,
	"navBack":        true,
	"navForward":     true,
	"showShortcuts":  true,
}

// keybindingsRe 是 5.13.1 的键位串格式：修饰键顺序 Ctrl → Shift → Alt，用 `+`
// 连接；主键为单字符时用大写，方向键写全称（Left / Right / Up / Down）。
var keybindingsRe = regexp.MustCompile(`^[A-Z][A-Za-z]*(\+[A-Z][A-Za-z]*)*$`)

// keybindingsPref 校验 preferences.keybindings（5.16 + 5.13.1）。
//
// 三条校验：① 必须是 JSON 对象；② 键在动作名白名单内；③ 值符合键位串格式。
// 另按 5.13.1"键位冲突在保存时校验并拒绝"：**两个动作绑到同一组合** → 400。
func keybindingsPref(v string) (string, error) {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		return "", apierr.New(apierr.InvalidArgument, "keybindings 必须是 JSON 对象")
	}
	if m == nil {
		return "{}", nil
	}
	used := make(map[string]string, len(m))
	for k, raw := range m {
		if !keybindingActionWhitelist[k] {
			return "", apierr.New(apierr.InvalidArgument, "未知快捷键动作: "+k)
		}
		s, ok := raw.(string)
		if !ok {
			return "", apierr.New(apierr.InvalidArgument, "快捷键 "+k+" 的值必须是字符串")
		}
		if !keybindingsRe.MatchString(s) {
			return "", apierr.New(apierr.InvalidArgument,
				"快捷键 "+k+" 的键位串格式非法（应形如 Ctrl+Shift+M）")
		}
		if prev, dup := used[s]; dup {
			return "", apierr.New(apierr.InvalidArgument,
				"键位 "+s+" 同时绑定了 "+prev+" 与 "+k)
		}
		used[s] = k
	}
	// 归一化：按键名字典序重排，避免"内容相同、字节序不同"造成无谓的写库与
	// 跨设备差异比较。
	out, err := json.Marshal(m)
	if err != nil {
		return "", apierr.New(apierr.InvalidArgument, "keybindings 无法序列化")
	}
	return string(out), nil
}

func joinOr(list []string) string {
	s := ""
	for i, v := range list {
		if i > 0 {
			s += " / "
		}
		s += v
	}
	return s
}

// ── 读取 ─────────────────────────────────────────────────────────────

// GetPreferences 返回全部白名单内的偏好（值按 5.16 的类型声明转换）。
//
// 类型化是为了前端不必再 `parseInt`：daily_word_goal 声明为 int、typewriter_mode
// 为 bool、keybindings 为 JSON 对象。库里一律存 TEXT，转换在读取侧完成。
//
// `backup_dir` 返回**库内原值**（未被用户改过时就是带 `{DATA_DIR}` 的占位符串）：
// 7.4 规定展开发生在读取侧，而真正的读取方是备份服务（5.12.1 / M2.10），
// 本端点只负责"让用户看到并改到自己设的值"，不重复展开。
func GetPreferences(ctx context.Context, d *sql.DB) (map[string]interface{}, error) {
	rows, err := d.QueryContext(ctx, `SELECT key, value FROM preferences`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]interface{}{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if _, ok := prefKeys[k]; !ok {
			// 白名单外的 internal key（inbox_folder_id、daily_stats_retain_days
			// 等）不下发给客户端
			continue
		}
		out[k] = typedPref(k, v)
	}
	return out, rows.Err()
}

func typedPref(k, v string) interface{} {
	switch {
	case prefJSONKeys[k]:
		var obj interface{}
		if err := json.Unmarshal([]byte(v), &obj); err != nil {
			return map[string]interface{}{}
		}
		return obj
	case prefIntKeys[k]:
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0
		}
		return n
	case prefBoolKeys[k]:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false
		}
		return b
	default:
		return v
	}
}

// ── 写入 ─────────────────────────────────────────────────────────────

// UpdatePreferences 白名单校验后批量写入（单事务，全成功或全失败）。
//
// 返回更新后的完整偏好，与"开关类端点返回 200 + 更新后的对象"保持一致
// （6.2 的 pin/favorite/archive/move 即此约定）。
func UpdatePreferences(ctx context.Context, d *sql.DB, raw map[string]json.RawMessage) (map[string]interface{}, error) {
	if len(raw) == 0 {
		return nil, apierr.New(apierr.InvalidArgument, "请求体不能为空对象")
	}
	// 先校验再写库：任何一项非法即整体拒绝，不留"写了一半"的中间态。
	norm := make(map[string]string, len(raw))
	// map 遍历顺序不稳定，按 key 排序可以让错误信息可复现（定位问题时很关键）。
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fn, ok := prefKeys[k]
		if !ok {
			return nil, apierr.New(apierr.InvalidArgument, "不允许设置偏好: "+k)
		}
		s, ok := rawToValue(raw[k])
		if !ok {
			return nil, apierr.New(apierr.InvalidArgument,
				"偏好 "+k+" 的值必须是字符串、布尔、数字或对象")
		}
		v, err := fn(s)
		if err != nil {
			return nil, err
		}
		norm[k] = v
	}
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		for _, k := range keys {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO preferences(key, value) VALUES(?, ?)
				  ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
				k, norm[k]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetPreferences(ctx, d)
}

// rawToValue 把任意 JSON 值归一化成待校验的字符串。
//
// 客户端既可能写 `{"daily_word_goal": 500}` 也可能写 `{"daily_word_goal": "500"}`，
// 两者都接受：取 JSON 字面量文本即可，具体类型由各校验器判定。
// keybindings 传的是对象，同样原样取文本交给它自己的校验器解析。
func rawToValue(r json.RawMessage) (string, bool) {
	t := strings.TrimSpace(string(r))
	if t == "" || t == "null" {
		return "", false
	}
	if t[0] == '"' {
		var s string
		if err := json.Unmarshal(r, &s); err != nil {
			return "", false
		}
		return s, true
	}
	return t, true
}
