// 4.6.1 主题系统：浅色 / 深色 / 跟随系统。
//
// 技术选型见方案书 4.6.1：**CSS 变量 + 根元素 `data-theme` 属性**，切换只覆盖
// 变量值，不重建任何样式规则。这里只负责"决定用哪个值 + 写到根元素"，不做任何
// 视觉定义（视觉全在 styles/tokens.css）。
//
// ── 第十九轮重构：`system` 是**设置**，不是**主题** ──
//
// 旧实现把三态原样写进 `data-theme`（`light|dark|system`），于是 CSS 必须为
// `system` 再复制一整套深色令牌（`@media (prefers-color-scheme: dark)` 块）——
// tokens.css 与 markdown.css 各两份深色定义，**没有任何机制保证它们不漂移**，
// 且每新增一个主题都要动 6 个地方（theme.ts / index.html / tokens.css ×2 处 /
// markdown.css ×2 处 / 后端枚举）。用户原话："若这个主题切换改个颜色很麻烦，
// 前期架构没有搭好，后期不方便新增主题，那就麻烦大了。"
//
// 现行口径（VS Code `window.autoDetectColorScheme` 同款）：
//   · `data-theme` **只写已解析的具体主题**（`light` / `dark`），CSS 每个主题
//     恰好一个变量块，不存在第二份深色定义；
//   · `system` 仅作为**用户设置**存在于 ref / localStorage / 服务端偏好里，
//     由本模块在 `apply()` 时解析（matchMedia 的 change 监听保证实时跟随，
//     见文件末尾 —— "改系统主题要刷新才行"的旧注释不成立，监听一直在）；
//   · 新增主题只需两处：`THEMES` 注册表加一条 + tokens.css 加一个
//     `:root[data-theme='<id>']` 块（槽位完整性由 check_p 的 P90 自动把关）。
//
// ── 为什么要有 localStorage 镜象 ──
//
// 真源在服务端 `preferences.theme`（5.16：主题是跨设备同步的偏好）。但它要等
// 鉴权 + 一次网络往返，拿到时首屏早已绘制完毕 —— 深色用户每次刷新都会先闪一下
// 浅色（FOUC），这是深色模式最刺眼的缺陷。
//
// 故：首屏由 `web/index.html` 的**内联同步脚本**读 localStorage 直接设属性
// （在任何样式生效之前）；本模块启动后再拉服务端偏好，不一致时以服务端为准并
// 回写镜象。这是 Next.js Themes / GitHub / Obsidian 的共同做法。

import { ref, watch } from 'vue'
import { api } from './api/client'

export type ThemeSetting = 'light' | 'dark' | 'system'

/** 具体主题（`system` 解析后的产物）。`data-theme` 只可能出现这两个值。 */
export type ThemeId = 'light' | 'dark'

/**
 * 主题注册表 —— **新增主题的唯一入口**（CSS 侧配套见 tokens.css 头部契约）。
 *
 * 每个主题三条元信息，缺一不可：
 *   · `label`    —— 设置项里的展示名（themeLabel 直接取）；
 *   · `themeColor` —— `<meta name="theme-color">`（移动端状态栏 / PWA 标题栏）；
 *   · `dark`     —— 是否深色（决定根元素 `class="dark"` 与回显给订阅方的标志）。
 */
export const THEMES: Record<ThemeId, { label: string; themeColor: string; dark: boolean }> = {
  light: { label: '浅色主题', themeColor: '#fafafa', dark: false },
  dark: { label: '深色主题', themeColor: '#1a1a1a', dark: true },
}

const STORAGE_KEY = 'ui:theme'
/** 主题变化事件：Shiki 之外的"需要按主题重算"的订阅方监听它。 */
export const THEME_CHANGE_EVENT = 'gnote:themechange'

function isTheme(v: unknown): v is ThemeSetting {
  return v === 'light' || v === 'dark' || v === 'system'
}

function readMirror(): ThemeSetting {
  try {
    const v = localStorage.getItem(STORAGE_KEY)
    return isTheme(v) ? v : 'system'
  } catch {
    // 隐私模式下 localStorage 可能抛异常：主题不是关键功能，退回 system 即可。
    return 'system'
  }
}

function writeMirror(v: ThemeSetting): void {
  try {
    localStorage.setItem(STORAGE_KEY, v)
  } catch {
    /* 写不进就算了：真源在服务端，镜象只影响下次首屏。 */
  }
}

const mql =
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-color-scheme: dark)')
    : null

/** 当前设置（三态）。 */
export const theme = ref<ThemeSetting>(readMirror())

/** 系统当前是深色吗（仅 `system` 态下有意义）。 */
export const systemDark = ref<boolean>(mql ? mql.matches : false)

