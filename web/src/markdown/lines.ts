// 5.6：自研极简行号插件（方案书要求"约 40 行，不引入行号映射库"）。
//
// 作用：在块级 token 上输出 `data-line="N"`，供
//   · 5.6 的分屏同步滚动（编辑器光标行 ↔ 预览区 data-line 双向映射）；
//   · 5.3.1 预览区任务勾选（点击 checkbox 按 data-line 定位源码行）。
//
// 【行号基准必须写死为 1-based】
//
// 后端 taskService 重建任务表时用 `LineNo = i + 1`（0-based 下标 +1），
// taskHandler 明确校验 `lineNo < 1` → 400。若这里输出 0-based，
// 预览区勾选会改到**上一行**，且不报任何错——勾 A 变 B，最坏的一种错。
// markdown-it 的 `token.map[0]` 是 0-based，故此处 +1。

/**
 * 核心规则状态的最小结构（只声明本插件用到的部分）。
 *
 * 为什么不 `import type MarkdownIt from 'markdown-it'`：该类型由独立的
 * `@types/markdown-it` 提供，装与不装结果不同（装了会在 `md: MarkdownIt` 上报
 * TS2749，不装则退化为 any）。本批本地 `npm run typecheck` 即在此处报错。
 * 显式声明结构后，有无第三方声明两种环境都能通过。
 */
interface LineToken {
  type: string
  map: [number, number] | null
  /** 行内子 token（checkbox_input 就在这里），只在 inline 节点上非空。 */
  children?: LineToken[]
  attrSet(name: string, value: string): unknown
}

interface LineState {
  tokens: LineToken[]
}

/** markdown-it 实例的最小结构（只声明本插件用到的部分）。 */
interface MdLike {
  core: { ruler: { push(name: string, fn: (state: unknown) => unknown): void } }
}

/** 需要打行号的块级 token。行内 token 不带 map，也无需行号。 */
const BLOCK_TYPES = new Set([
  'paragraph_open',
  'heading_open',
  'blockquote_open',
  'fence',
  'code_block',
  'table_open',
  'list_item_open',
  'hr',
  'html_block',
])

/**
 * 注册行号插件。
 *
 * 必须在 tasklist **之后**执行：checkbox 的 data-line 来自其所在的
 * `list_item_open`，而 `list_item_open` 要等 tasklist 把 class 打上去之后
 * 才能被识别为任务项。放在 `core.ruler.push`（队尾）即满足该顺序。
 */
export function lineNumbers(mdInstance: unknown): void {
  const md = mdInstance as MdLike
  // 形参取 unknown 后在内部收窄：若直接写 `(state: LineState)`，一旦本地装了
  // `@types/markdown-it`，push 期望的是 `(state: StateCore)`，参数逆变会报不兼容。
  // unknown 是最宽上界，天然满足逆变；取它再断言，对「有 / 无第三方类型声明」
  // 两种环境都成立。
  md.core.ruler.push('source_line', (raw: unknown) => {
    const state = raw as LineState
    // list_item_open 的源码行号：checkbox_input 自身没有 map，只能回溯最近一个。
    let lastItemLine = 0

    for (const token of state.tokens) {
      if (token.type === 'list_item_open') {
        const line = token.map ? token.map[0] + 1 : 0
        lastItemLine = line
        if (line > 0) token.attrSet('data-line', String(line))
        continue
      }

      //
      // 行内子 token 必须单独遍历：`checkbox_input` 是 **inline 的 children**，
      // 不在 `state.tokens` 里。只在顶层循环里判它等于死代码 —— data-line 从未
      // 打到 checkbox 上，5.3.1 的"点击勾选定位源码行"于是静默失效（取不到行号
      // 被调用方当作 0 丢弃，不报错）。这是手动 13 的根因。
      //
      // 到达 inline 时它前面的 list_item_open 已把 lastItemLine 设好，直接继承。
      if (token.type === 'inline' && Array.isArray(token.children)) {
        for (const child of token.children) {
          if (child.type === 'checkbox_input' && lastItemLine > 0) {
            child.attrSet('data-line', String(lastItemLine))
          }
        }
        continue
      }

      if (token.map && BLOCK_TYPES.has(token.type)) {
        token.attrSet('data-line', String(token.map[0] + 1))
      }
    }
    return true
  })
}
