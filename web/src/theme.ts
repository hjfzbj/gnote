// 4.6.1 主题系统：6 套主题（3 浅 + 3 深）+ 跟随系统。
//
// 技术选型见方案书 4.6.1：**CSS 变量 + 根元素 `data-theme` 属性**，切换只覆盖
// 变量值，不重建任何样式规则。这里只负责"决定用哪个值 + 写到根元素"，不做任何
// 视觉定义（视觉全在 styles/tokens.css）。
//
// ── 第二十轮重构：主题体系 2 → 6，`system` 是**设置**不是**主题** ──
//
// 旧实现把三态原样写进 `data-theme`（`light|dark|system`），于是 CSS 必须为
// `system` 再复制一整套深色令牌（`@media (prefers-color-scheme: dark)` 块）——
// tokens.css 与 markdown.css 各两份深色定义，**没有任何机制保证它们不漂移**。
// 且"跟随系统"只能跟随唯一一对浅/深色，用户想"自动切换 + 自选配色"无解。
// 用户原话："若这个主题切换改个颜色很麻烦，前期架构没有搭好，后期不方便
// 新增主题，那就麻烦大了。"
//
// 现行口径（VS Code `workbench.preferredLightColorTheme` /
// `workbench.preferredDarkColorTheme` / `window.autoDetectColorScheme`
// 同款模型，macOS 外观"自动"档同款）：
//   · `data-theme` **只写已解析的具体主题**（6 个 id，见 ThemeId），CSS 每个
//     主题恰好一个变量块，不存在第二份定义；
//   · 三个偏好（服务端为跨设备真源，localStorage 为首屏镜象）：
//       `theme`       —— 6 个主题 id 之一，或 `system`（默认跟随）
//       `theme_light` —— 跟随系统且 OS 为浅色时用哪套（3 选 1）
//       `theme_dark`  —— 跟随系统且 OS 为深色时用哪套（3 选 1）
//     `theme=system` 的解析 = OS 深色 ? `theme_dark` : `theme_light`；
//   · matchMedia 的 change 监听保证 OS 主题变化**实时跟随**（见文件末尾）。
//
// ── 为什么要有 localStorage 镜象 ──
//
// 真源在服务端 `preferences`（5.16：主题是跨设备同步的偏好）。但它要等
// 鉴权 + 一次网络往返，拿到时首屏早已绘制完毕 —— 深色用户每次刷新都会先闪一下
// 浅色（FOUC），这是深色模式最刺眼的缺陷。
//
// 故：首屏由 `web/index.html` 的**内联同步脚本**读三个镜象 key 直接设属性
// （在任何样式生效之前）；本模块启动后再拉服务端偏好，不一致时以服务端为准并
// 回写镜象。这是 Next.js Themes / GitHub / Obsidian 的共同做法。

import { computed, ref, watch } from 'vue'
import { api } from './api/client'

/** 具体主题 id（`system` 解析后的产物）。`data-theme` 只可能出现这 6 个值。 */
export type ThemeId = 'paper' | 'graphite' | 'sand' | 'graphite-dark' | 'midnight' | 'espresso'

/** 用户设置值：6 个主题 id + `system`（跟随系统）。 */
export type ThemeSetting = ThemeId | 'system'

/** 浅色三套（顺序 = 设置窗体里的展示顺序）。 */
export const LIGHT_THEME_IDS: readonly ThemeId[] = ['paper', 'graphite', 'sand']
/** 深色三套。 */
export const DARK_THEME_IDS: readonly ThemeId[] = ['graphite-dark', 'midnight', 'espresso']

/**
 * 主题注册表 —— **新增主题的唯一入口**（CSS 侧配套见 tokens.css 头部契约）。
 *
 * 每个主题四条元信息，缺一不可：
 *   · `label`      —— 设置项里的展示名；
 *   · `themeColor` —— `<meta name="theme-color">`（移动端状态栏 / PWA 标题栏）；
 *   · `dark`       —— 是否深色（决定根元素 `class="dark"`、Shiki 取哪族变量、
 *                     以及回显给订阅方的标志）；
 *   · `preview`    —— 设置窗体主题卡片的**缩略预览色**（卡片是静态 swatch，
 *                     不加载真实 DOM）。只取四个决定性颜色；漂移风险仅限
 *                     预览美观度，不影响产品渲染（P95 判据盯着 CSS 侧）。
 */
export const THEMES: Record<
  ThemeId,
  {
    label: string
    themeColor: string
    dark: boolean
    preview: { bg: string; dim: string; surface: string; text: string; accent: string }
  }
