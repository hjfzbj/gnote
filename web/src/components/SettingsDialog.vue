<script setup lang="ts">
// 4.4.1 ④ / 4.6.1 / **4.9**：设置窗体（全局唯一）。
//
// ── 布局口径（Salt Design System「Preferences Dialog」+ VS Code / Zed 设置）──
//
// 行业最佳实践的三件套，本窗体按此实现：
//   ① **左分类导航 + 右内容Pane**：设置会持续增长，导航与内容分离后新增
//      分类只是往 CATEGORIES 加一行，不动布局；
//   ② **即时生效，无保存按钮栏**：Salt 明文"改完即生效的偏好不需要按钮栏，
//      有保存栏反而多一步确认"。主题、字号、开关都是这类 —— 点完立刻生效；
//   ③ **关闭按钮在右上角**，Esc / 点遮罩均可关闭，焦点进入窗体、关闭后归还。
//
// 【M3 第 6 批】4.9 的**全部**配置区域在本批收口：主题 / 历史版本 / 数据库
// 备份 / 附件管理 / 快捷键参考 / 写作目标 / 打字机模式 / 编辑器字号 / 安全 /
// 数据 / 时区。
//
// ── 归属（4.9 验收 C 项 + 5.16，硬规定）──
//
// 本窗体里的每一项都必须是 `preferences` 白名单里的键（跨设备同步）。
// 多标签、最近查看、导航栈这类**纯本地临时状态**归 4.8，存 `localStorage`，
// **不得**出现在本窗体里 —— 4.9 的验收 C 项专门把守这一条。
//
// 白名单外的键一律会被服务端 400 拒绝，故本文件里出现的每个 key 都要能在
// 方案书 5.16 的表里找到。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  ArrowLeftRight,
  CircleCheck,
  Database,
  Download,
  HardDriveDownload,
  Info,
  Keyboard,
  Palette,
  Paperclip,
  PenLine,
  RotateCcw,
  ShieldCheck,
  Trash2,
  Type,
  X,
} from '@lucide/vue'
import {
  DARK_THEME_IDS,
  LIGHT_THEME_IDS,
  THEMES,
  resolvedTheme,
  setTheme,
  setThemeDark,
  setThemeLight,
  systemDark,
  theme,
  themeDark,
  themeLight,
  type ThemeId,
} from '../theme'
import ThemeCard from './ThemeCard.vue'
import { api, downloadFile } from '../api/client'
// 【第六十一轮】排版四项的落点（写 `:root` 的 `--ed-*` / `--content-max-width`）。
import { applyTypography } from '../state/typography'
import { bindingRows, prettyCombo } from '../composables/useKeybindings'
import { pushToast } from '../ui/toast'
// 【第 31 轮】退出登录的唯一出口（服务端清 Cookie + 整页跳转丢弃内存态）。
import { logoutNow } from '../state/session'
// 【第十一轮】界面动效偏好：系统 reduce 时可在本机覆盖，见 state/motion.ts。
import {
  motionMode,
  setMotionMode,
  systemPrefersReduced,
  type MotionMode,
} from '../state/motion'
import type { BackupInfo, DailyStatItem } from '@shared/types'

const props = defineProps<{
  /** false 时不渲染（与 ConfirmDialog 同形态：由调用方持有开合状态）。 */
  open: boolean
  /**
   * 打开时落到哪一栏（4.9 分类 id）。
   *
   * 用途：侧边栏"写作统计"入口要直接落到「写作」栏的完整热图（4.10 把完整
   * 写作统计的桌面入口定在设置页）。不给则回「外观」。
   *
   * **只在每次打开时生效一次**：用户手动点到别的栏后再关再开，应当回到默认
   * 栏而不是被上一次的外部请求钉住。
   */
  initialCategory?: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
  /** 打开快捷键参考面板（它要能被 `Ctrl+/` 从任何地方呼出，故是独立模态）。 */
  (e: 'shortcuts'): void
}>()

const router = useRouter()

/** 4.9 的分类导航。图标与顺序在此处唯一定义。 */
const CATEGORIES: { id: string; label: string }[] = [
  { id: 'appearance', label: '外观' },
  { id: 'editor', label: '编辑器' },
  { id: 'writing', label: '写作' },
  { id: 'history', label: '历史版本' },
  { id: 'backup', label: '数据库备份' },
  { id: 'attachments', label: '附件' },
  { id: 'shortcuts', label: '快捷键' },
  { id: 'security', label: '安全' },
  // 预览版发布：用户与测试者要能直接确认自己跑的是哪个 RC。
  { id: 'about', label: '关于' },
]
const activeCategory = ref('appearance')

/*
 * 【第十一轮】界面动效三档。
 *
 * 系统偏好只决定 `system` 这一档的默认值；`full` / `reduced` 是用户对本机的
 * 显式覆盖。行业里 macOS 的「减少动态效果」、VS Code 的
 * `workbench.reduceMotion`、Notion 的动效开关都是这个形状。
 */
const MOTION_MODES: { id: MotionMode; label: string; hint: string }[] = [
  { id: 'system', label: '跟随系统', hint: '按操作系统的「减少动态效果」设置自动决定' },
  { id: 'full', label: '完整动画', hint: '始终显示侧栏折叠与面板弹出的位移动画' },
  { id: 'reduced', label: '减少动画', hint: '只保留淡入淡出，不做位移' },
]
const motionHint = computed(() => {
  const reduced = systemPrefersReduced.value
  const sys = reduced ? '系统当前要求减少动态效果' : '系统未要求减少动态效果'
  if (motionMode.value === 'system') {
    return `${sys}。本档按系统决定，${reduced ? '因此只保留淡入淡出' : '因此显示完整动画'}。`
  }
  if (motionMode.value === 'full') {
    return `${sys}；已按你的选择在本机显示完整动画。`
  }
  return '已按你的选择减少动画：只保留淡入淡出，不做位移。'
})
const navEl = ref<HTMLElement | null>(null)

/*
 * 【第五十五轮】横滑档（窄屏）下把当前分类滚进可见区。
 *
 * 九个分类在 375px 屏上只能露出四个左右。外部指定落点（侧边栏「写作统计」
 * → 写作栏）时，若当前项在可视区外，用户看到的是"内容变了但没有任何一个
 * chip 高亮" —— 比没有导航更让人困惑。
 *
 * `block: 'nearest'` + `inline: 'nearest'`：窄屏只处理横向，不纵向滚窗体；
 * 竖排档（≥561px）下 `inline` 无横向可滚，效果为零 —— 一条代码两个形态都对。
 *
 * 由「切换分类」的 watch 与「打开窗体」两处调用（后者走 `onOpen` 的 rAF：
 * 那一刻 `v-if` 刚渲染出导航，直接查 DOM 还查不到）。
 */
function scrollNavIntoView(): void {
  const el = navEl.value?.querySelector<HTMLElement>('.st-nav-item.is-active')
  if (el && typeof el.scrollIntoView === 'function') {
    el.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
}
watch(activeCategory, scrollNavIntoView)

const dialogEl = ref<HTMLElement | null>(null)
const switchEl = ref<HTMLElement | null>(null)

// ── preferences（5.16 白名单内，跨设备同步）────────────────────────────
interface Prefs {
  typewriter_mode?: boolean
  editor_font_size?: number
  /* 【第六十一轮】排版三件 + 默认打开方式（见 state/typography.ts）。 */
  editor_font_family?: string
  editor_line_height?: string
  /*
   * `editor_line_width` **不在本窗体编辑**（第六十二轮）：行宽的唯一入口是编辑区
   * 工具栏的「宽度」按钮。字段仍在服务端白名单里（跨设备同步那份值），这里不读
   * 也不写 —— 少一个入口，就少一处"设置写 960、按钮按 800 判断"的分叉。
   */
  default_open_mode?: string
  /* 【第六十三轮】010_reading_editor_prefs.sql：阅读态排版两项 + 行为三项。 */
  editor_paragraph_spacing?: string
  editor_first_line_indent?: string
  strict_line_breaks?: boolean
  show_line_numbers?: boolean
  spellcheck?: boolean
  /* 【第十三轮】窄宽模式正文列宽度（640–960）。 */
  editor_narrow_width?: number
  daily_word_goal?: number
  timezone?: string
  history_enabled?: boolean
  history_retain_days?: number
  history_max_versions?: number
  history_dedup_minutes?: number
  backup_enabled?: boolean
  backup_interval_hours?: number
  backup_retain_count?: number
  backup_dir?: string
}

const prefs = ref<Prefs>({})

/**
 * 应用版本元数据（设置 → 关于）。
 *
 * 版本号由服务端 /api/version 单一真源提供，前端不硬编码第二份；读不到时
 * 显示占位而不是编一个数字 —— 编出来的版本号比没有更危险。
 */
const appInfo = ref<{ version?: string; channel?: string; prerelease?: boolean }>({})
async function loadAppInfo(): Promise<void> {
  try {
    appInfo.value = (await api.get<{ version: string; channel: string; prerelease: boolean }>(
      '/api/version',
    )) ?? {}
  } catch {
    appInfo.value = {}
  }
}

async function loadPrefs(): Promise<void> {
  try {
    prefs.value = (await api.get<Prefs>('/api/preferences')) ?? {}
    // 【第六十一轮】打开设置时对齐一次排版：可能是另一台设备改的值，
    // 也可能是启动期那次 `loadTypography` 失败（服务重启中）。
    applyTypography(prefs.value)
  } catch {
    /* 取不到就用默认值：设置页显示默认值仍可操作，只是不持久 */
  }
}

/**
 * 写入一项偏好（即时生效）。
 *
 * 失败一律给 Toast 并**回滚内存值**：静默失败会让"设置了没保存"变成
 * 只有在换设备时才暴露的问题。
 *
 * 【第六十一轮】成功后补一次 `applyTypography`：排版四项是**即时预览**类设置，
 * 用户按下"衬线"就应当当场看到正文变字形 —— 若要关掉设置窗才生效，就等于
 * 让用户盲选（这与主题卡片的即时切换不一致）。
 */
async function putPref<K extends keyof Prefs>(key: K, value: Prefs[K]): Promise<void> {
  const prev = prefs.value[key]
  prefs.value = { ...prefs.value, [key]: value }
  try {
    await api.put('/api/preferences', { [key]: value })
    applyTypography(prefs.value)
  } catch (e) {
    prefs.value = { ...prefs.value, [key]: prev }
    applyTypography(prefs.value)
    pushToast(e instanceof Error ? e.message : '设置保存失败', 'error')
  }
}

// ── 附件（4.9：总占用 + 待清理队列 + 立即清理）─────────────────────────
interface OrphanQueue {
  count: number
  totalBytes: number
  truncated: boolean
  items: { uid: string; filename: string; size: number; orphanedAt: string }[]
}
const orphans = ref<OrphanQueue | null>(null)

async function loadOrphans(): Promise<void> {
  try {
    // 【第二十二轮审查修正】`api.get` **默认已剥掉响应体的 `data` 外层**
    // （见 api/client.ts 的 request），这里拿到的直接就是 OrphanQueue。
    //
    // 原写法是 `api.get<{ data?: OrphanQueue }>` 再读 `r.data` —— 类型断言骗过了
    // `vue-tsc`，运行时 `r.data` 恒为 undefined，于是设置页「附件」栏永远显示
    // "加载中…"、"立即清理"按钮永远禁用（`!orphans` 恒真）。同文件的热图取数
    // 是同一个错，一并改掉。
    orphans.value = (await api.get<OrphanQueue>('/api/attachments/orphans?limit=200')) ?? null
  } catch {
    orphans.value = null
  }
}

/** 立即清理（4.12：破坏性、不可撤销 → 二次确认由父级 ConfirmDialog 承担）。 */
const purgeOpen = ref(false)

async function doPurge(): Promise<void> {
  purgeOpen.value = false
  try {
    await api.del<{ deleted?: number; freedBytes?: number }>('/api/attachments/orphans')
    pushToast('待清理队列已清空', 'info')
    await loadOrphans()
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '清理失败', 'error')
  }
}

