// 5.16 / 【第六十一轮】**排版的唯一落点**。
//
// 背景（一次"假设置"体检）：`editor_font_size` 早在 M2 就进了偏好白名单，
// 设置窗体里也有"小 / 中 / 大"三档按钮，但它**从来没有被写进任何 CSS** ——
// 点完之后只有一个数字存进库，屏幕上一个像素都不变。同类问题在只加不减的
// 偏好表里极难被发现：读写都成功、断言都绿、用户以为是自己的错觉。
//
// 本模块把四件事收在一处：
//   ① 把偏好翻译成 `:root` 上的 CSS 变量（`--ed-*` / `--content-max-width`）；
//   ② 让编辑区（CM6 `.cm-scroller`）与预览区（`.markdown-body`）**共用同一组
//      变量** —— 这正是"所见即所得"的前提：两套字号会让同一篇笔记在编辑与阅读
//      时行宽、行数、折行位置全不同，跳转落点与大纲也会跟着错；
//   ③ `default_open_mode` 额外镜像到 localStorage：打开笔记的那一瞬（路由刚
//      就绪、首帧还没画）没法等一个 HTTP 往返，异步读回来再切模式会先闪一下
//      预览再跳编辑。首屏决策必须同步可得，这与 `index.html` 用内联脚本定主题
//      是同一条理由；
//   ④ 读不到服务端偏好时**保持 CSS 里的默认值**，绝不把界面弄成"未设置"的样子。
import { api } from '../api/client'

/** 与 `preferences` 白名单里的四个 key 一一对应（键名即接口字段名）。 */
export interface TypographyPrefs {
  editor_font_size?: number
  editor_font_family?: string
  editor_line_height?: string
  editor_line_width?: string
  default_open_mode?: string
  /** 【第六十三轮】阅读态段落间距 / 首行缩进（单位 em 由本模块拼）。 */
  editor_paragraph_spacing?: string
  editor_first_line_indent?: string
  /** 【第六十三轮】阅读态严格换行、编辑态行号、拼写检查。 */
  strict_line_breaks?: boolean
  show_line_numbers?: boolean
  spellcheck?: boolean
  /** 【第十三轮】窄宽模式正文列宽度（640–960，由设置窗体调整）。 */
  editor_narrow_width?: number
}

/** 字体档位 → 字体族变量。`--font-serif` 见 styles/tokens.css。 */
const FAMILY_VAR: Record<string, string> = {
  sans: 'var(--font-sans)',
  serif: 'var(--font-serif)',
  mono: 'var(--font-mono)',
}

/** 行宽档位直方：`100%` = 铺满（`min(100%, …)` 与 `max(0px, …)` 都成立，见 AppShell）。 */
const WIDTH_ALLOWED = new Set(['720', '800', '960', '100%'])

/** 字号的可接受区间，与后端 `intRangePref("editor_font_size", 13, 22)` 同源。 */
const SIZE_MIN = 13
const SIZE_MAX = 22

export const OPEN_MODE_KEY = 'ui:open-mode'

/**
 * 【第六十三轮】行为型偏好的 localStorage 镜像键。
 *
 * 字号 / 字体 / 行距是 CSS 变量就能表达的；这三项不行：
 *   · strict_line_breaks → Markdown 渲染器的 `breaks` 选项；
 *   · show_line_numbers  → CM6 的 `lineNumbers()` 扩展（要 reconfigure）；
 *   · spellcheck         → CM6 的 `contentAttributes.spellcheck`。
 * 它们都要在**首屏同步可读**（渲染第一篇笔记、装配编辑器时没有 HTTP 往返可等），
 * 且设置变更后要即时通知消费方，故与 default_open_mode 同一套镜像 + 事件机制。
 */
export const STRICT_BREAKS_KEY = 'ui:strict-breaks'
export const LINE_NUMBERS_KEY = 'ui:line-numbers'
export const SPELLCHECK_KEY = 'ui:spellcheck'
/** applyTypography 写完镜像后派发，供编辑器即时 reconfigure。 */
export const TYPOGRAPHY_EVENT = 'gnote:typography'

/** 与后端 enumPref 的档位同源，越界值跳过（保持 CSS 默认）。 */
const PARA_GAP_ALLOWED = new Set(['0', '0.5', '1'])
const INDENT_ALLOWED = new Set(['0', '2'])

/**
 * 行宽（正文列最大宽度）的本地镜像（第六十二轮）。
 *
 * 行宽**只有这一个入口**：编辑区工具栏的「宽度」按钮。设置窗体里不再给档位
 * （见 SettingsDialog 里的说明）—— 原来两处各写一份，判定阈值还不一样
 * （设置写 CSS 变量、按钮按硬编码 800 判断），会同时出现"设置 960 而按钮认为
 * 自己在 800 窄栏"的怪状态。
 *
 * 镜像到 localStorage 的理由与 `default_open_mode` 相同：正文首帧就要按正确的
 * 宽度排版，等一个 HTTP 往返会先闪一下错误宽度。
 */