> = {
  paper: {
    label: '纸白',
    themeColor: '#f7f6f3',
    dark: false,
    // 【第二十八轮】accent 随 tokens.css 的 --c-accent 由 #0b6bcb 同步为
    // #0a65c2 —— 预览卡片的 accent 是**决定性色**之一，不同步会出现
    // "卡片上是 A 蓝、界面上是 B 蓝"（P95 只盯 CSS 侧，这里靠人工同步）。
    preview: { bg: '#f7f6f3', dim: '#ebeae8', surface: '#ffffff', text: '#37352f', accent: '#0a65c2' },
  },
  graphite: {
    label: '石墨',
    themeColor: '#ffffff',
    dark: false,
    preview: { bg: '#ffffff', dim: '#f6f8fa', surface: '#ffffff', text: '#1f2328', accent: '#0969da' },
  },
  sand: {
    label: '暖沙',
    themeColor: '#f6f1e7',
    dark: false,
    preview: { bg: '#f6f1e7', dim: '#ede5d3', surface: '#fffdf6', text: '#38352d', accent: '#c0392b' },
  },
  'graphite-dark': {
    label: '石墨黑',
    themeColor: '#191919',
    dark: true,
    preview: { bg: '#191919', dim: '#2a2a2a', surface: '#202020', text: '#e9e9e9', accent: '#3b95e8' },
  },
  midnight: {
    label: '午夜蓝',
    themeColor: '#0d1117',
    dark: true,
    preview: { bg: '#0d1117', dim: '#21262d', surface: '#161b22', text: '#e6edf3', accent: '#4493f8' },
  },
  espresso: {
    label: '深咖',
    themeColor: '#211e1a',
    dark: true,
    preview: { bg: '#211e1a', dim: '#332e28', surface: '#292520', text: '#e5dfd5', accent: '#e8a33d' },
  },
}

/** 跟随系统时使用的默认浅 / 深主题（服务端未下发偏好时的兜底）。 */
const DEFAULT_LIGHT: ThemeId = 'paper'
const DEFAULT_DARK: ThemeId = 'graphite-dark'

const STORAGE_KEY = 'ui:theme'
const STORAGE_KEY_LIGHT = 'ui:theme-light'
const STORAGE_KEY_DARK = 'ui:theme-dark'
/** 主题变化事件：Shiki 之外的"需要按主题重算"的订阅方监听它。 */
export const THEME_CHANGE_EVENT = 'gnote:themechange'

const THEME_IDS = Object.keys(THEMES) as ThemeId[]

function isThemeId(v: unknown): v is ThemeId {
  return typeof v === 'string' && (THEME_IDS as string[]).includes(v)
}

function isThemeSetting(v: unknown): v is ThemeSetting {
  return v === 'system' || isThemeId(v)
}

function isLightId(v: unknown): v is ThemeId {
  return isThemeId(v) && (LIGHT_THEME_IDS as string[]).includes(v)
}

function isDarkId(v: unknown): v is ThemeId {
  return isThemeId(v) && (DARK_THEME_IDS as string[]).includes(v)
}

/**
 * 读设置镜象，兼容第十九轮前的旧值（`light` / `dark` 是当时的具体主题 id，
 * 迁移到新体系后分别映射到 paper / graphite-dark）。
 */
function readSettingMirror(): ThemeSetting {
  try {
    const v = localStorage.getItem(STORAGE_KEY)
    if (v === 'light') return 'paper'
    if (v === 'dark') return 'graphite-dark'
    return isThemeSetting(v) ? v : 'system'
  } catch {
    // 隐私模式下 localStorage 可能抛异常：主题不是关键功能，退回 system 即可。
    return 'system'
  }
}

function readFamilyMirror(
  key: string,
  fallback: ThemeId,
  isOfFamily: (v: unknown) => v is ThemeId,
): ThemeId {
  try {
    const v = localStorage.getItem(key)
    return isOfFamily(v) ? v : fallback
  } catch {
    return fallback
  }
}

function writeMirror(key: string, v: string): void {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* 写不进就算了：真源在服务端，镜象只影响下次首屏。 */
  }
}

const mql =
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-color-scheme: dark)')
    : null

/** 当前设置（7 态）。 */
export const theme = ref<ThemeSetting>(readSettingMirror())

/** 跟随系统且 OS 浅色时使用的主题。 */
export const themeLight = ref<ThemeId>(readFamilyMirror(STORAGE_KEY_LIGHT, DEFAULT_LIGHT, isLightId))

/** 跟随系统且 OS 深色时使用的主题。 */
export const themeDark = ref<ThemeId>(readFamilyMirror(STORAGE_KEY_DARK, DEFAULT_DARK, isDarkId))