// ── 写作热图（4.10：设置页是"完整版"，侧边栏是迷你版）──────────────────
//
// 【第二十二轮审查修正】原实现有三处不符 5.8.4，均已改：
//  ① 取数写成 `api.get<{ data?: DailyStatItem[] }>` 再读 `r.data` —— `api.get`
//     **默认已剥 `data`**，故 `r.data` 恒为 undefined，热图永远空转（界面永远
//     停在"开始写作后这里会出现热力图"，连"你确实没写"与"取数坏了"都分不开）；
//  ② `toISOString().slice(0, 10)` 取的是 **UTC 日**：东八区 00:00–08:00 会退回
//     前一天，整段 120 天区间集体偏移一天（5.8.1 要求按浏览器本地时区）；
//  ③ 服务端只返回**有记录**的日期，原实现直接 `v-for` 渲染 ⇒ 格子数 ≠ 天数，
//     颜色与日期整体错位。5.8.4 明文"无记录的日子由前端补 0"。
//
// 另外补上 5.8.4 要求的交互：**点某一天 → 该天创建的笔记列表**。
const HEAT_DAYS = 120

/** 浏览器**本地时区**的 `YYYY-MM-DD`（不能用 `toISOString`，那是 UTC 日）。 */
function isoDay(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/**
 * RFC3339 UTC 串（`YYYY-MM-DDTHH:mm:ssZ`，**无毫秒**）。
 *
 * 为什么必须自己拼而不用 `toISOString()`：后端时间列由 `NowISO()` 写成
 * `2006-01-02T15:04:05Z`，而 `/api/notes` 的 `from` / `to` 是**字符串范围比较**。
 * 带毫秒的 `…T23:59:59.999Z` 与无毫秒的 `…T23:59:59Z` 比较时，第 20 个字符
 * `'Z'`(0x5A) > `'.'`(0x2E)，于是**当天最后一秒创建的笔记会被判成越界**。
 */
function rfc3339(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return (
    `${d.getUTCFullYear()}-${p(d.getUTCMonth() + 1)}-${p(d.getUTCDate())}` +
    `T${p(d.getUTCHours())}:${p(d.getUTCMinutes())}:${p(d.getUTCSeconds())}Z`
  )
}

interface HeatCell {
  date: string
  words: number
}

/** 补齐后的 120 个格子（含 0）。补零在前端做，见 5.8.4。 */
const heat = ref<HeatCell[]>([])
/** 三态而不是"空数组"：区分「加载中」「取数失败」「确实没写」。 */
const heatState = ref<'loading' | 'ready' | 'error'>('loading')
const heatTotal = computed(() => heat.value.reduce((s, c) => s + c.words, 0))

/*
 * ── 【第七十八轮】写作统计的**头部三项数字** ────────────────────────
 *
 * 此前这一栏只有"目标输入框 + 时区 + 一张热图"。热图回答的是"哪天写了"，
 * 而用户真正想知道的是"今天写了多少 / 坚持了几天 / 这一阵总共多少"——
 * 这三件事一张格子图读不出来（要自己数格子）。
 *
 * 行业口径（Bear 的统计卡、Day One 的 Streak、GitHub 的 contribution 摘要、
 * 微信读书的周报）：**先给结论数字，再给明细图**。故在热图上方补三张数字卡。
 *
 * 数据全部来自已取回的热图数组与本地偏好，**不新增请求**：
 *   · 今日 = 最后一格（区间终点恒为今天）；
 *   · 连续 = 从今天往前数连续 `words > 0` 的天数（今天还没写时不判死，
 *     从昨天起算 —— 与侧栏迷你面板 `WritingStatsPanel` 同一口径）；
 *   · 近 120 天 = 求和。
 */
const wordsToday = computed(() => heat.value[heat.value.length - 1]?.words ?? 0)
const activeDays = computed(() => heat.value.filter((c) => c.words > 0).length)
const bestDay = computed(() => heat.value.reduce((m, c) => Math.max(m, c.words), 0))
/** 今日目标进度（0–100 的整数）。未设目标时为 0。 */
const goalPct = computed(() => {
  const goal = wordGoal.value
  if (!goal || goal <= 0) return 0
  return Math.min(100, Math.round((wordsToday.value / goal) * 100))
})

const streakDays = computed(() => {
  const cells = heat.value
  if (cells.length === 0) return 0
  // 今天没写不算断连：从昨天开始数（否则每天打开都会先看到归零）。
  let i = cells.length - 1
  if (cells[i].words <= 0) i -= 1
  let n = 0
  for (; i >= 0; i--) {
    if (cells[i].words > 0) n += 1
    else break
  }
  return n
})

/**
 * 网格的 roving tabindex：**整张热图只占一个 Tab 站**。
 *
 * 120 个可点击格子若都进 Tab 序列，键盘用户要按 120 次才能走出这一栏。
 * WAI-ARIA grid 与 GitHub 贡献图的通行做法是：只有当前格 `tabindex=0`，
 * 其余 `-1`，进入后用方向键移动。
 */
const heatFocus = ref(HEAT_DAYS - 1)
const heatEls = ref<(HTMLElement | null)[]>([])

function setHeatEl(el: unknown, i: number): void {
  heatEls.value[i] = (el as HTMLElement | null) ?? null
}

async function loadHeat(): Promise<void> {
  const end = new Date()
  const start = new Date(end.getFullYear(), end.getMonth(), end.getDate() - (HEAT_DAYS - 1))
  heatState.value = 'loading'
  try {
    const rows = await api.get<DailyStatItem[]>(
      `/api/stats/heatmap?from=${isoDay(start)}&to=${isoDay(end)}`,
    )
    const byDate = new Map((rows ?? []).map((r) => [r.date, r.wordsAdded]))
    const cells: HeatCell[] = []
    for (let i = HEAT_DAYS - 1; i >= 0; i--) {
      const d = new Date(end.getFullYear(), end.getMonth(), end.getDate() - i)
      const key = isoDay(d)
      cells.push({ date: key, words: byDate.get(key) ?? 0 })
    }
    heat.value = cells
    heatFocus.value = cells.length - 1
    heatState.value = 'ready'
  } catch {
    heat.value = []
    heatState.value = 'error'
  }
}

/** WAI-ARIA grid 惯例：方向键在格子间移动，Home / End 到两端。 */
function onHeatKey(e: KeyboardEvent): void {
  const n = heat.value.length
  if (n === 0) return
  const cur = heatFocus.value
  let i = cur
  if (e.key === 'ArrowRight') i = Math.min(n - 1, cur + 1)
  else if (e.key === 'ArrowLeft') i = Math.max(0, cur - 1)
  else if (e.key === 'Home') i = 0
  else if (e.key === 'End') i = n - 1
  else return
  e.preventDefault()
  heatFocus.value = i
  heatEls.value[i]?.focus()
}

/**
 * 5.8.4：热图某天 → 跳到**该天创建**的笔记列表
 * （`GET /api/notes?sort=created&from=<当天起>&to=<当天止>`）。
 *
 * `from` / `to` 必须是 UTC 时刻而不是 `YYYY-MM-DD`：`created_at` 存的是
 * `2026-02-19T12:34:56Z` 这种串，`to=2026-02-19` 用 `<=` 比较**匹配不到任何一行**。
 */
function openHeatDay(date: string): void {
  const [y, m, d] = date.split('-').map(Number)
  const start = new Date(y, m - 1, d, 0, 0, 0)
  const end = new Date(y, m - 1, d, 23, 59, 59)
  emit('close')
  void router.push({
    path: '/',
    query: { sort: 'created', order: 'desc', from: rfc3339(start), to: rfc3339(end) },
  })
}

function bytesText(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function levelOf(words: number): number {
  if (words <= 0) return 0
  if (words < 200) return 1
  if (words < 800) return 2
  if (words < 2000) return 3
  return 4
}

// ── 模态通用行为（与 ConfirmDialog 同口径，4.12 / 4.13）─────────────────
let prevOverflow = ''
let prevFocus: HTMLElement | null = null

function lockScroll(): void {
  prevOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
}
function unlockScroll(): void {
  document.body.style.overflow = prevOverflow
}

function onOpen(): void {
  // 外部指定的落点（如侧边栏"写作统计"→「写作」栏）只在**本次打开**生效。
  if (props.initialCategory && CATEGORIES.some((c) => c.id === props.initialCategory)) {
    activeCategory.value = props.initialCategory
  }
  prevFocus = document.activeElement as HTMLElement | null
  lockScroll()
  document.addEventListener('keydown', onKeydown, true)
  void loadPrefs()
  void loadHeat()
  void loadOrphans()
  void loadAppInfo()
  window.requestAnimationFrame(() => {
    switchEl.value?.focus()
    // 窄屏横滑导航：让当前分类（可能是外部指定的落点）落在可视区内。
    scrollNavIntoView()
  })
}

function onClose(): void {
  document.removeEventListener('keydown', onKeydown, true)
  unlockScroll()
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
}

watch(
  () => props.open,
  (v) => {
    if (v) onOpen()
    else onClose()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (props.open) onClose()
})

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
    return
  }
  if (e.key === 'Tab' && dialogEl.value) {
    const items = dialogEl.value.querySelectorAll<HTMLElement>(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    )
    if (items.length === 0) return
    const first = items[0]
    const last = items[items.length - 1]
    if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    } else if (e.shiftKey && document.activeElement === first) {
      e.preventDefault()
      last.focus()
    }
  }
}

// ── 主题选择逻辑（4.6.1）───────────────────────────────────────────────

const followSystem = computed(() => theme.value === 'system')

function toggleFollowSystem(): void {
  setTheme(followSystem.value ? resolvedTheme.value : 'system')
}
function pickLight(id: ThemeId): void {
  if (followSystem.value) setThemeLight(id)
  else setTheme(id)
}
function pickDark(id: ThemeId): void {
  if (followSystem.value) setThemeDark(id)
  else setTheme(id)
}
function isActive(id: ThemeId): boolean {
  if (followSystem.value) {
    return LIGHT_THEME_IDS.includes(id) ? themeLight.value === id : themeDark.value === id
  }
  return resolvedTheme.value === id
}
const currentLabel = computed(() => {
  const t = THEMES[resolvedTheme.value]
  return followSystem.value
    ? `${t.label}（跟随系统·当前${systemDark.value ? '深色' : '浅色'}）`
    : t.label
})