/** 实际呈现的主题（把 `system` 解析掉）。 */
export const resolvedTheme = ref<ThemeId>(
  theme.value === 'system' ? (systemDark.value ? 'dark' : 'light') : theme.value,
)

/** 把设置解析成具体主题。`system` → 跟随 matchMedia，其余原样。 */
function resolveSetting(s: ThemeSetting): ThemeId {
  return s === 'system' ? (systemDark.value ? 'dark' : 'light') : s
}

/**
 * 把主题写到根元素。
 *
 * 三处必须一起写，缺一处就会出现"半个界面变了色"：
 *   ① `data-theme` —— CSS 变量的选择器（唯一真源），**只写已解析的具体主题**
 *     （第十九轮：`system` 不再进 DOM，CSS 无需为它复制整套深色令牌）；
 *   ② `class="dark"` —— 给"只能读类名"的遗留逻辑兜底（Shiki 已改为双主题
 *      CSS 变量，不再依赖它；保留是为了不破坏任何第三方 / 后续接入）；
 *   ③ `<meta name="theme-color">` —— 移动端状态栏 / PWA 标题栏配色，
 *      取自 THEMES 注册表（新增主题时不用再来这里补一条）。
 */
function apply(): void {
  if (typeof document === 'undefined') return

  const id: ThemeId = resolveSetting(theme.value)
  const root = document.documentElement
  root.setAttribute('data-theme', id)

  root.classList.toggle('dark', THEMES[id].dark)
  resolvedTheme.value = id

  let meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (!meta) {
    meta = document.createElement('meta')
    meta.name = 'theme-color'
    document.head.appendChild(meta)
  }
  meta.content = THEMES[id].themeColor

  // 通知订阅方。detail 带**已解析**的主题 id（消费方关心的是实际呈现，
  // 不关心用户选的是 light 还是 system——后者对渲染没有意义）。
  // 同步派发即可 —— 监听方（如代码块）要做的事都很轻。
  window.dispatchEvent(new CustomEvent(THEME_CHANGE_EVENT, { detail: { theme: id, dark: THEMES[id].dark } }))
}

export function setTheme(next: ThemeSetting): void {
  theme.value = next
}

/** 侧边栏按钮用的循环：浅 → 深 → 跟随系统。 */
export function cycleTheme(): void {
  theme.value = theme.value === 'light' ? 'dark' : theme.value === 'dark' ? 'system' : 'light'
}

/** 当前设置的展示名（按钮 title / aria-label 用）。 */
export const themeLabel = ref('')
watch(
  [theme, systemDark],
  () => {
    themeLabel.value =
      theme.value === 'system'
        ? `跟随系统（当前${systemDark.value ? '深色' : '浅色'}）`
        : THEMES[theme.value].label
  },
  { immediate: true },
)

watch([theme, systemDark], apply, { immediate: true })

if (mql) {
  // 只监听系统主题变化（不是每次都重设 theme）：`system` 态下要实时跟随，
  // 用户不重启应用也该生效。第十九轮起 `data-theme` 写的是解析后的具体主题，
  // 故系统主题一变这里重跑 apply 即可换肤（不需要刷新，也不依赖 CSS 媒体查询
  // 再复制一套深色令牌）。addEventListener 是标准 API，不支持的老浏览器
  // 走下面的降级分支。
  if (typeof mql.addEventListener === 'function') {
    mql.addEventListener('change', (e) => {
      systemDark.value = e.matches
    })
  } else if (typeof mql.addListener === 'function') {
    mql.addListener((e) => {
      systemDark.value = e.matches
    })
  }
}

/**
 * 与服务端偏好对齐（应用启动后调用一次）。
 *
 * 顺序：**先以服务端为准**（它是跨设备真源），再把结果写回本地镜象供下次首屏用。
 * 不 await：主题不该阻塞首屏渲染，失败也只是"这次用本地镜象"，无副作用。
 */
export async function syncThemeFromServer(): Promise<void> {
  try {
    const res = await api.get<{ theme?: string }>('/api/preferences')
    const v = res?.theme
    if (!isTheme(v)) return
    // 服务端值与本地镜象一致时也要走一次 apply：此时 apply 已经跑过（immediate），
    // 这里直接赋同样的值不会触发 watch，故仅在不一致时才需要动作。
    if (v !== theme.value) theme.value = v
    writeMirror(v)
  } catch {
    // 未登录 / 离线：保持本地镜象。主题不是关键功能，不提示。
  }
}

/**
 * 把设置写回服务端（跨设备同步，5.16）。
 *
 * 失败**不回滚本地值**：用户此刻看到的就是他选的，回滚反而更困惑；
 * 下次启动以服务端为准时自然对齐。
 */
watch(theme, (v) => {
  writeMirror(v)
  void api.put('/api/preferences', { theme: v }).catch(() => {})
})