/** 系统当前是深色吗（仅 `system` 态下有意义）。 */
export const systemDark = ref<boolean>(mql ? mql.matches : false)

/** 实际呈现的主题（把 `system` 解析掉）。 */
export const resolvedTheme = ref<ThemeId>(
  theme.value === 'system' ? (systemDark.value ? themeDark.value : themeLight.value) : theme.value,
)

/** 把设置解析成具体主题。`system` → 按 OS 深浅取 theme_dark / theme_light。 */
function resolveSetting(s: ThemeSetting): ThemeId {
  if (s !== 'system') return s
  return systemDark.value ? themeDark.value : themeLight.value
}

/**
 * 把主题写到根元素。
 *
 * 三处必须一起写，缺一处就会出现"半个界面变了色"：
 *   ① `data-theme` —— CSS 变量的选择器（唯一真源），**只写已解析的具体主题**
 *     （`system` 不进 DOM，CSS 无需为它复制整套令牌）；
 *   ② `class="dark"` —— 深色三套共用的族标记。**markdown.css 的 Shiki 规则
 *     按它分流浅 / 深两族变量**（`:root.dark .markdown-body .shiki`），新增
 *     同族主题自动继承、无需改 CSS；也顺带给"只能读类名"的遗留逻辑兜底；
 *   ③ `<meta name="theme-color">` —— 移动端状态栏 / PWA 标题栏配色，
 *      取自 THEMES 注册表（新增主题时不用再来这里补一条）。
 */
function apply(): void {
  // 状态解析先于 DOM 守卫：resolvedTheme 是"实际呈现哪套"的纯状态，无 DOM
  // 环境（SSR / node 单测）同样要解析正确 —— 消费方（设置窗体回显等）读的是
  // 这个 ref，与 document 是否存在无关。浏览器行为不变（document 恒存在）。
  const id: ThemeId = resolveSetting(theme.value)
  resolvedTheme.value = id

  if (typeof document === 'undefined') return

  const root = document.documentElement
  root.setAttribute('data-theme', id)

  root.classList.toggle('dark', THEMES[id].dark)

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

/** 切换显式主题（设置窗体主题卡调用）。 */
export function setTheme(next: ThemeSetting): void {
  theme.value = next
}

/** 设置"跟随系统时的浅色主题"（设置窗体调用）。 */
export function setThemeLight(id: ThemeId): void {
  themeLight.value = id
}

/** 设置"跟随系统时的深色主题"（设置窗体调用）。 */
export function setThemeDark(id: ThemeId): void {
  themeDark.value = id
}

/** 当前实际呈现主题的展示名（设置窗体"当前主题"行用）。 */
export const resolvedThemeLabel = computed(() => THEMES[resolvedTheme.value].label)

watch([theme, systemDark, themeLight, themeDark], apply, { immediate: true })

if (mql) {
  // 只监听系统主题变化（不是每次都重设 theme）：`system` 态下要实时跟随，
  // 用户不重启应用也该生效。`data-theme` 写的是解析后的具体主题，故系统主题
  // 一变这里重跑 apply 即可换肤（不需要刷新，也不依赖 CSS 媒体查询再复制
  // 一套深色令牌）。addEventListener 是标准 API，不支持的老浏览器走降级分支。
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
    const res = await api.get<{ theme?: string; theme_light?: string; theme_dark?: string }>('/api/preferences')
    const v = res?.theme
    // 服务端值与本地镜象一致时也要走一次 apply：此时 apply 已经跑过（immediate），
    // 直接赋同样的值不会触发 watch，故仅在不一致时才需要动作。
    if (isThemeSetting(v) && v !== theme.value) theme.value = v
    if (isLightId(res?.theme_light) && res.theme_light !== themeLight.value) {
      themeLight.value = res.theme_light
    }
    if (isDarkId(res?.theme_dark) && res.theme_dark !== themeDark.value) {
      themeDark.value = res.theme_dark
    }
    writeMirror(STORAGE_KEY, theme.value)
    writeMirror(STORAGE_KEY_LIGHT, themeLight.value)
    writeMirror(STORAGE_KEY_DARK, themeDark.value)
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
  writeMirror(STORAGE_KEY, v)
  void api.put('/api/preferences', { theme: v }).catch(() => {})
})

watch(themeLight, (v) => {
  writeMirror(STORAGE_KEY_LIGHT, v)
  void api.put('/api/preferences', { theme_light: v }).catch(() => {})
})

watch(themeDark, (v) => {
  writeMirror(STORAGE_KEY_DARK, v)
  void api.put('/api/preferences', { theme_dark: v }).catch(() => {})
})