// ── 派生取值（缺省值统一在这里，避免模板里散落 ?? x）────────────────────
const typewriterOn = computed(() => prefs.value.typewriter_mode === true)
const fontSize = computed(() => prefs.value.editor_font_size ?? 16)
const fontFamily = computed(() => prefs.value.editor_font_family ?? 'sans')
const lineHeight = computed(() => prefs.value.editor_line_height ?? '1.7')
const openMode = computed(() => prefs.value.default_open_mode ?? 'preview')
const paraGap = computed(() => prefs.value.editor_paragraph_spacing ?? '0')
const firstIndent = computed(() => prefs.value.editor_first_line_indent ?? '0')
const strictBreaks = computed(() => prefs.value.strict_line_breaks === true)
const showLineNumbers = computed(() => prefs.value.show_line_numbers === true)
const spellcheck = computed(() => prefs.value.spellcheck === true)
/** 【第十三轮】窄宽模式正文列宽度（640–960，默认 800）。 */
const narrowWidth = computed(() => prefs.value.editor_narrow_width ?? 800)

/*
 * 【第六十一轮】排版的档位表。**只列常用档位，不用连续滑杆**：
 * 字号给 5 档（14/16/18/20/22），与 Apple Notes 的滑杆相比略粗，但可点、
 * 可键盘、可跨设备复现（滑杆的连续值在多设备间会产生 15.5px 这种没有意义的差异）。
 * 行距与行宽同理，三/四档足够覆盖"紧凑 / 标准 / 宽松"的诉求。
 */
const FONT_SIZES = [14, 16, 18, 20, 22]
/*
 * 【第十三轮】窄宽模式正文列宽度的档位。
 *
 * 行业标准最佳舒适阅读行宽：Bringhurst 45–75 字符；中文 16px 约 30–45 字/行
 * ≈ 480–720px；英文 16px 约 600–900px。取 640–960 覆盖中英文舒适区，
 * 5 档每档差 80px，与字号档位同一粗细。
 */
const NARROW_WIDTHS = [640, 720, 800, 880, 960]
const FONT_FAMILIES = [
  { id: 'sans', label: '无衬线', hint: '系统 UI 字体（默认）：笔画均匀、屏幕可读性最好' },
  { id: 'serif', label: '衬线', hint: '宋体 / 思源宋体：长文阅读更稳，纸感' },
  { id: 'mono', label: '等宽', hint: '字符等宽：表格与代码对齐，中文略松散' },
]
const LINE_HEIGHTS = [
  { id: '1.5', label: '紧凑' },
  { id: '1.7', label: '标准' },
  { id: '2', label: '宽松' },
]
/** 第六十三轮：段落间距 / 首行缩进，档位与后端 enumPref 同源（单位 em）。 */
const PARA_GAPS = [
  { id: '0', label: '无' },
  { id: '0.5', label: '半行' },
  { id: '1', label: '一行' },
]
const FIRST_INDENTS = [
  { id: '0', label: '不缩进' },
  { id: '2', label: '两字符' },
]
const wordGoal = computed(() => prefs.value.daily_word_goal ?? 0)
const timezone = computed(() => prefs.value.timezone ?? 'Asia/Shanghai')
const historyOn = computed(() => prefs.value.history_enabled !== false)
const historyDays = computed(() => prefs.value.history_retain_days ?? 30)
const historyMax = computed(() => prefs.value.history_max_versions ?? 30)
const historyDedup = computed(() => prefs.value.history_dedup_minutes ?? 15)
const backupOn = computed(() => prefs.value.backup_enabled === true)
const backupHours = computed(() => prefs.value.backup_interval_hours ?? 24)
const backupCount = computed(() => prefs.value.backup_retain_count ?? 7)
const backupDir = computed(() => prefs.value.backup_dir ?? '')

// ── 5.12 备份列表 / 立即备份 / 下载（第八十轮）────────────────────────
//
// 【为什么这块必须补】此前设置里有三个备份偏好，但**前端一次都没调用过
// `/api/backup*`**：用户看不到"最后一次备份是什么时候"、没法手动触发、
// 更没法把备份带走。而备份目录在服务端的 `{DATA_DIR}/backups/` 下 ——
// 本产品是"解压双击单个二进制、用浏览器操作"，很多用户没有命令行去拷。
// 结果是"我有备份"和"我能迁移"是两件事，迁移时卡在这里。
//
// 下载走已有的 `downloadFile`（它接住了迅雷按路径拦截、文件名回落这些坑），
// 归档本身是**已有的备份目录**，不新造导出格式 —— 备份与可迁移是同一样东西。
const backups = ref<BackupInfo[]>([])
const backupLoading = ref(false)
const backupRunning = ref(false)
/** inline 二次确认：点一次"删除"变成"确认删除"，避免为低频操作再拉一个模态。 */
const backupConfirm = ref<string | null>(null)

async function loadBackups(): Promise<void> {
  backupLoading.value = true
  try {
    backups.value = await api.get<BackupInfo[]>('/api/backups')
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '读取备份列表失败', 'error')
  } finally {
    backupLoading.value = false
  }
}

/*
 * 何时取列表：**只在真的要看这一栏时**。
 *
 * 备份目录可以被指到网络盘（`backup_dir` 是用户填的绝对路径），`ListBackups`
 * 要对每一份做 stat/读 manifest —— 跟着设置窗一起加载会让"打开设置"这个
 * 最高频动作去等一个网络盘。这与「写作统计」跟着 onOpen 一把取是不同的
 * 取舍：热图是本机 SQLite 的一次聚合，备份列表不是。
 *
 * `immediate: true` + 判 `props.open` 是必要的：外部可以把落点设成
 * `backup`（`onOpen` 里改 `activeCategory`），而本 watch 注册晚于那次改动，
 * 不加 immediate 就永远等不到"变成 backup"这一刻，列表会空着。
 */
watch(
  [() => props.open, activeCategory],
  ([open, cat]) => {
    if (open && cat === 'backup') void loadBackups()
  },
  { immediate: true },
)

async function backupNow(): Promise<void> {
  if (backupRunning.value) return
  backupRunning.value = true
  try {
    // 202 + jobId + 轮询（6.5）。`VACUUM INTO` 没有中间进度，界面只显示忙态。
    const { jobId } = await api.post<{ jobId: string }>('/api/backup', {})
    let done = false
    for (let i = 0; i < 300 && !done; i++) {
      await new Promise((r) => setTimeout(r, 400))
      const st = await api.get<{ status: string; error?: string }>(`/api/backup/${jobId}`)
      if (st.status === 'done') done = true
      else if (st.status === 'failed') throw new Error(st.error || '备份失败')
    }
    if (!done) throw new Error('备份超时（仍在后台进行，可稍后刷新列表）')
    await loadBackups()
    pushToast('备份完成', 'info')
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '备份失败', 'error')
  } finally {
    backupRunning.value = false
  }
}

async function downloadBackup(b: BackupInfo): Promise<void> {
  try {
    await downloadFile(
      `/api/backups/${encodeURIComponent(b.name)}/archive`,
      `${b.name}.zip`,
    )
    pushToast('归档已开始下载，可拷到新机器用 restore 还原', 'info')
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '下载失败', 'error')
  }
}

async function removeBackup(b: BackupInfo): Promise<void> {
  if (backupConfirm.value !== b.name) {
    backupConfirm.value = b.name
    // 3 秒后自动收起：不让"确认删除"长期挂在那里，误触概率会随时间上升。
    window.setTimeout(() => {
      if (backupConfirm.value === b.name) backupConfirm.value = null
    }, 3000)
    return
  }
  backupConfirm.value = null
  try {
    await api.del(`/api/backups/${encodeURIComponent(b.name)}`)
    await loadBackups()
    pushToast('已删除该备份', 'info')
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '删除失败', 'error')
  }
}

/** 只给展示用的体量（1 位小数足够：用户判断的是"占不占地方"）。 */
function fmtSize(n: number): string {
  if (!n) return '—'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function fmtTime(iso: string): string {
  if (!iso) return '未知时间'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 5.16：时区是 IANA 名，给一份常用清单 + 保留手填能力。 */
const TZ_OPTIONS = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Taipei',
  'Asia/Tokyo',
  'Asia/Singapore',
  'Europe/London',
  'Europe/Berlin',
  'America/New_York',
  'America/Los_Angeles',
  'UTC',
]

const keyRows = computed(() => bindingRows())

function openShortcuts(): void {
  emit('shortcuts')
}

function goto(path: string): void {
  emit('close')
  void router.push({ path })
}

// ── 退出登录（第 31 轮）──────────────────────────────────────────────
//
// 两步确认而不是直接退：本产品没有"恢复会话"这回事，误点一次就得重新输密码；
// 而 inline 二次确认（点一次变"确认退出"）是这一栏已有的形态（删除备份同款），
// 不额外叠一层模态。4 秒不确认自动收起，避免一直停在危险态。
const logoutConfirm = ref(false)
const logoutBusy = ref(false)
let logoutTimer: number | undefined

function armLogout(): void {
  logoutConfirm.value = true
  if (logoutTimer !== undefined) window.clearTimeout(logoutTimer)
  logoutTimer = window.setTimeout(() => {
    logoutConfirm.value = false
  }, 4000)
}

async function doLogout(): Promise<void> {
  if (logoutBusy.value) return
  logoutBusy.value = true
  try {
    // 成功时 `logoutNow` 会整页跳转，不会回到这里。
    await logoutNow()
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '退出登录失败，请重试', 'error')
    logoutBusy.value = false
    logoutConfirm.value = false
  }
}

