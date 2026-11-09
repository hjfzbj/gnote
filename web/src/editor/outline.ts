// 4.4.3.2 信息面板的「大纲」标签：从当前笔记正文抽标题树。
//
// 为什么不复用预览区已渲染的 `<h1>`–`<h6>` DOM：大纲面板在**编辑态**也要可用，
// 此时预览组件没挂载（NotePreview 只在 preview / split 下渲染），DOM 里根本没有
// 标题节点。从源码字符串抽是唯一在三种模式下都成立的口径。
//
// 同时也不能"顺手用正则全文扫 `^#`"——代码块里的注释同样以 `#` 开头
// （Python / Shell / YAML），扫出来会混进几十条假标题。必须先跳过围栏。

export interface OutlineItem {
  /** 1–6（ATX 层级）。 */
  level: number
  /** 标题文本（已去尾部闭合的 `#`、已 trim）。 */
  text: string
  /** **1-based** 源码行号（与 markdown/lines.ts 的 data-line 同一基准）。 */
  line: number
}

/** 围栏开始符：``` 或 ~~~（后可跟语言与任意信息串）。 */
const FENCE_RE = /^\s{0,3}(`{3,}|~{3,})/

/**
 * 抽取大纲。
 *
 * 只认 **ATX 标题**（`#` + 空格），不认 Setext（`===` / `---` 下划线式）：
 * Setext 需要先知道上一行是不是段落，而大纲面板要的是"点一下跳过去"的行号，
 * 为低频语法引入一整套段落状态机不划算（CommonMark 里 Setext 只覆盖两级）。
 *
 * @param md 正文源码。
 */
export function buildOutline(md: string): OutlineItem[] {
  const out: OutlineItem[] = []
  if (!md) return out

  const lines = md.split('\n')
  let fence: string | null = null // 当前所处的围栏标记（'```' / '~~~'）

  for (let i = 0; i < lines.length; i++) {
    // 按 \n 切分后，CRLF 文档的每行末尾会留一个 \r。
    //
    // 不剥掉它的后果是**整篇大纲为空**：ATX 正则以 `$` 收尾，而 `\r` 不在
    // `[ \t]` 里，于是每一行都匹配不上。导入 Windows 上写就的 .md（绝大多数
    // 中文用户的实际来源）时表现就是"大纲面板一直是空的"，且不报任何错。
    const raw = lines[i].replace(/\r$/, '')
    const m = FENCE_RE.exec(raw)

    if (fence === null) {
      if (m) {
        // 进入围栏。信息串里不得再出现开始符（CommonMark 规定），
        // 但**闭合**判定只看"同类字符且长度 ≥ 开启长度"，故这里按字符存。
        fence = m[1][0]
        continue
      }
    } else {
      // 在围栏内：**只有**同类围栏且其后无信息串才可闭合。
      if (m && m[1][0] === fence && raw.trim().length === m[1].length) fence = null
      continue // 围栏内一律不是标题
    }

    // ATX：`#`×1–6 + 至少一个空格（或位于行尾）
    const h = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*$/.exec(raw)
    if (!h) continue
    // 行内 Markdown 标记不解析：大纲要的是"扫一眼找到位置"，
    // 保留 `**加粗**` 这类原始标记比半吊子解析更可预期（Obsidian 同）。
    // 尾部闭合的 `#`（`## 标题 ##`）剥掉，空标题保留为空串由 UI 显示占位文案。
    const text = (h[2] ?? '').trim().replace(/[ \t]+#+[ \t]*$/, '')
    out.push({ level: h[1].length, text, line: i + 1 })
  }
  return out
}

/**
 * 把「大纲快照里的一个条目」解析成**当前正文**里的真实行号。
 *
 * 【第二十八轮 · 真实缺陷】大纲由 `panelContent` 驱动，而它挂在 200 ms 的
 * 字数节流上。于是"刚粘贴/删掉一大段 → 立刻点大纲"时，条目携带的 `line`
 * 是**改动前**的行号。旧实现按"离旧行号最近的同名标题"猜位置：同名标题
 * 有多个时，行号整体漂移几十行就会猜中另一个同名章节（实测：在开头插入
 * 100 行后点第 3 个「重复章节」，实际跳到了第 1 个）。
 *
 * 正确口径是用**稳定标识**而不是行号：`occurrence` = 该标题文本在全文中
 * 第几次出现（0-based）。插入/删除普通段落不会改变这个序号，因此无论行号
 * 漂移多少都能落到用户点的那一节。解析复用同一份 `buildOutline`，围栏内
 * 的 `# comment` 不会被误当成标题（旧的手写正则会）。
 *
 * 点击是低频事件，这里一次 O(n) 扫描完全划算；滚动路径不受影响。
 *
 * @param md 当前正文（编辑态取 CM6 的 live doc，预览态取渲染用的 contentRef）。
 * @param text 大纲条目的标题文本。
 * @param occurrence 同名标题的出现序号（0-based）。
 * @param staleLine 大纲快照里的行号，仅在该标题已被删除/改名时兜底。
 */
export function resolveOutlineTargetLine(
  md: string,
  text: string,
  occurrence: number,
  staleLine: number,
): number {
  if (!text || !Number.isFinite(occurrence) || occurrence < 0) return staleLine
  let seen = 0
  for (const item of buildOutline(md)) {
    if (item.text !== text) continue
    if (seen === occurrence) return item.line
    seen += 1
  }
  // 该标题在快照之后被删掉/改名了：没有稳定标识可用，退回旧行号由调用方 clamp。
  return staleLine
}
