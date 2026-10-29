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
  Database,
  Keyboard,
  Palette,
  Paperclip,
  PenLine,
  RotateCcw,
  ShieldCheck,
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
import { api } from '../api/client'
import { bindingRows, prettyCombo } from '../composables/useKeybindings'
import { pushToast } from '../ui/toast'
import type { DailyStatItem } from '@shared/types'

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
  { id: 'data', label: '数据' },
]
const activeCategory = ref('appearance')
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

async function loadPrefs(): Promise<void> {
  try {
    prefs.value = (await api.get<Prefs>('/api/preferences')) ?? {}
  } catch {
    /* 取不到就用默认值：设置页显示默认值仍可操作，只是不持久 */
  }
}

/**
 * 写入一项偏好（即时生效）。
 *
 * 失败一律给 Toast 并**回滚内存值**：静默失败会让"设置了没保存"变成
 * 只有在换设备时才暴露的问题。
 */
async function putPref<K extends keyof Prefs>(key: K, value: Prefs[K]): Promise<void> {
  const prev = prefs.value[key]
  prefs.value = { ...prefs.value, [key]: value }
  try {
    await api.put('/api/preferences', { [key]: value })
  } catch (e) {
    prefs.value = { ...prefs.value, [key]: prev }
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
            </template>

            <!-- ── 编辑器（4.9：打字机开关 + 字号档位）── -->
            <template v-else-if="activeCategory === 'editor'">
              <h3 class="st-h3">编辑器</h3>
              <p class="st-desc">打字机模式让光标行始终保持在视口中部（5.13.2）。</p>
              <div class="st-row">
                <div class="st-row-text">
                  <span class="st-row-label">打字机模式</span>
                  <span class="st-row-hint">光标行保持居中，便于长文连续写作</span>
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

              <h4 class="st-h4 st-h4-2">正文字号</h4>
              <div class="st-seg" role="group" aria-label="正文字号档位">
                <button
                  v-for="px in [14, 16, 18]"
                  :key="px"
                  type="button"
                  class="st-seg-btn"
                  :class="{ 'is-on': fontSize === px }"
                  :aria-pressed="fontSize === px ? 'true' : 'false'"
                  @click="putPref('editor_font_size', px)"
                >
                  {{ px === 14 ? '小' : px === 16 ? '中' : '大' }}（{{ px }}px）
                </button>
              </div>
            </template>

            <!-- ── 写作（4.9：写作目标 + 时区；4.10：热图完整版）── -->
            <template v-else-if="activeCategory === 'writing'">
              <h3 class="st-h3">写作目标</h3>
              <p class="st-desc">
                每日目标字数（5.8.2）。设 0 表示不设目标 —— 目标进度条随之隐藏，
                而不是显示一条永远为 0% 的进度。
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
                决定"每日笔记"与统计按哪一天归组（5.8.1）。修改时区<strong>不重写</strong>历史
                记录 —— 历史日期是当时的事实。
              </p>
              <select
                class="st-select field-select"
                :value="timezone"
                aria-label="时区"
                @change="putPref('timezone', ($event.target as HTMLSelectElement).value)"
              >
                <option v-for="tz in TZ_OPTIONS" :key="tz" :value="tz">{{ tz }}</option>
              </select>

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
                每次保存前把旧内容存入历史。保留策略是<strong>数量优先的双上限</strong>
                （最近 N 天 ∩ 单篇最近 M 个版本），数量上限通常先触发。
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
              <p class="st-desc">
                按间隔自动把数据库复制一份到备份目录（5.12）。备份是<strong>整库拷贝</strong>，
                恢复时停服替换数据文件即可。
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
                路径须为绝对路径或以 <code>{DATA_DIR}</code> 开头，且规范化后不含
                <code>..</code>；否则服务端返回 400。
              </p>
            </template>

            <!-- ── 附件（4.9 / 5.10）── -->
            <template v-else-if="activeCategory === 'attachments'">
              <h3 class="st-h3">附件</h3>
              <p class="st-desc">
                附件脱离笔记后进入待清理队列，按保留天数自动删除（5.2.2）。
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
                键位存服务端 <code>preferences.keybindings</code>，跨设备同步
                （5.16）。自定义与冲突校验在参考面板里完成。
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
                修改密码会让<strong>所有设备下线</strong>（<code>token_version</code> 递增的必然
                结果，5.1），提交成功后需要重新登录。
              </p>
              <button type="button" class="st-btn st-btn-block" @click="goto('/change-password')">
                修改密码
              </button>
              <p class="st-hint">
                忘记密码时，在可执行文件所在目录运行
                <code>notes-server-&lt;平台&gt; reset-password &lt;新密码&gt;</code>
                后重启服务。
              </p>
            </template>

            <!-- ── 数据（4.9：导入 / 导出入口）── -->
            <template v-else>
              <h3 class="st-h3">数据</h3>
              <p class="st-desc">
                导入 ZIP / Markdown，导出全部或按文件夹 / 标签导出（4.11 / 5.11）。
              </p>
              <button type="button" class="st-btn st-btn-block" @click="goto('/transfer')">
                打开导入 / 导出
              </button>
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
  background: rgba(0, 0, 0, 0.45);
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
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.28);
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
.st-nav-item.is-active {
  background: var(--c-selected-soft);
  color: var(--c-text);
  font-weight: 500;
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
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.2);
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
.st-seg {
  display: flex;
  gap: 6px;
}
.st-seg-btn {
  flex: 1 1 0;
  min-height: var(--tap-min);
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  font-size: var(--fs-14);
  cursor: pointer;
}
.st-seg-btn.is-on {
  border-color: var(--c-accent);
  color: var(--c-text);
  font-weight: 500;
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
.st-key-val {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 1px 8px;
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
.st-btn-block {
  display: block;
  width: 100%;
  margin-top: 16px;
}

/* 二次确认：叠在窗体内部（不是第二个模态，避免两层遮罩） */
.st-confirm {
  position: absolute;
  inset: auto 16px 16px 16px;
  padding: 14px 16px;
  background: var(--c-surface);
  border: 1px solid var(--c-danger);
  border-radius: var(--radius-md);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.25);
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