onBeforeUnmount(() => {
  if (logoutTimer !== undefined) window.clearTimeout(logoutTimer)
})
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="st-mask" @click="emit('close')">
      <div
        ref="dialogEl"
        class="st-box"
        role="dialog"
        aria-modal="true"
        aria-label="设置"
        @click.stop
      >
        <header class="st-head">
          <div class="st-head-text">
            <h2 class="st-title">设置</h2>
            <p class="st-sub">当前主题：{{ currentLabel }}</p>
          </div>
          <button
            type="button"
            class="st-close"
            aria-label="关闭设置"
            title="关闭设置（Esc）"
            @click="emit('close')"
          >
            <X :size="16" />
          </button>
        </header>

        <div class="st-body">
          <!-- ① 左：分类导航（窄屏是内容上方的横滑 chip 条，见样式区说明） -->
          <nav ref="navEl" class="st-nav" aria-label="设置分类">
            <button
              v-for="c in CATEGORIES"
              :key="c.id"
              type="button"
              class="st-nav-item"
              :class="{ 'is-active': activeCategory === c.id }"
              :aria-current="activeCategory === c.id ? 'page' : undefined"
              @click="activeCategory = c.id"
            >
              <Palette v-if="c.id === 'appearance'" :size="15" class="st-nav-ico" />
              <Type v-else-if="c.id === 'editor'" :size="15" class="st-nav-ico" />
              <PenLine v-else-if="c.id === 'writing'" :size="15" class="st-nav-ico" />
              <RotateCcw v-else-if="c.id === 'history'" :size="15" class="st-nav-ico" />
              <Database v-else-if="c.id === 'backup'" :size="15" class="st-nav-ico" />
              <Paperclip v-else-if="c.id === 'attachments'" :size="15" class="st-nav-ico" />
              <Keyboard v-else-if="c.id === 'shortcuts'" :size="15" class="st-nav-ico" />
              <ShieldCheck v-else-if="c.id === 'security'" :size="15" class="st-nav-ico" />
              <Info v-else-if="c.id === 'about'" :size="15" class="st-nav-ico" />
              <ArrowLeftRight v-else :size="15" class="st-nav-ico" />
              <span>{{ c.label }}</span>
            </button>
          </nav>

          <!-- ② 右：内容Pane -->
          <section class="st-pane" :aria-label="`${CATEGORIES.find((c) => c.id === activeCategory)?.label ?? ''}设置`">
            <!-- ── 外观（4.6.1）── -->
            <template v-if="activeCategory === 'appearance'">
              <h3 class="st-h3">主题</h3>
              <p class="st-desc">
                选择界面配色。开启"跟随系统"后，按操作系统的浅色 / 深色自动切换，
                并可分别为两者指定主题。
              </p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">跟随系统</span>
                  <span class="st-row-hint">按操作系统外观自动切换浅色 / 深色</span>
                </div>
                <button
                  ref="switchEl"
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="followSystem ? 'true' : 'false'"
                  :aria-label="`跟随系统，当前${followSystem ? '已开启' : '已关闭'}`"
                  @click="toggleFollowSystem"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>

              <template v-if="followSystem">
                <div class="st-group" role="group" aria-label="跟随系统·浅色时使用的主题">
                  <h4 class="st-h4">浅色时使用</h4>
                  <div class="st-cards">
                    <ThemeCard
                      v-for="id in LIGHT_THEME_IDS"
                      :key="id"
                      :id="id"
                      :active="isActive(id)"
                      label-prefix="浅色主题"
                      @pick="pickLight"
                    />
                  </div>
                </div>
                <div class="st-group" role="group" aria-label="跟随系统·深色时使用的主题">
                  <h4 class="st-h4">深色时使用</h4>
                  <div class="st-cards">
                    <ThemeCard
                      v-for="id in DARK_THEME_IDS"
                      :key="id"
                      :id="id"
                      :active="isActive(id)"
                      label-prefix="深色主题"
                      @pick="pickDark"
                    />
                  </div>
                </div>
              </template>
              <template v-else>
                <div class="st-group" role="group" aria-label="浅色主题">
                  <h4 class="st-h4">浅色</h4>
                  <div class="st-cards">
                    <ThemeCard
                      v-for="id in LIGHT_THEME_IDS"
                      :key="id"
                      :id="id"
                      :active="isActive(id)"
                      label-prefix="浅色主题"
                      @pick="pickLight"
                    />
                  </div>
                </div>
                <div class="st-group" role="group" aria-label="深色主题">
                  <h4 class="st-h4">深色</h4>
                  <div class="st-cards">
                    <ThemeCard
                      v-for="id in DARK_THEME_IDS"
                      :key="id"
                      :id="id"
                      :active="isActive(id)"
                      label-prefix="深色主题"
                      @pick="pickDark"
                    />
                  </div>
                </div>
              </template>

              <!--
                【第十一轮 · 界面动效】
                系统「减少动态效果」是默认值，不是不可更改的判决。Windows
                「调整为最佳性能」会让浏览器上报 reduce，而旧实现把全站动画
                压成 1 帧 —— 用户看到的是硬切，且无从得知原因。这里把系统状态
                显示出来，并允许在本机覆盖。
              -->
              <h3 class="st-h3 st-h3-2">界面动效</h3>
              <p class="st-desc">
                控制侧栏折叠、信息面板与属性面板弹出收起时的过渡。减少动画时只保留淡入淡出，不做位移。
              </p>
              <div class="st-seg" role="group" aria-label="界面动效">
                <button
                  v-for="m in MOTION_MODES"
                  :key="m.id"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': motionMode === m.id }"
                  :aria-pressed="motionMode === m.id ? 'true' : 'false'"
                  :aria-label="`界面动效：${m.label}`"
                  :title="m.hint"
                  @click="setMotionMode(m.id)"
                >
                  {{ m.label }}
                </button>
              </div>
              <p class="st-hint">{{ motionHint }}</p>
            </template>

            <!-- ── 编辑器（4.9 / 5.16：打字机 + 排版 + 打开方式）── -->
            <template v-else-if="activeCategory === 'editor'">
              <h3 class="st-h3">编辑器</h3>
              <p class="st-desc">
                字号、字体与行距同时作用于<strong>编辑与阅读</strong>两种状态，同一篇笔记在两边
                排出来是一样的。
              </p>

              <!--
                【第六十一轮】活样本：改任何一项都当场看到效果。
                它读的是 `:root` 上的 `--ed-*`（由 state/typography.ts 写入），
                与正文、与 CM6 编辑区是同一批变量 —— 不是另画一个"示意"。
              -->
              <div class="st-type-sample" aria-hidden="true">
                字体的选择应当服务于阅读：正文要稳，标题要有层次。
              </div>

              <!--
                【第 31 轮 · 分组】九个条目平铺在一列里，"排版"（字号/字体/行距/
                段距/缩进/行宽）与"编辑行为"（打字机/严格换行/行号/拼写）混在
                一起，用户翻到底也不知道哪几项是互相影响的。行业设置页（Obsidian
                Editor、VS Code Text Editor、Ulysses Typography）都按"排版 /
                行为"分节 —— 这不是装饰：同一节内的项会互相叠加，跨节不会。
              -->
              <h4 class="st-group">排版</h4>

              <h4 class="st-h4 st-h4-2">正文字号</h4>
              <div class="st-seg" role="group" aria-label="正文字号">
                <button
                  v-for="px in FONT_SIZES"
                  :key="px"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': fontSize === px }"
                  :aria-pressed="fontSize === px ? 'true' : 'false'"
                  :aria-label="`正文字号 ${px} 像素`"
                  @click="putPref('editor_font_size', px)"
                >
                  {{ px }}
                </button>
              </div>
              <p class="st-hint">
                当前 {{ fontSize }}px。16px 是三端的正文基准，不随屏幕大小变——字号由可读性
                决定，不由设备决定（iOS HIG 正文 17pt / Material bodyLarge 16sp 同一档）；
                14px 在手机上有两个代价：iOS 聚焦正文时会把整页放大，且 375px 屏上只剩 24 字一行。
              </p>

              <h4 class="st-h4 st-h4-2">字体</h4>
              <div class="st-seg" role="group" aria-label="正文字体">
                <button
                  v-for="f in FONT_FAMILIES"
                  :key="f.id"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': fontFamily === f.id }"
                  :aria-pressed="fontFamily === f.id ? 'true' : 'false'"
                  :title="f.hint"
                  @click="putPref('editor_font_family', f.id)"
                >
                  {{ f.label }}
                </button>
              </div>
              <p class="st-hint">{{ FONT_FAMILIES.find((f) => f.id === fontFamily)?.hint }}</p>

              <h4 class="st-h4 st-h4-2">行距</h4>
              <div class="st-seg" role="group" aria-label="正文行距">
                <button
                  v-for="lh in LINE_HEIGHTS"
                  :key="lh.id"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': lineHeight === lh.id }"
                  :aria-pressed="lineHeight === lh.id ? 'true' : 'false'"
                  @click="putPref('editor_line_height', lh.id)"
                >
                  {{ lh.label }}（{{ lh.id }}）
                </button>
              </div>

              <!--
                【第六十三轮】段落间距 / 首行缩进：Bear 官方 FAQ 与 Ulysses 的
                General / Typography 都把这两项列为排版设置。只作用于阅读态
                （CM6 编辑态按行渲染，没有段落盒模型，见 markdown.css 的说明）。
              -->
              <h4 class="st-h4 st-h4-2">段落间距</h4>
              <div class="st-seg" role="group" aria-label="段落间距">
                <button
                  v-for="g in PARA_GAPS"
                  :key="g.id"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': paraGap === g.id }"
                  :aria-pressed="paraGap === g.id ? 'true' : 'false'"
                  @click="putPref('editor_paragraph_spacing', g.id)"
                >
                  {{ g.label }}
                </button>
              </div>
              <p class="st-hint">
                段与段之间的额外空白。多数人用空行分段，故默认「无」。只在阅读时生效。
              </p>

              <h4 class="st-h4 st-h4-2">首行缩进</h4>
              <div class="st-seg" role="group" aria-label="首行缩进">
                <button
                  v-for="i in FIRST_INDENTS"
                  :key="i.id"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': firstIndent === i.id }"
                  :aria-pressed="firstIndent === i.id ? 'true' : 'false'"
                  @click="putPref('editor_first_line_indent', i.id)"
                >
                  {{ i.label }}
                </button>
              </div>
              <p class="st-hint">
                中文长文常用两字符缩进；Markdown 写作习惯不缩进。只在阅读时生效。
              </p>

              <!--
                【第六十二轮】行宽**不再在这里给档位**。

                用户提问："行宽设置的是什么，我记得第三栏工具栏有个宽度控制按钮，
                这个行宽的设置会不会与它冲突，我觉得可能不需要行宽设置。"

                冲突是真的，而且是两处真源互相拆台：
                  · 设置写的是 `--content-max-width`（720/800/960/100%）；
                  · 工具栏按钮判的是硬编码的 `PREVIEW_COMFORT_PX = 800` 与一个
                    会话内 `previewWide`，**不读设置**。
                于是"设置 960 + 按钮认为自己在 800 窄栏"这种状态同时成立，用户
                点一下按钮又跳回 800 —— 同一件事两个入口、两套阈值。

                行宽该不该有？该有（Bear 的 lineWidth 是 narrow/comfortable/wide
                三档、Ulysses 的 Line Width 在 General 设置里、iA Writer 的
                Editor Width 是 Narrow/Wide/Full；连 Obsidian 也用
                "Readable line length" 开关做同一件事）。但它**只需要一个入口**：
                编辑器工具栏那个按钮是高频、即时、看得见改动的那个，保留它，
                并让它持久化到 `editor_line_width`（见 NoteEditorView 的
                `toggleWidth`）—— 与 Obsidian 把 readable line length 写进
                appearance.json 同一条口径。
              -->
              <h4 class="st-h4 st-h4-2">行宽</h4>
              <p class="st-hint">
                正文列的宽度由<strong>编辑区工具栏的「宽度」按钮</strong>切换（舒适窄栏 / 铺满），
                选择会被记住并在各设备间同步，因此这里不再重复一份。
              </p>

              <!-- 【第十三轮】窄宽模式正文列宽度（用户可调，640–960）。 -->
              <h4 class="st-h4 st-h4-2">窄宽宽度</h4>
              <div class="st-seg" role="group" aria-label="窄宽宽度">
                <button
                  v-for="w in NARROW_WIDTHS"
                  :key="w"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': narrowWidth === w }"
                  :aria-pressed="narrowWidth === w ? 'true' : 'false'"
                  :aria-label="`窄宽宽度 ${w} 像素`"
                  @click="putPref('editor_narrow_width', w)"
                >
                  {{ w }}
                </button>
              </div>
              <p class="st-hint">
                窄宽模式下正文列的宽度。行业标准舒适阅读行宽 640–960px（Bringhurst
                45–75 字符），默认 800px。可用宽须大于此值才能启用窄宽，否则自动铺满。
              </p>

              <h4 class="st-group">编辑行为</h4>

              <h4 class="st-h4 st-h4-2">打字机模式</h4>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">光标行保持居中</span>
                  <span class="st-row-hint">长文连续写作时眼睛不必上下追行</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="typewriterOn ? 'true' : 'false'"
                  :aria-label="`打字机模式，当前${typewriterOn ? '已开启' : '已关闭'}`"
                  @click="putPref('typewriter_mode', !typewriterOn)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>

              <!--
                【第六十三轮】三项行为型开关，逐条对标 Obsidian Editor 设置页：
                Strict line breaks / Show line numbers / Spellcheck。
                只补这三项；括号自动配对、Markdown 语法补全、智能列表、Vim、
                Tab 宽度属于代码编辑器范畴，笔记软件非必需，按"设置项太多也不好"
                不予纳入。
              -->
              <h4 class="st-h4 st-h4-2">严格换行</h4>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">单个换行也换行</span>
                  <span class="st-row-hint">关闭时按 Markdown 规范忽略单换行</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="strictBreaks ? 'true' : 'false'"
                  :aria-label="`严格换行，当前${strictBreaks ? '已开启' : '已关闭'}`"
                  @click="putPref('strict_line_breaks', !strictBreaks)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>

              <h4 class="st-h4 st-h4-2">显示行号</h4>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">编辑态左侧显示行号</span>
                  <span class="st-row-hint">便于定位与引用长文</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="showLineNumbers ? 'true' : 'false'"
                  :aria-label="`显示行号，当前${showLineNumbers ? '已开启' : '已关闭'}`"
                  @click="putPref('show_line_numbers', !showLineNumbers)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>

              <h4 class="st-h4 st-h4-2">拼写检查</h4>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">编辑态拼写检查</span>
                  <span class="st-row-hint">对中文无效；英文专有名词可能误报</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="spellcheck ? 'true' : 'false'"
                  :aria-label="`拼写检查，当前${spellcheck ? '已开启' : '已关闭'}`"
                  @click="putPref('spellcheck', !spellcheck)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>

              <h4 class="st-group">打开方式</h4>

              <h4 class="st-h4 st-h4-2">打开笔记时</h4>
              <div class="st-seg" role="group" aria-label="打开笔记时的默认模式">
                <button
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': openMode === 'preview' }"
                  :aria-pressed="openMode === 'preview' ? 'true' : 'false'"
                  @click="putPref('default_open_mode', 'preview')"
                >
                  先看（预览）
                </button>
                <button
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': openMode === 'edit' }"
                  :aria-pressed="openMode === 'edit' ? 'true' : 'false'"
                  @click="putPref('default_open_mode', 'edit')"
                >
                  直接改（编辑）
                </button>
              </div>
              <p class="st-hint">
                只影响<strong>打开已存在的笔记</strong>；新建的笔记仍直接进编辑态（空白页没有可看的内容）。
              </p>
            </template>

            <!-- ── 写作（4.9：写作目标 + 时区；4.10：热图完整版）── -->
            <template v-else-if="activeCategory === 'writing'">
              <h3 class="st-h3">写作目标</h3>
              <p class="st-desc">
                每天想写多少字。设为 0 表示不设目标，每日笔记里的进度条会一并隐藏。
              </p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">每日目标字数</span>
                  <span class="st-row-hint">0 = 不设目标，上限 100000</span>
                </div>
                <input
                  class="st-num"
                  type="number"
                  min="0"
                  max="100000"
                  :value="wordGoal"
                  aria-label="每日目标字数"
                  @change="putPref('daily_word_goal', Number(($event.target as HTMLInputElement).value) || 0)"
                />
              </div>

              <h4 class="st-h4 st-h4-2">时区</h4>
              <p class="st-desc st-desc-2">
                决定「每日笔记」与写作统计按哪一天归组。改动时区<strong>不会改写</strong>已有记录，
                历史日期保持写下的那一天。
              </p>
              <select
                class="st-select field-select"
                :value="timezone"
                aria-label="时区"
                @change="putPref('timezone', ($event.target as HTMLSelectElement).value)"
              >
                <option v-for="tz in TZ_OPTIONS" :key="tz" :value="tz">{{ tz }}</option>
              </select>

              <!--
                【第七十八轮】头部三项数字（今日 / 连续 / 近 120 天）。

                放在热图**之前**：先给结论，再给明细。三张卡的数据全部来自上面
                已取回的热图数组，不新增请求（见 script 里 wordsToday 的注释）。
              -->
              <h4 class="st-h4 st-h4-2">写作统计</h4>
              <div class="st-stats">
                <div class="st-stat">
                  <span class="st-stat-label">今日新增</span>
                  <strong class="st-stat-num">{{ wordsToday }}</strong>
                  <span class="st-stat-sub">
                    {{ wordGoal > 0 ? `目标 ${wordGoal} 字 · ${goalPct}%` : '未设目标' }}
                  </span>
                  <div v-if="wordGoal > 0" class="st-stat-bar" aria-hidden="true">
                    <!-- 同 WritingStatsPanel：进度用 scaleX，不动画 width。 -->
                    <i :style="{ transform: 'scaleX(' + Math.min(1, goalPct / 100) + ')' }" />
                  </div>
                </div>
                <div class="st-stat">
                  <span class="st-stat-label">连续写作</span>
                  <strong class="st-stat-num">{{ streakDays }}<i class="st-stat-unit">天</i></strong>
                  <span class="st-stat-sub">{{ activeDays }} / {{ HEAT_DAYS }} 天有记录</span>
                </div>
                <div class="st-stat">
                  <span class="st-stat-label">近 {{ HEAT_DAYS }} 天</span>
                  <strong class="st-stat-num">{{ heatTotal }}</strong>
                  <span class="st-stat-sub">单日最高 {{ bestDay }} 字</span>
                </div>
              </div>

              <h4 class="st-h4 st-h4-2">写作热图</h4>
              <p class="st-desc st-desc-2">
                最近 {{ HEAT_DAYS }} 天，颜色越深表示当天新增字数越多。
                点某一天可查看<strong>该天创建</strong>的笔记。
              </p>
              <!--
                5.8.4：热图某天 → 该天**创建**的笔记列表（与"日历某天 → 打开
                该天每日笔记"是两种语义，不可混为一谈）。

                格子做成 `<button>` 而不是带 `@click` 的 `<span>`：它可点击、可
                键盘触发，就必须是控件的语义（4.13）。12px 的视觉尺寸是数据密集
                图表的通行取舍（GitHub 贡献图同形态，120 天铺开放不下 48px 的
                触摸目标），补偿手段是 `aria-label` 逐格描述 + roving tabindex
                的方向键导航，而不是把整张图放大到看不完。
              -->
              <div
                v-if="heatState === 'ready'"
                class="st-heat"
                role="group"
                aria-label="最近一百二十天写作热图，用左右方向键移动，回车查看当天创建的笔记"
                @keydown="onHeatKey"
              >
                <button
                  v-for="(d, i) in heat"
                  :key="d.date"
                  :ref="(el) => setHeatEl(el, i)"
                  type="button"
                  class="st-heat-cell"
                  :data-level="levelOf(d.words)"
                  :tabindex="i === heatFocus ? 0 : -1"
                  :title="`${d.date} · 新增 ${d.words} 字`"
                  :aria-label="`${d.date}，新增 ${d.words} 字，查看该天创建的笔记`"
                  @focus="heatFocus = i"
                  @click="openHeatDay(d.date)"
                />
              </div>
              <p v-if="heatState === 'error'" class="st-empty">
                热图加载失败，可关闭设置后重新打开重试
              </p>
              <p v-else-if="heatState === 'loading'" class="st-empty">加载中…</p>
              <p v-else-if="heatTotal === 0" class="st-empty">开始写作后这里会出现热力图</p>
            </template>

            <!-- ── 历史版本（4.9 / 5.9）── -->
            <template v-else-if="activeCategory === 'history'">
              <h3 class="st-h3">历史版本</h3>
              <p class="st-desc">
                每次保存前给旧内容留一份，随时可以查看差异并恢复。旧版本同时受
                <strong>保留天数</strong>与<strong>单篇上限</strong>限制，超出任一项的会被清理。
              </p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">记录历史版本</span>
                  <span class="st-row-hint">关闭后不再保存历史，已存的历史不受影响</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="historyOn ? 'true' : 'false'"
                  :aria-label="`记录历史版本，当前${historyOn ? '已开启' : '已关闭'}`"
                  @click="putPref('history_enabled', !historyOn)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>
              <div class="st-grid">
                <label class="st-field">
                  <span class="st-field-label">保留天数（1–365）</span>
                  <input
                    class="st-num"
                    type="number"
                    min="1"
                    max="365"
                    :value="historyDays"
                    @change="putPref('history_retain_days', Number(($event.target as HTMLInputElement).value) || 30)"
                  />
                </label>
                <label class="st-field">
                  <span class="st-field-label">单篇上限（1–200）</span>
                  <input
                    class="st-num"
                    type="number"
                    min="1"
                    max="200"
                    :value="historyMax"
                    @change="putPref('history_max_versions', Number(($event.target as HTMLInputElement).value) || 30)"
                  />
                </label>
                <label class="st-field">
                  <span class="st-field-label">去重间隔 · 分钟（0–1440）</span>
                  <input
                    class="st-num"
                    type="number"
                    min="0"
                    max="1440"
                    :value="historyDedup"
                    @change="putPref('history_dedup_minutes', Number(($event.target as HTMLInputElement).value) || 0)"
                  />
                </label>
              </div>
            </template>

            <!-- ── 数据库备份（4.9 / 5.12）── -->
            <template v-else-if="activeCategory === 'backup'">
              <h3 class="st-h3">数据库备份</h3>
              <!--
                【第 31 轮 · 文案纠正】原文写"按间隔把整个数据库复制一份…需要恢复时
                用它替换数据目录里的数据库文件即可"，两处都不准确：
                  · 备份单元是**目录**（notes.db + uploads/ + manifest.json），
                    只换 db 会让"备份之后新增的附件"留在 uploads 里成为孤儿，
                    而"备份之前就有的附件"必须靠 uploads 才能显示 —— 用户按这句话
                    操作，恢复出来的笔记会大面积裂图（这正是 5.12.2 要避免的）；
                  · 没有提 `-wal` / `-shm`：它们属于被替换的那个库，留着会被 SQLite
                    当成自己的 WAL 重放。
                真正的恢复路径是 CLI 子命令（它会做完整性校验、原库只改名不删除、
                并打印回滚命令），文案直接指向它，不要让用户手工拼操作。
              -->
              <p class="st-desc">
                每次备份是<strong>一份自包含快照</strong>：数据库 + <code>uploads/</code>
                附件 + <code>manifest.json</code>（篇数、附件数、schema 版本、校验结果）。
                产出前先折叠 WAL，产出后立刻做 <code>quick_check</code> 与
                外键检查 —— 列表里「已校验」标记来自这里，不是猜的。
              </p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">自动备份</span>
                  <span class="st-row-hint">服务启动时与每 N 小时各一次</span>
                </div>
                <button
                  type="button"
                  class="st-switch"
                  role="switch"
                  :aria-checked="backupOn ? 'true' : 'false'"
                  :aria-label="`自动备份，当前${backupOn ? '已开启' : '已关闭'}`"
                  @click="putPref('backup_enabled', !backupOn)"
                >
                  <span class="st-switch-dot" />
                </button>
              </div>
              <div class="st-grid">
                <label class="st-field">
                  <span class="st-field-label">间隔 · 小时（1–168）</span>
                  <input
                    class="st-num"
                    type="number"
                    min="1"
                    max="168"
                    :value="backupHours"
                    @change="putPref('backup_interval_hours', Number(($event.target as HTMLInputElement).value) || 24)"
                  />
                </label>
                <label class="st-field">
                  <span class="st-field-label">保留份数（1–30）</span>
                  <input
                    class="st-num"
                    type="number"
                    min="1"
                    max="30"
                    :value="backupCount"
                    @change="putPref('backup_retain_count', Number(($event.target as HTMLInputElement).value) || 7)"
                  />
                </label>
              </div>
              <label class="st-field st-field-block">
                <span class="st-field-label">备份目录（绝对路径，或含 <code>{DATA_DIR}</code> 占位符）</span>
                <input
                  class="st-text"
                  type="text"
                  :value="backupDir"
                  placeholder="{DATA_DIR}/backups"
                  @change="putPref('backup_dir', ($event.target as HTMLInputElement).value)"
                />
              </label>
              <p class="st-hint">
                路径须为绝对路径，或以 <code>{DATA_DIR}</code> 开头；不能包含
                <code>..</code> 上级目录。格式不符时不会保存。
              </p>

              <!-- ── 备份记录（第八十轮）：看得见、拿得走 ────────────── -->
              <div class="st-bk-head">
                <div class="st-row-text">
                  <span class="st-row-label">备份记录</span>
                  <span class="st-row-hint">
                    {{
                      backupLoading
                        ? '读取中…'
                        : backups.length
                          ? `共 ${backups.length} 份`
                          : '还没有备份'
                    }}
                  </span>
                </div>
                <button
                  type="button"
                  class="st-btn st-bk-run"
                  :disabled="backupRunning"
                  @click="backupNow"
                >
                  <HardDriveDownload :size="14" />
                  {{ backupRunning ? '备份中…' : '立即备份' }}
                </button>
              </div>
              <p v-if="!backupLoading && backups.length === 0" class="st-empty">
                还没有可用的备份。点「立即备份」生成一份 —— 生成后可以整份下载带走。
              </p>
              <ul v-else-if="backups.length" class="st-bk-list">
                <li v-for="b in backups" :key="b.name" class="st-bk-item">
                  <div class="st-bk-main">
                    <div class="st-bk-title">
                      <span class="st-bk-time">{{ fmtTime(b.createdAt) }}</span>
                      <span
                        v-if="b.verified"
                        class="st-bk-badge is-ok"
                        title="产出时通过 quick_check 与 foreign_key_check"
                      >
                        <CircleCheck :size="11" />已校验
                      </span>
                      <span
                        v-else
                        class="st-bk-badge is-warn"
                        title="产出时未通过完整性校验，建议重新备份"
                      >
                        未校验
                      </span>
                    </div>
                    <div class="st-bk-meta">
                      {{ b.noteCount }} 篇笔记 · {{ b.attachmentCount }} 个附件 ·
                      {{ fmtSize(b.dbSize) }}
                    </div>
                  </div>
                  <div class="st-bk-acts">
                    <!-- 下载是这一栏存在的理由：备份在服务端目录里，用户拿不走
                         就等于没有备份。 -->
                    <button
                      type="button"
                      class="st-bk-icon"
                      :aria-label="`下载备份 ${b.name}`"
                      title="下载归档（zip，含数据库与附件）"
                      @click="downloadBackup(b)"
                    >
                      <Download :size="15" />
                    </button>
                    <!-- inline 二次确认：低频危险操作不值得再叠一层模态。
                         3 秒后自动收起（removeBackup 里定时），避免误触。 -->
                    <button
                      v-if="backupConfirm === b.name"
                      type="button"
                      class="st-bk-confirm"
                      @click="removeBackup(b)"
                    >
                      确认删除
                    </button>
                    <button
                      v-else
                      type="button"
                      class="st-bk-icon"
                      :aria-label="`删除备份 ${b.name}`"
                      title="删除这份备份"
                      @click="removeBackup(b)"
                    >
                      <Trash2 :size="15" />
                    </button>
                  </div>
                </li>
              </ul>
              <p class="st-hint">
                下载得到的是<strong>自包含的 zip</strong>（数据库 + 附件 +
                manifest.json）。迁移到新机器：停服后执行
                <code>notes-server restore --from 该.zip</code>，原库只改名不删除，
                出错可用打印出的回滚命令退回。
              </p>
              <p class="st-hint">
                会话密钥 <code>.jwt-secret</code> <strong>不在备份里</strong>（它不该随
                数据包外流），所以还原后需要在各设备重新登录一次。附件路径会在启动时
                自动对齐到新的数据目录，换机器后不会裂图。
              </p>
            </template>

            <!-- ── 附件（4.9 / 5.10）── -->
            <template v-else-if="activeCategory === 'attachments'">
              <h3 class="st-h3">附件</h3>
              <p class="st-desc">
                笔记里删掉的图片等附件会先进待清理队列，超过保留天数后自动删除。在此之前
                仍可恢复关联。
              </p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">待清理队列</span>
                  <span class="st-row-hint">
                    {{ orphans ? `${orphans.count} 个 · ${bytesText(orphans.totalBytes)}` : '加载中…' }}
                  </span>
                </div>
                <button
                  type="button"
                  class="st-btn st-btn-danger"
                  :disabled="!orphans || orphans.count === 0"
                  @click="purgeOpen = true"
                >
                  立即清理
                </button>
              </div>
              <p v-if="orphans?.truncated" class="st-hint">
                队列较长，此处只列出前 200 个；上面的数量与占用是<strong>全量</strong>统计。
              </p>
              <button type="button" class="st-btn st-btn-block" @click="goto('/attachments')">
                打开附件管理（恢复关联 / 查看全部）
              </button>
            </template>

            <!-- ── 快捷键（4.9：参考 + 自定义入口）── -->
            <template v-else-if="activeCategory === 'shortcuts'">
              <h3 class="st-h3">快捷键</h3>
              <p class="st-desc">
                键位保存在账号里，在各设备间同步。可打开参考面板自定义，冲突会当场提示。
              </p>
              <ul class="st-keys">
                <li v-for="r in keyRows" :key="r.id" class="st-key-row">
                  <span class="st-key-label">{{ r.label }}</span>
                  <span class="st-key-val">{{ prettyCombo(r.combo) }}</span>
                  <span v-if="r.custom" class="st-key-tag">已自定义</span>
                </li>
              </ul>
              <button type="button" class="st-btn st-btn-block" @click="openShortcuts">
                打开快捷键参考并自定义
              </button>
            </template>

            <!-- ── 安全（4.9 / 4.11）── -->
            <template v-else-if="activeCategory === 'security'">
              <h3 class="st-h3">安全</h3>
              <p class="st-desc">
                修改密码后，<strong>其它设备会退出登录</strong>，需要用新密码重新登录。
              </p>
              <button type="button" class="st-btn st-btn-block" @click="goto('/change-password')">
                修改密码
              </button>
              <p class="st-hint">
                忘记密码？重置方式见部署文档的「重置密码」章节。
              </p>

              <!--
                【第 31 轮 · 补登出入口】用户提问："我发现没有登出按钮，设置里面只有
                修改密码，没有退出登陆，请问这合规吗？"

                不合规，而且是**功能缺失**：`POST /api/auth/logout` 早就存在（5.1），
                但此前唯一的前端入口是脚手架页 HomeView 上的按钮 —— 那页在正式应用里
                根本不可达。于是用户在公用电脑上只能"清 Cookie"或"关浏览器"，
                前者要开开发者工具、后者不保证清掉会话（会话 Cookie 之外还有
                localStorage 里的偏好镜像）。

                行业口径：设置 → 账户/安全 里必须有 Sign out（Notion / Obsidian
                的 Account 页、VS Code 的 Accounts 菜单、GitHub 的 Settings →
                Sessions）。位置放「安全」而不是新开一个「账户」分类：本产品是
                单用户自托管，没有账号资料、没有多用户，为一个按钮开一个分类
                反而把导航撑长。
              -->
              <h4 class="st-h4 st-h4-2">退出登录</h4>
              <p class="st-hint">
                清除本机的登录状态并回到登录页。笔记与草稿都留在原处，
                下次登录后继续；<strong>其它设备不受影响</strong>。
              </p>
              <button
                v-if="!logoutConfirm"
                type="button"
                class="st-btn st-btn-block st-btn-danger"
                :disabled="logoutBusy"
                @click="armLogout"
              >
                退出登录
              </button>
              <button
                v-else
                type="button"
                class="st-btn st-btn-block st-btn-danger"
                :disabled="logoutBusy"
                @click="doLogout"
              >
                {{ logoutBusy ? '正在退出…' : '确认退出登录' }}
              </button>
            </template>

            <template v-else-if="activeCategory === 'about'">
              <h3 class="st-h3">关于 Notes</h3>
              <p class="st-desc">
                自托管的个人笔记软件。笔记、附件与全文索引全部保存在你自己的设备上，
                不依赖任何第三方服务。
              </p>
              <p class="st-desc"><strong>当前版本</strong> {{ appInfo.version || '读取中…' }}</p>
              <p class="st-desc">
                <strong>发布通道</strong>
                {{
                  appInfo.version
                    ? appInfo.prerelease
                      ? 'Release Candidate（预览版）'
                      : '正式版'
                    : '读取中…'
                }}
              </p>
              <p class="st-hint">
                版本号遵循 SemVer 2.0.0。预览版阶段每修复一个问题递增 rc 序号，
                正式版之后递增修订号；完整更新记录见项目根目录的 CHANGELOG.md。
              </p>
            </template>

            <!--
              【第六十一轮】**删掉「数据」分类**。
              用户提问："设置里面的最后一项数据，我看就是一段介绍然后有个打开导入/导出
              按钮，这与导入导出的那个设置项不重复了么，数据这个项是否有必要存在"

              核对结论：它确实只是**一条深链**，一点设置都不含 ——
                 · 内容 = 两句说明 + 一个「打开导入 / 导出」按钮（`goto('/transfer')`）；
                 · 而侧边栏「导入导出」就是同一个目的地，且是一级入口。
              设置窗体里出现"只是一个跳转按钮"的分类，会把"设置"从**偏好清单**变成
              「功能入口索引」，用户翻完九个分类却发现八个没有开关。

              行业口径一致：VS Code / Obsidian / Notion / Bear 的设置里都没有
              "导入导出"这一栏 —— 导入导出是**动作**，归属它自己的页面（或菜单），
              不属于偏好。故整栏删除，`/transfer` 仍从侧边栏一级入口直达。
            -->
            <!-- 兜底：`activeCategory` 只可能取 CATEGORIES 里的 id，这里不该命中。 -->
            <template v-else>
              <p class="st-empty">请选择左侧的一项设置。</p>
            </template>
          </section>
        </div>

        <!-- 4.12：破坏性操作的二次确认（不可撤销、不进 Toast 撤销链） -->
        <div v-if="purgeOpen" class="st-confirm" role="dialog" aria-modal="true" aria-label="确认清理">
          <p class="st-confirm-text">
            将删除 {{ orphans?.count ?? 0 }} 个脱离笔记的附件，释放
            {{ bytesText(orphans?.totalBytes ?? 0) }}。<strong>此操作不可恢复。</strong>
          </p>
          <div class="st-confirm-acts">
            <button type="button" class="st-btn" @click="purgeOpen = false">取消</button>
            <button type="button" class="st-btn st-btn-danger" @click="doPurge">确认清理</button>
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.st-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  padding: 16px;
}
/*
 * 窗体尺寸**按内容不浮动**（第四十七轮）。
 *
 * 用户原话："设置窗体在点击左侧的分类按钮后，窗体高度有的高，有的低，窗体尺寸
 * 实时根据内容变化，这个体验很差。"
 *
 * 根因只有一行：这里原本只有 `max-height`，没有 `height` —— 盒子是
 * content-sized 的，于是切分类时高度跟着内容跳。
 *
 * 行业口径（macOS 系统设置、VS Code 设置、Notion / Linear 的 Preferences）：
 * 设置窗是**固定尺寸的多面板容器**，内容区内部滚动，窗体本身在切分类时一动不动。
 * 理由不只是"好看"：切分类是最高频操作，窗体每变一次高度，左侧导航项的位置就
 * 跟着跳一次，鼠标要重新瞄准 —— 这是可测量的交互成本，不是审美偏好。
 *
 * 取值：`min(660px, 100dvh - 32px)`。
 *   · 660 是"大多数分类的内容都能装下"的实测高度（最长的「外观」约 620）；
 *   · 用 `dvh` 而不是 `vh`：移动端地址栏 / 键盘变化时按可视高度收，避免窗体
 *     底部被键盘盖住（与属性面板 `max-height: 72dvh` 同一理由）；
 *   · `- 32px` 与遮罩的 `padding: 16px` 同源，窗体永不贴边。
 */