export const LINE_WIDTH_KEY = 'ui:line-width'

/** 舒适行宽的像素上限：工具栏按钮的判定阈值与 CSS 默认值必须同源。 */
export const COMFORT_WIDTH = 800

/**
 * 【第十三轮】窄宽模式正文列宽度的设置范围与默认值。
 *
 * 行业标准最佳舒适阅读行宽：Bringhurst 45–75 字符；中文 16px 约 30–45 字/行
 * ≈ 480–720px；英文 16px 约 600–900px。取 640–960 覆盖中英文舒适区。
 * 默认 800 与既有 `COMFORT_WIDTH` 一致。
 */
export const NARROW_WIDTH_MIN = 640
export const NARROW_WIDTH_MAX = 960
export const NARROW_WIDTH_DEFAULT = 800

/** 窄宽宽度的 localStorage 镜像键（首屏同步可读）。 */
export const NARROW_WIDTH_KEY = 'ui:narrow-width'

/**
 * 窄宽宽度的唯一写入点（CSS 变量 `--narrow-width` + 本地镜像）。
 *
 * `--narrow-width` 被 `.body-main` 的 `width: min(var(--narrow-width), …)` 与
 * `margin-left: max(0px, … - var(--narrow-width))` 消费 —— 它是"窄宽模式下
 * 正文列有多宽"的唯一真源，与 `--content-max-width`（编辑/预览文本块宽度）
 * 分工不同。
 */
function setNarrowWidth(px: number): void {
  const v = Math.round(px)
  const clamped = Math.max(NARROW_WIDTH_MIN, Math.min(NARROW_WIDTH_MAX, v))
  const root = document.documentElement
  if (root) {
    root.style.setProperty('--narrow-width', `${clamped}px`)
  }
  try {
    localStorage.setItem(NARROW_WIDTH_KEY, String(clamped))
  } catch {
    // 隐私模式 / 配额满：回落 CSS 默认 800px，不阻断本次生效。
  }
}

/** 首屏可用的窄宽宽度：读本地镜像，缺省/非法值回落默认 800。 */
export function initialNarrowWidth(): number {
  try {
    const v = Number(localStorage.getItem(NARROW_WIDTH_KEY))
    if (Number.isFinite(v) && v >= NARROW_WIDTH_MIN && v <= NARROW_WIDTH_MAX) {
      return Math.round(v)
    }
  } catch {
    // ignore
  }
  return NARROW_WIDTH_DEFAULT
}

/**
 * 行宽的唯一写入点（CSS 变量 + 本地镜像）。
 *
 * ⚠️ 必须补单位。后端存的是 `'720'` 这种**裸数字**（进 CSS 前要拼 `px`）：
 * `--content-max-width: 720` 是**非法声明**，而它被用在
 * `width: min(var(--content-max-width), …)` 里 —— 非法替换值会让整条
 * `min()` 失效，`width` 退回 `auto`，正文列当场失去宽度约束（比"没生效"更糟）。
 * `100%` 是"全宽"，原样传（`min(100%, …)` 与 `max(0px, …)` 都成立）。
 */
function setWidth(width: string): void {
  const v = WIDTH_ALLOWED.has(width) ? width : String(COMFORT_WIDTH)
  const root = document.documentElement
  if (root) {
    root.style.setProperty('--content-max-width', v === '100%' ? '100%' : `${v}px`)
  }
  try {
    localStorage.setItem(LINE_WIDTH_KEY, v)
  } catch {
    // 隐私模式 / 配额满：只影响首帧宽度（会回落 CSS 默认 800），不阻断本次生效。
  }
}

/** 首屏可用的行宽：读本地镜像，缺省/非法值回落到舒适宽度。 */
export function initialLineWidth(): string {
  try {
    const v = localStorage.getItem(LINE_WIDTH_KEY)
    return v !== null && WIDTH_ALLOWED.has(v) ? v : String(COMFORT_WIDTH)
  } catch {
    return String(COMFORT_WIDTH)
  }
}

/**
 * 工具栏「宽度」按钮：立刻改视觉 + 记住选择。
 *
 * 服务端那份偏好由调用方 PUT（本模块不碰网络：`applyTypography` 的输入就是
 * 服务端返回值，反过来再发请求会形成回环）。同步失败不回滚 —— 用户点按钮要的是
 * "现在变宽"，而偏好只是偏好，下次进笔记读到的仍是服务端旧值，不会更糟。
 */
