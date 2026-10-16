// 4.6.1 主题系统：浅色 / 深色 / 跟随系统。
//
// 技术选型见方案书 4.6.1：**CSS 变量 + 根元素 `data-theme` 属性**，切换只覆盖
// 变量值，不重建任何样式规则。这里只负责"决定用哪个值 + 写到根元素"，不做任何
// 视觉定义（视觉全在 styles/tokens.css）。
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
export const resolvedTheme = ref<'light' | 'dark'>(
  theme.value === 'system' ? (systemDark.value ? 'dark' : 'light') : theme.value,
)

const THEME_COLOR = { light: '#fafafa', dark: '#1a1a1a' }

/**
 * 把主题写到根元素。
 *
 * 三处必须一起写，缺一处就会出现"半个界面变了色"：
 *   ① `data-theme` —— CSS 变量的选择器（唯一真源）；
 *   ② `class="dark"` —— 给"只能读类名"的遗留逻辑兜底（Shiki 已改为双主题
 *      CSS 变量，不再依赖它；保留是为了不破坏任何第三方 / 后续接入）；
 *   ③ `<meta name="theme-color">` —— 移动端状态栏 / PWA 标题栏配色。
 *      它当前在 index.html 里写死 `#ffffff`，深色下状态栏仍是白的，
 *      是"深色模式没做完"的典型表现。
 */
function apply(): void {
  if (typeof document === 'undefined') return

  // `system` 直接交给 CSS 的 @media 处理：不把它解析成 light/dark 再写死，
  // 否则用户改系统主题时界面不会跟着变（得刷新才行）。
  const attr: string = theme.value
  const root = document.documentElement
  root.setAttribute('data-theme', attr)

  const dark = attr === 'dark' || (attr === 'system' && systemDark.value)
  root.classList.toggle('dark', dark)
  resolvedTheme.value = dark ? 'dark' : 'light'

  let meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (!meta) {
    meta = document.createElement('meta')
    meta.name = 'theme-color'
    document.head.appendChild(meta)
  }
  meta.content = dark ? THEME_COLOR.dark : THEME_COLOR.light

  // 通知订阅方。同步派发即可 —— 监听方（如代码块）要做的事都很轻。
  window.dispatchEvent(new CustomEvent(THEME_CHANGE_EVENT, { detail: { theme: attr, dark } }))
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
      theme.value === 'light'
        ? '浅色主题'
        : theme.value === 'dark'
          ? '深色主题'
          : `跟随系统（当前${systemDark.value ? '深色' : '浅色'}）`
  },
  { immediate: true },
)

watch([theme, systemDark], apply, { immediate: true })

if (mql) {
  // 只监听系统主题变化（不是每次都重设 theme）：`system` 态下要实时跟随，
  // 用户不重启应用也该生效。addEventListener 是标准 API，不支持的老浏览器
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