.st-box {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(780px, 100%);
  height: min(660px, calc(100dvh - 32px));
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-3);
  overflow: hidden;
}
.st-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 18px 20px 14px;
  border-bottom: 1px solid var(--c-border);
}
.st-head-text {
  min-width: 0;
}
.st-title {
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
}
.st-sub {
  margin: 2px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.st-close {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  padding: 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.st-close:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

/*
 * 【第五十五轮】**手机端设置曾经只剩"外观"一栏**。
 *
 * 用户原话："手机端点击设置，结果弹出的设置窗体，只有主题设置选项，请问这对吗？
 * 没有桌面端的全。"
 *
 * 不对，是缺陷。根因只有一行：`.st-nav` 的基础态是 `display: none`，只有
 * `@media (min-width: 561px)` 才恢复 —— 而窄屏**没有任何替代入口**，于是
 * `activeCategory` 恒为初始值 `'appearance'`，九个分类里八个在手机上不可达。
 * 这不是"移动端精简"，是"导航被藏了但状态还在"：内容全在，入口没了。
 *
 * 旧注释把它写成"4.2 移动优先：窄屏收起左导航"，方向就错了 —— 移动优先是
 * "小屏先给可用的形态，大屏再增强"，**不是"小屏先删掉"**。设置项在手机上
 * 同样需要（改字号、看备份、改密码），少给一栏就是少一个功能。
 *
 * 现在的口径（行业一致）：
 *   · **窄屏**：分类变成内容区上方的**横向滚动 chip 条**（Material 3 的
 *     `primary tabs` / iOS 设置的分组列表 / VS Code Mobile 的横滑分类）。
 *     九项一屏放不下，故横向滚动而不换行 —— 换行会把内容区压成一屏两行都不到。
 *   · **≥561px**：恢复左侧竖排导航（桌面 / 平板口径不变）。
 * 两种形态是**同一份 `CATEGORIES`**，只换排列方向，不新增第二套导航数据。
 */
.st-body {
  display: flex;
  /* 窄屏纵向：chip 条在上、内容在下。 */
  flex-direction: column;
  min-height: 0;
  flex: 1 1 auto;
}
.st-nav {
  flex: 0 0 auto;
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 6px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface-2);
  /* 只滚不换行：九项 × 约 88px ≈ 790px，换行会吃掉内容区高度。 */
  overflow-x: auto;
  overflow-y: hidden;
  overscroll-behavior-x: contain;
  scrollbar-width: none;
}
.st-nav::-webkit-scrollbar {
  display: none;
}
.st-nav-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
  /* 横滑档：不压缩、不折行，且命中区域达标（4.5）。 */
  flex: 0 0 auto;
  white-space: nowrap;
  min-height: var(--tap-min);
}
.st-nav-item:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
/*
 * 【第七十八轮】选中项去掉 `font-weight: 500`，改为"浅底 + 前景色"。
 *
 * 理由与侧栏（SidebarNav 的 `.side-active`）完全一致：改字重会改字形步进 ⇒
 * 这一项的胶囊宽度跟着变 ⇒ 在横滑 chip 条里**整条位置都会挪一下**（后面的
 * 分类右移），是一次真实的布局抖动；而这是每次点分类都会发生的事。
 * 前景色只重绘字形。对比度用 `--c-nav-active-fg`（六套主题实算 ≥5:1）。
 */