export function applyLineWidth(width: string): void {
  setWidth(width)
}

/**
 * 把一组偏好写进 CSS 变量。缺项 / 越界项**跳过**（保持 CSS 默认），
 * 不做"猜一个值"—— 猜错会让用户看到自己没选过的排版。
 */
export function applyTypography(p: TypographyPrefs): void {
  const root = document.documentElement
  if (!root) return

  const size = Number(p.editor_font_size)
  if (Number.isFinite(size) && size >= SIZE_MIN && size <= SIZE_MAX) {
    root.style.setProperty('--ed-font-size', `${Math.round(size)}px`)
  }

  const family = FAMILY_VAR[String(p.editor_font_family ?? '')]
  if (family) root.style.setProperty('--ed-font-family', family)

  const lh = Number(p.editor_line_height)
  if (Number.isFinite(lh) && lh >= 1 && lh <= 3) {
    root.style.setProperty('--ed-line-height', String(lh))
  }

  const width = String(p.editor_line_width ?? '')
  if (WIDTH_ALLOWED.has(width)) {
    setWidth(width)
  }

  // 【第十三轮】窄宽宽度：范围 640–960，越界跳过（保持 CSS 默认）。
  const nw = Number(p.editor_narrow_width)
  if (Number.isFinite(nw) && nw >= NARROW_WIDTH_MIN && nw <= NARROW_WIDTH_MAX) {
    setNarrowWidth(nw)
  }

  const paraGap = String(p.editor_paragraph_spacing ?? '')
  if (PARA_GAP_ALLOWED.has(paraGap)) {
    root.style.setProperty('--ed-para-gap', `${paraGap}em`)
  }
  const indent = String(p.editor_first_line_indent ?? '')
  if (INDENT_ALLOWED.has(indent)) {
    root.style.setProperty('--ed-first-indent', `${indent}em`)
  }

  // 首屏同步可读的那一份（见文件头 ③）。
  const openMode = String(p.default_open_mode ?? '')
  if (openMode === 'edit' || openMode === 'preview') {
    try {
      localStorage.setItem(OPEN_MODE_KEY, openMode)
    } catch {
      // 隐私模式 / 配额满：只影响"打开时的默认模式"这一项，不阻断排版生效。
    }
  }

  /*
   * 三项行为型偏好：总是写（含 false），否则"开过又关"会残留旧值。
   * 写完派发事件 —— 设置页改了开关，已挂载的编辑器与已渲染的预览要即时跟上。
   */
  try {
    localStorage.setItem(STRICT_BREAKS_KEY, p.strict_line_breaks === true ? '1' : '0')
    localStorage.setItem(LINE_NUMBERS_KEY, p.show_line_numbers === true ? '1' : '0')
    localStorage.setItem(SPELLCHECK_KEY, p.spellcheck === true ? '1' : '0')
  } catch {
    // 隐私模式 / 配额满：回落到各消费方的默认值（getter 读不到 → false）。
  }
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(TYPOGRAPHY_EVENT))
  }
}

/**
 * 打开一篇笔记时的初始模式。
 *
 * 读的是 `applyTypography` 写下的**本地镜像**，回落在 `'preview'`（既有口径：
 * 打开一篇已存在的笔记，第一诉求是看）。调用点在编辑器 setup 里，必须同步。
 */
export function initialOpenMode(): 'preview' | 'edit' {
  try {
    return localStorage.getItem(OPEN_MODE_KEY) === 'edit' ? 'edit' : 'preview'
  } catch {
    return 'preview'
  }
}

/** 阅读态：单个换行是否可见（Markdown 规范默认忽略单换行）。 */
export function getStrictBreaks(): boolean {
  try {
    return localStorage.getItem(STRICT_BREAKS_KEY) === '1'
  } catch {
    return false
  }
}

/** 编辑态：是否显示行号。 */
export function getShowLineNumbers(): boolean {
  try {
    return localStorage.getItem(LINE_NUMBERS_KEY) === '1'
  } catch {
    return false
  }
}

/** 编辑态：浏览器原生拼写检查。 */
export function getSpellcheck(): boolean {
  try {
    return localStorage.getItem(SPELLCHECK_KEY) === '1'
  } catch {
    return false
  }
}

/**
 * 启动时拉一次偏好并应用。
 *
 * 失败**静默**：未登录（登录页）会 401、服务端重启中会网络错误，两种都不该在
 * 控制台/界面上留下痕迹 —— 排版的兜底值在 CSS 里已经是对的。
 */
export async function loadTypography(): Promise<void> {
  try {
    const prefs = await api.get<TypographyPrefs>('/api/preferences')
    if (prefs) applyTypography(prefs)
  } catch {
    // 见上：保持 CSS 默认值。
  }
}