.st-nav-item.is-active {
  background: var(--c-selected-soft);
  color: var(--c-nav-active-fg, var(--c-text));
}
.st-nav-ico {
  flex: 0 0 auto;
}

.st-pane {
  flex: 1 1 auto;
  min-width: 0;
  padding: 18px 22px 24px;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.st-h3 {
  margin: 0;
  font-size: var(--fs-16);
  font-weight: 600;
  color: var(--c-text);
}
/* 【第十一轮】同一栏目里的第二个分区（主题 / 界面动效）用一条发丝线分组。 */
.st-h3-2 {
  margin-top: var(--sp-5);
  padding-top: var(--sp-4);
  border-top: 1px solid var(--c-border);
}
.st-h4 {
  margin: 0 0 10px;
  font-size: var(--fs-12);
  font-weight: 600;
  color: var(--c-muted);
  letter-spacing: 0.02em;
}
.st-h4-2 {
  margin-top: 20px;
}
/*
 * 【第 31 轮】分组标题：比条目标题**重一档**（字号同、色值用正文色 + 上分隔线），
 * 让"排版 / 编辑行为 / 打开方式"三节在视觉上先于条目被识别。
 * 不用 h3：h3 是分类标题（"编辑器"），同层级会让人以为又进了一个分类。
 */
.st-group {
  margin: var(--sp-5) 0 4px;
  padding-top: var(--sp-4);
  border-top: 1px solid var(--c-border);
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
/* 第一组紧跟活样本，上面那条线会与样本的边框叠成双线。 */
.st-type-sample + .st-group {
  margin-top: var(--sp-4);
  padding-top: 0;
  border-top: none;
}
.st-desc {
  margin: 4px 0 16px;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-muted);
}
.st-desc-2 {
  margin-bottom: 8px;
}
.st-hint {
  margin: 10px 0 0;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-muted);
}
.st-empty {
  margin: 8px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

/*
 * 【第六十一轮】排版活样本。
 *
 * 读的就是正文那一组变量（`--ed-font-family / --ed-font-size / --ed-line-height`），
 * 所以它显示的是"你选完正文会变成什么样"，而不是另画一个示意图 —— 两者的区别在
 * 用户按下按钮的那一刻就能看出来：真样本立刻变，示意图不会。
 *
 * 行宽不参与（样本只有一行）；它由面板宽度天然体现。
 */
.st-type-sample {
  margin: 0 0 4px;
  padding: 12px 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-family: var(--ed-font-family);
  font-size: var(--ed-font-size);
  line-height: var(--ed-line-height);
  /* 长样本在窄屏上自然折行，不撑破面板。 */
  overflow-wrap: anywhere;
}

.st-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
}
.st-row-text {
  min-width: 0;
}
.st-row-label {
  display: block;
  font-size: var(--fs-14);
  font-weight: 500;
  color: var(--c-text);
}
.st-row-hint {
  display: block;
  margin-top: 2px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

.st-switch {
  flex: 0 0 auto;
  position: relative;
  width: 44px;
  height: 26px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: var(--c-border);
  cursor: pointer;
  transition: background var(--transition);
}
.st-switch[aria-checked='true'] {
  background: var(--c-accent);
}
/*
 * 4.5：开关的**视觉盒**保持 44×26（iOS 51×31 / Material 52×32 同一档 ——
 * 它的体积要与右侧"设置项"这一行的高度匹配，撑到 48 会变成一枚夸张的胶囊），
 * 但**命中区域**必须达标。做法与 Material 的 `minimumInteractiveComponentSize`
 * 完全一致：用一个不参与布局的伪元素把可点区域向外扩到 `--tap-min`。
 *
 * 视觉不变、布局不变（伪元素绝对定位，不占流）、命中区域合规 —— 点击开关
 * 上下各 5px 的空白同样能切换（桌面 11px）。
 */
.st-switch::before {
  content: '';
  position: absolute;
  left: 50%;
  top: 50%;
  width: var(--tap-min);
  height: var(--tap-min);
  transform: translate(-50%, -50%);
}
.st-switch-dot {
  position: absolute;
  top: 3px;
  left: 3px;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: var(--c-on-accent, #fff);
  box-shadow: var(--shadow-1);
  transition: transform var(--transition);
}
.st-switch[aria-checked='true'] .st-switch-dot {
  transform: translateX(18px);
}

.st-group {
  margin-top: 18px;
}
.st-cards {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 12px;
}

/* ── 档位选择 / 数字输入 / 下拉 ── */
/*
 * 【第六十五轮】档位组从 flex-wrap 改成**等宽网格**。
 *
 * 起因（375px 实测，tmp/probe65b.mjs）：字号有 5 档，一行放不下就换行，
 * 而 flex 的 `flex: 1 1 0` 是**逐行**分配剩余空间的 —— 实测得到
 * 95 / 95 / 95 / 146 / 146：前三个挤、后两个各占半行宽，同一组档位读出
 * 大小两档，看着像两组控件。任何"允许换行的 flex 分段控件"都有这个毛病，
 * 换行点不同则分到的宽度不同。
 *
 * 修法用 `grid-auto-flow: column` + `grid-auto-columns: minmax(0, 1fr)`：
 * **子元素有几个就生成几列、列列等宽**，模板不需要知道档位数量（加一档
 * 不用改样式）。`minmax(0, …)` 的下界必须是 0 —— grid item 的 `min-width`
 * 默认是 `auto`，下界留在 auto 上时列宽会被最长文案撑开，又回到不等宽。
 *
 * 为什么不是"永远一行不换行"：360px 上 5 列各 51px、320px 上各 44px，
 * 「14」「16」这种两字符文案仍然放得下（3 列的行距档在 320px 上也是 76px，
 * 与改动前完全一致），故不做换行兜底。
 */
.st-seg {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: minmax(0, 1fr);
  gap: 6px;
}
.st-seg-btn {
  min-width: 0;
  min-height: var(--tap-min);
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  font-size: var(--fs-14);
  cursor: pointer;
  padding: 0 10px;
}
/*
 * 【第七十八轮】选中态从"只换一圈描边"改为**浅强调底 + 前景色**，并去掉加粗。
 *
 * 旧实现（白底 + 强调色描边 + 500 字重）有两个问题：① 描边是 1px，在浅色主题
 * 下与未选中的灰描边只差色相，扫一眼分不出哪个是当前档；② 加粗会改文字宽度，
 * 而档位是等宽 grid 列 —— 大字号档位里文案一变宽就可能触到换行，行高随之跳。
 *
 * 现在是 iOS 分段控件 / M3 segmented button 的通行形态：选中档**有底**，
 * 未选中档保持白面。文字对比度用 `--c-nav-active-fg`（各主题对该底色实算
 * 6.6–7.0）。
 */
.st-seg-btn.is-on {
  border-color: transparent;
  background: color-mix(in srgb, var(--c-accent) 10%, var(--c-surface));
  color: var(--c-nav-active-fg, var(--c-accent));
}
.st-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 12px;
  margin-top: 14px;
}
.st-field {
  display: block;
  min-width: 0;
}
.st-field-block {
  display: block;
  margin-top: 14px;
}
.st-field-label {
  display: block;
  margin-bottom: 6px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
/*
 * 【第三十六轮】`.st-select` 已改为复用全局 `.field-select`（外观接管见
 * tokens.css）。这里只保留两处**本容器特有**的差异：
 *   · 底色取 `--c-bg`：设置窗体的面板底是 `--c-surface`，输入类控件在面板上
 *     需要"内凹一层"才能看出是控件（与旁边的 `.st-num` / `.st-text` 一致）；
 *   · 不再重复写 border / radius / appearance / 焦点规则 —— 那些是全局契约，
 *     复制一份就会与 `.pp-select` / `.tr-select` 再次漂移（这正是本轮的起因）。
 */
.st-num,
.st-text {
  width: 100%;
  min-height: var(--tap-min);
  padding: 6px 10px;
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.st-select {
  background-color: var(--c-bg);
}
.st-num:focus,
.st-text:focus {
  border-color: var(--c-accent);
  outline: none;
  /* 与全局表单控件同一圈焦点环：只换 border 色在深色主题里几乎看不出来。 */
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-accent) 18%, transparent);
}

/* ── 写作统计数字卡（【第七十八轮】）──────────────────────────────
 *
 * 三张等宽卡：标签在上、数字在中、说明在下。数字用等宽数字（tabular-nums）
 * —— 三张卡并排时，数字的位宽一致才不会出现"1 位数字的卡比 4 位的空"。
 * 卡底色取 `--c-bg`（比面板再退一层），与旁边的 `.st-row` 白卡区分开：
 * 一行是"可操作的设置项"，这三张是"只读的读数"。
 */
.st-stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 10px;
}
.st-stat {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 12px 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}
.st-stat-label {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.st-stat-num {
  font-size: var(--fs-24);
  font-weight: 600;
  line-height: 1.2;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}
.st-stat-unit {
  margin-left: 2px;
  font-size: var(--fs-12);
  font-weight: 400;
  font-style: normal;
  color: var(--c-muted);
}
.st-stat-sub {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.st-stat-bar {
  height: 4px;
  margin-top: 6px;
  border-radius: 999px;
  background: var(--c-surface-2);
  overflow: hidden;
}
.st-stat-bar i {
  display: block;
  /* 【第十轮】宽度恒定 + scaleX：进度刷新只走合成层，不逐帧重排。 */
  width: 100%;
  height: 100%;
  transform-origin: left center;
  border-radius: 999px;
  background: var(--c-accent);
  transition: transform var(--dur-base, 180ms) var(--ease-standard, ease);
}

/* ── 热图（完整版：按天铺开，7 行 × N 列不如横向自然换行好读）── */
.st-heat {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
.st-heat-cell {
  width: 14px;
  height: 14px;
  padding: 0;
  border: 0;
  border-radius: 2px;
  background: var(--c-border);
  cursor: pointer;
}
.st-heat-cell:hover {
  outline: 1px solid var(--c-accent);
  outline-offset: 1px;
}
/* 4.13 / 4.5：键盘焦点必须可见（鼠标悬停另有描边，二者不互相取消）。 */
.st-heat-cell:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: 1px;
}
.st-heat-cell[data-level='1'] {
  background: color-mix(in srgb, var(--c-accent) 25%, transparent);
}
.st-heat-cell[data-level='2'] {
  background: color-mix(in srgb, var(--c-accent) 50%, transparent);
}
.st-heat-cell[data-level='3'] {
  background: color-mix(in srgb, var(--c-accent) 75%, transparent);
}
.st-heat-cell[data-level='4'] {
  background: var(--c-accent);
}

/* ── 键位表 ── */
.st-keys {
  margin: 0;
  padding: 0;
  list-style: none;
}
.st-key-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 0;
  border-bottom: 1px solid var(--c-border);
}
.st-key-label {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-14);
  color: var(--c-text);
}
/*
 * 键位值做成**键帽**（kbd 语汇）：等宽字体 + 淡底 + 发丝描边。
 *
 * 旧实现是"灰字 + 描边胶囊"，读起来像一个只读标签；而这一栏的内容是"按键"，
 * 用户要能一眼把它和旁边的文字标签区分开（VS Code / macOS 快捷键表都是键帽）。
 */
.st-key-val {
  flex: 0 0 auto;
  padding: 2px 8px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  background: var(--c-surface-2);
  color: var(--c-text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  line-height: 1.5;
  box-shadow: 0 1px 0 var(--c-border);
}
.st-key-tag {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-accent);
}

.st-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-text);
  border-radius: var(--radius-sm);
  font-size: var(--fs-14);
  cursor: pointer;
}
.st-btn:hover {
  background: var(--c-hover);
}
.st-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.st-btn-danger {
  border-color: var(--c-danger);
  background: var(--c-danger);
  color: var(--c-on-danger, #fff);
}
/* 【第 31 轮】悬停态必须单独写：`.st-btn:hover` 的优先级高于 `.st-btn-danger`，
   不覆盖的话危险按钮一悬停就变回普通灰底 —— 用户看到的是"这个按钮其实没危险"。 */
.st-btn-danger:hover {
  background: var(--c-danger);
  filter: brightness(1.08);
}
.st-btn-danger:disabled:hover {
  filter: none;
}
.st-btn-block {
  display: block;
  width: 100%;
  margin-top: 16px;
}

/*
 * 【第八十轮】备份记录列表。
 *
 * 行式单卡片（行间只一条发丝线，首行清零），不是一备份一卡片：保留份数默认
 * 7、上限 30，卡片式在设置窗这个窄栏里一屏只能看到两三份，"最后一份是什么
 * 时候"要滚动才读得到 —— 而这正是用户来这一栏最想知道的事。
 *
 * 时间用 `tabular-nums`：`2026-11-03 03:00` 与 `2026-11-03 15:00` 位数相同，
 * 等宽后一列时间竖着对齐，扫读时才不会跳。
 */
.st-bk-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin: 20px 0 8px;
}
.st-bk-run {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
}
.st-bk-list {
  margin: 0;
  padding: 0;
  list-style: none;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.st-bk-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  background: var(--c-surface);
}
.st-bk-item + .st-bk-item {
  border-top: 1px solid var(--c-border);
}
.st-bk-main {
  flex: 1 1 auto;
  /* 不加这条，长内容会把 .st-bk-acts 挤出可视区（flex 子项默认 min-width:auto） */
  min-width: 0;
}
.st-bk-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.st-bk-time {
  font-size: var(--fs-14);
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}
.st-bk-badge {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 7px;
  border-radius: 999px;
  font-size: var(--fs-12);
  line-height: 1.6;
  white-space: nowrap;
}
/* 徽标底色由状态色混出 12%：`--c-success` 当文字压 `--c-surface` 已过 AA，
   再给它铺一层同色极浅底，就同时有"可读"与"可辨"。 */
.st-bk-badge.is-ok {
  color: var(--c-success);
  background: color-mix(in srgb, var(--c-success) 12%, var(--c-surface));
}
.st-bk-badge.is-warn {
  color: var(--c-warning);
  background: color-mix(in srgb, var(--c-warning) 14%, var(--c-surface));
}
.st-bk-meta {
  margin-top: 2px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.st-bk-acts {
  display: flex;
  align-items: center;
  gap: 4px;
  flex: 0 0 auto;
}
/* 纯图标按钮：`--tap-min` 见 tokens（36–40px），比图标本身大一圈，
   否则相邻两个按钮的点击区会挤在一起。 */
.st-bk-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.st-bk-icon:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.st-bk-confirm {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-danger);
  border-radius: var(--radius-sm);
  background: var(--c-danger);
  color: var(--c-on-danger, #fff);
  font-size: var(--fs-12);
  white-space: nowrap;
  cursor: pointer;
}

/* 二次确认：叠在窗体内部（不是第二个模态，避免两层遮罩） */
.st-confirm {
  position: absolute;
  inset: auto 16px 16px 16px;
  padding: 14px 16px;
  background: var(--c-surface);
  border: 1px solid var(--c-danger);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-2);
}
.st-confirm-text {
  margin: 0 0 12px;
  font-size: var(--fs-14);
  line-height: 1.7;
  color: var(--c-text);
}
.st-confirm-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/*
 * ≥561px：分类回到左侧竖排（桌面 / 平板形态）。
 *
 * 这里必须把横滑档的三个属性全部反向撤销（`flex-direction` / `overflow` /
 * `border`），否则竖排导航会留着一条"底部边框 + 横向滚动容器"的遗产样式。
 * 只写 `flex-direction: column` 不够：`overflow-x: auto` 留着时，长分类名会
 * 让竖排导航横向滚动而不是换行。
 */
@media (min-width: 561px) {
  .st-body {
    flex-direction: row;
  }
  .st-nav {
    flex: 0 0 148px;
    flex-direction: column;
    align-items: stretch;
    gap: 2px;
    padding: 14px 10px;
    border-right: 1px solid var(--c-border);
    border-bottom: 0;
    overflow-x: hidden;
    overflow-y: auto;
  }
  .st-nav-item {
    flex: 0 1 auto;
    min-height: 0;
  }
  .st-cards {
    grid-template-columns: repeat(3, 1fr);
  }
}
</style>
