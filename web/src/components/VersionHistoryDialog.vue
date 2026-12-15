<script setup lang="ts">
// 4.11 版本历史（M3.8 第 5 批）+ 5.9 / 5.9.1 的数据契约。
//
// 口径（4.11 表格 + 5.9.1）：
//  ① **左侧版本列表**（时间倒序，游标分页 `GET /api/notes/:uid/versions`），
//     列表**不含正文**（服务端只回 title / size / createdAt）；
//  ② **右侧与当前版本的 diff**（双栏）：`GET /api/notes/:uid/versions/:vid/diff`
//     返回**两段全文**，diff 在前端算（5.9.1）；支持 `?against=<vid>` 对比
//     任意两个历史版本；
//  ③ 顶部提示按**当前配置**渲染（保留最近 N 个版本 · 最长 D 天）——**不得承诺
//     D 天内任意版本可回滚**（5.9：双上限取交集，数量上限通常先触发）；
//  ④ 底部"恢复此版本"**二次确认**（4.12：破坏性操作），恢复前服务端会自动
//     把当前内容存入历史；恢复走乐观锁（5.9 验收 C）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowRight, Copy, GitCompareArrows, X } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { DiffResult, VersionDetail, VersionItem } from '@shared/types'
import { diffRows, type DiffRow } from '../markdown/difflines'
import { pushToast } from '../ui/toast'
import { copyText } from '../ui/clipboard'
import ConfirmDialog from './ConfirmDialog.vue'
import DiffTable from './DiffTable.vue'

const props = defineProps<{ uid: string }>()
/**
 * `restored`：恢复成功。**宿主必须据此重新拉取正文**。
 *
 * 【第四十九轮 · 修真实缺陷】此前只有 `close` —— 恢复完成后对话框自己刷了版本列表
 * 与 diff，但**编辑器/列表毫不知情**：编辑器里的正文仍是恢复前那一份，标题也是。
 * 更糟的是紧接着的一次保存会把旧正文连同一个过期的 baseVersion 一起写回去：
 * 乐观锁会判 409（"笔记已在其他设备被修改"）—— 用户刚点完"恢复此版本"，回到编辑器
 * 打字却冲突，冲突内容还是他自己刚恢复掉的那一版。
 *
 * 行业口径（Notion / Google Docs / Confluence）都是"恢复后视图立即切到恢复结果"，
 * 不存在"恢复了但要刷新页面才看见"的中间态。
 */
const emit = defineEmits<{ (e: 'close'): void; (e: 'restored'): void }>()

const items = ref<VersionItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')

/**
 * 版本历史相关的四项偏好（4.9 / 5.9）。
 *
 * 【第 32 轮 · 修真实缺陷】此前对话框把保留策略那句话（"保留最近 30 个版本 / 约
 * 7.5 小时连续编辑"）**写死在模板里**。可设置 →「历史版本」允许改的是四个值：开关、
 * 保留天数、单篇上限、去重间隔 —— 用户把上限改成 200、去重改成 0（每次保存都记）
 * 之后，顶部那句提示仍然自称 30 个版本 / 7.5 小时。这是**界面在描述一个已经不存在的
 * 配置**，比不写更糟：用户会按这句话判断"还翻得到多久以前"，据此决定要不要先导出一份。
 *
 * 口径（5.9，不得违背）：双上限取交集 ⇒ 只能承诺"最近 N 个版本"与"最长 D 天"，
 * **不得**说成"D 天内的任意版本都能回滚"。所以提示按配置拼，两条限制都写出来。
 */
type VersionPrefs = {
  history_enabled?: boolean
  history_retain_days?: number
  history_max_versions?: number
  history_dedup_minutes?: number
}
const prefs = ref<VersionPrefs>({})
/** 偏好还没回来时为 true：不要拿默认值冒充用户配置。 */
const prefsUnknown = ref(true)

async function loadPrefs(): Promise<void> {
  try {
    prefs.value = (await api.get<VersionPrefs>('/api/preferences')) ?? {}
  } catch {
    /* 取不到就按默认值渲染 —— 与 5.9 的默认值一致，且下面会标注"按默认配置显示" */
  } finally {
    prefsUnknown.value = false
  }
}

/** 左侧选中的版本 id；null = 与当前版本对比。 */
const selected = ref<number | null>(null)
/** 双栏对比的另一方（against）；null = 当前版本。 */
const against = ref<number | null>(null)

const diffRowsData = ref<DiffRow[]>([])
const diffLoading = ref(false)
const diffError = ref('')
const diffTruncated = ref(false)

/**
 * 对比视图（单栏 / 双栏）**由对话框持有**（第七十四轮）。
 *
 * 用户报的缺陷："切到双栏 → 再选另一个版本 → 自动变回单栏"。
 * 根因不在按钮，在状态归属：`mode` 原本在 `DiffTable` 内部，而换版本会经历
 * `diffLoading` ⇒ 表格被卸载再挂载 ⇒ 局部状态归零。凡是"跨渲染周期要保留"的
 * 状态，都必须活在**寿命更长**的那一层。默认仍是单栏（git 原生 / GitHub 默认）。
 */
const diffMode = ref<'unified' | 'split'>('unified')

/**
 * 【第十六轮 · 补行业必备的「版本全文」视图】
 *
 * 原有右栏**只有 diff**（且 DiffTable 只显示改动行 ±3 行上下文），用户无法看到
 * 某个版本"当时整篇是什么样"。而 Notion（"点击任何过去版本，即可查看该页面
 * 在当时的状态"）、Google Docs（点版本文档就切到那一刻）、Notion 恢复前的
 * preview 都把**全文预览**当作版本历史的第一等公民 —— 恢复是一个覆盖当前
 * 正文的操作，只看几行 diff 就点下去是不可靠的。
 *
 * 后端 `GET /api/notes/:uid/versions/:vid`（services.VersionDetail）早已实现
 * 并且一直没人调用，这里把它接上，不新增任何端点。
 */
const viewMode = ref<'diff' | 'full'>('diff')
const fullText = ref('')
const fullLoading = ref(false)
const fullError = ref('')
const fullTruncated = ref(false)

/** 恢复此版本的二次确认（4.12）。 */
const restoring = ref(false)
const confirmRestore = ref<number | null>(null)

/** 4.12：喂给全局 ConfirmDialog 的载荷。 */
const restorePayload = computed(() =>
  confirmRestore.value !== null
    ? {
        title: '恢复到此版本？',
        detail:
          '当前内容会先自动存入版本历史，然后被此版本覆盖。此操作可通过再次选择版本回退。',
        confirmText: '恢复',
      }
    : null,
)

// ── 4.12「模态框」行：`Esc` 关闭 + 焦点归还 ─────────────────────────────
//
// 此前本对话框**完全没有 Esc 处理**：打开后按 Esc 毫无反应，只能点「关闭」。
// 焦点归还同理 —— 关掉后焦点被扔回文档开头，读屏用户要重新找一遍。
//
// 嵌套顺序必须写清：二次确认开着时，Esc 只关确认框，**不关整个版本历史**
// （否则用户按一次 Esc 就从两层界面直接掉出去，恢复操作也无从取消）。
let prevFocus: HTMLElement | null = null

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.preventDefault()
  e.stopPropagation()
  if (confirmRestore.value !== null) {
    confirmRestore.value = null
    return
  }
  emit('close')
}

onMounted(() => {
  prevFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown, true)
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
})

async function load(reset: boolean): Promise<void> {
  if (reset) {
    loading.value = true
    cursor.value = null
  } else {
    if (cursor.value === null || loadingMore.value) return
    loadingMore.value = true
  }
  errorText.value = ''
  try {
    const params = new URLSearchParams({ limit: '50' })
    if (!reset && cursor.value) params.set('cursor', cursor.value)
    const r = await api.getList<VersionItem[]>(`/api/notes/${props.uid}/versions?${params.toString()}`)
    const data = (r as { data?: VersionItem[] }).data ?? []
    const next = (r as { cursor?: string | null }).cursor ?? null
    if (reset) items.value = data
    else items.value.push(...data)
    cursor.value = next
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

onMounted(() => {
  void load(true)
  void loadPrefs()
})

/**
 * 顶部保留策略提示 —— **按当前配置渲染**，不再写死 30。
 *
 * 三种形态（都由真实偏好驱动）：
 *  ① 开关关闭：明说"不会记录新的版本"，否则用户改完正文回来看到列表没变会以为坏了；
 *  ② 去重间隔 0：每次保存都记，此时"约 N 小时"没有意义，改为直述；
 *  ③ 正常：`保留最近 N 个版本 · 最长 D 天（去重 M 分钟，约 X 小时连续编辑）`。
 *
 * 注意 ③ 里的两条限制是**交集**（5.9）：N 个版本通常先触发，所以主句写 N，
 * 天数只能作为上限出现，不能反过来说"D 天内的版本都还在"。
 */
const retainText = computed(() => {
  if (!prefsUnknown.value && prefs.value.history_enabled === false) {
    return '历史版本已关闭：不会记录新的版本，已有版本仍可查看与恢复'
  }
  const max = prefs.value.history_max_versions ?? 30
  const days = prefs.value.history_retain_days ?? 30
  const dedup = prefs.value.history_dedup_minutes ?? 15
  const head = `保留最近 ${max} 个版本 · 最长 ${days} 天`
  if (dedup <= 0) return `${head}（每次保存都记一版）`
  const hours = (max * dedup) / 60
  const span =
    hours >= 1 ? `约 ${Number(hours.toFixed(1))} 小时` : `约 ${max * dedup} 分钟`
  return `${head}（去重 ${dedup} 分钟，${span}连续编辑）`
})

/** 空版本库的说明：关闭状态下不能再说"继续编辑会自动记录"（那是假的）。 */
const emptyText = computed(() =>
  !prefsUnknown.value && prefs.value.history_enabled === false
    ? '历史版本已关闭，可在「设置 → 历史版本」重新开启'
    : '暂无历史版本，继续编辑会自动记录',
)

/** 右侧标题：说明左右两侧各是什么版本。 */
const rightTitle = computed(() => {
  if (against.value !== null) {
    const a = items.value.find((v) => v.id === against.value)
    return a ? `对比版本 #${a.id}` : `对比版本 #${against.value}`
  }
  return '当前版本'
})

/** 左侧被选版本的元信息（时间 / 大小），用于对比页头。 */
const selectedMeta = computed(() => items.value.find((v) => v.id === selected.value) ?? null)

/**
 * 改动统计（`+N −M`）。
 *
 * 【第五十轮】对比页原来只有"版本 #6 → 当前版本"一行，**没有任何量化信息**：
 * 用户看不出这次改动是"改了一个字"还是"重写了全文"，只能一行行往下读。
 * GitHub / VS Code / Obsidian 的 diff 头部一律带 `+N −M`，那是用户判断
 * "要不要继续看"的唯一依据。
 */
const counts = computed(() => {
  let add = 0
  let del = 0
  for (const r of diffRowsData.value) {
    if (r.kind === 'add') add += 1
    else if (r.kind === 'del') del += 1
  }
  return { add, del }
})

async function loadDiff(): Promise<void> {
  const vid = selected.value
  if (vid === null) {
    diffRowsData.value = []
    return
  }
  diffLoading.value = true
  diffError.value = ''
  diffTruncated.value = false
  try {
    const params = new URLSearchParams()
    if (against.value !== null) params.set('against', String(against.value))
    const qs = params.toString()
    const r = await api.get<DiffResult>(
      `/api/notes/${props.uid}/versions/${vid}/diff${qs ? `?${qs}` : ''}`,
    )
    const rows = await diffRows(r.base.content ?? '', r.compareTo.content ?? '')
    diffRowsData.value = rows
    diffTruncated.value = Boolean(r.base.truncated || r.compareTo.truncated)
  } catch (e) {
    diffError.value = e instanceof ApiRequestError ? e.message : '对比失败'
  } finally {
    diffLoading.value = false
  }
}

/**
 * 拉取选中版本的**完整正文**（行业：恢复前先看全文）。
 * 只在切到全文视图 / 全文态下换版本时调用，不随 diff 一起拉 —— 500 KB 的
 * 正文不该在用户只想看几行改动时白白走一次网络与解压。
 */
async function loadFull(): Promise<void> {
  const vid = selected.value
  if (vid === null) return
  fullLoading.value = true
  fullError.value = ''
  fullText.value = ''
  fullTruncated.value = false
  try {
    const d = await api.get<VersionDetail>(`/api/notes/${props.uid}/versions/${vid}`)
    fullText.value = d?.content ?? ''
    fullTruncated.value = Boolean(d?.truncated)
  } catch (e) {
    fullError.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    fullLoading.value = false
  }
}

function setViewMode(m: 'diff' | 'full'): void {
  viewMode.value = m
  if (m === 'full' && selected.value !== null && !fullText.value && !fullError.value) {
    void loadFull()
  }
}

/** 复制此版本全文（Google Docs「Make a copy」/ Notion「拷贝区块」的等价入口）。 */
async function copyFullText(): Promise<void> {
  const ok = await copyText(fullText.value)
  pushToast(ok ? '已复制此版本全文' : '复制失败，请检查浏览器剪贴板权限', ok ? 'info' : 'error')
}

function selectVersion(v: VersionItem): void {
  selected.value = v.id
  // 选新基准时清掉 against（否则两个历史版本的组合会让用户失去方位）。
  against.value = null
  // 全文缓存必须随版本失效 —— 否则切到另一版本还显示上一篇的正文。
  fullText.value = ''
  fullError.value = ''
  fullTruncated.value = false
  void loadDiff()
  if (viewMode.value === 'full') void loadFull()
}

/**
 * 【第十六轮 · 补规格 5.9.1 的 UI 入口】对比**任意两个历史版本**。
 *
 * `?against=<vid>` 在后端（versionHandler.Diff）和本组件的 `against` / `rightTitle`
 * 里都已就绪，但模板里**从来没有任何控件**能把它设成非 null —— 代码完整、
 * 功能不可达。GitHub 的 compare / VS Code 的 timeline "Select for compare"
 * 都是同一件事：先选基准，再把另一项标成对比方。
 *
 * 基准与对比方不能是同一版本（diff 自己没意义），故命中时给提示而不是静默。
 */
function setAgainst(v: VersionItem): void {
  if (v.id === selected.value) {
    pushToast('请选择与当前基准不同的版本', 'info')
    return
  }
  against.value = v.id
  viewMode.value = 'diff'
  void loadDiff()
}

function clearAgainst(): void {
  if (against.value === null) return
  against.value = null
  void loadDiff()
}

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

/**
 * 恢复到此版本。
 *
 * 【第四十九轮 · 修真实缺陷】**必须带乐观锁的 `version`。**
 *
 * 服务端的 `POST /api/notes/:uid/restore/:vid` 与 PUT 笔记同口径（5.9 验收 C：
 * 恢复也走乐观锁），body 里要 `{ version: 当前版本号 }`。此前这里发的是**空 body**
 * —— 服务端读到 `Version = 0`，与库里的版本号不等，于是**每一次恢复都 409**
 * （"笔记已在其他设备被修改"）。而且 409 被下面那个 catch 翻译成"版本冲突，
 * 请刷新后重试"，用户按提示刷新再试**还是 409**：这不是提示文案的问题，
 * 是这条链路从来没通过。
 *
 * 为什么在这里现取版本号，而不是让宿主把 `version` 传进来：
 *   · 版本历史有两个宿主（编辑器、列表页卡片右键），列表页手里的 `version`
 *     可能是几分钟前的，真正该用的是"点下恢复那一瞬间"的版本号；
 *   · 乐观锁的意义正是"提交时再比一次"。现取（`GET /api/notes/:uid` 只读）之后
 *     立刻提交，窗口极小；真被别人改了，409 就是**正确答案**，此时提示用户刷新。
 */
async function doRestore(): Promise<void> {
  const vid = confirmRestore.value
  confirmRestore.value = null
  if (vid === null) return
  restoring.value = true
  try {
    const cur = await api.get<{ version: number }>(`/api/notes/${props.uid}`)
    await api.post(`/api/notes/${props.uid}/restore/${vid}`, { version: cur.version })
    pushToast('已恢复到此版本', 'info')
    await load(true)
    await loadDiff()
    // 宿主据此重新拉正文（见 emit 声明处的说明）。
    emit('restored')
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      pushToast('版本冲突：笔记已被其他设备修改，请刷新后重试', 'error')
    } else {
      pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    }
  } finally {
    restoring.value = false
  }
}
</script>

<template>
  <!--
    【第四十九轮 · 修 bug】必须 Teleport 到 body。

    用户报的是"桌面端布局不对，右侧被屏幕截掉了"——量下来是**containment** 的锅：
    `.shell-main` 上有 `contain: layout paint`（性能优化，见 AppShell.vue）。CSS
    Containment 规范里，`contain: paint` 会让该元素**成为 fixed 后代的包含块**，
    并按它的 padding box **裁剪**后代。

    于是 `.vh-mask { position: fixed; inset: 0 }` 根本不是"铺满视口"：它以
    `.shell-main` 的盒子为原点（这个盒子被 `translateX(--rail-shift)` 推到了
    480~560px 处、宽度仍是视口宽），880px 的对话框在其中居中 ⇒ 左缘落在
    840px 左右，右缘 1720px，**超出 1440 视口**；多出来的部分被 `contain: paint`
    直接裁掉。表现就是"右边被切掉一截"，且**视口越宽越明显**（居中偏移量随
    容器变宽而变大），窄屏反而看不出来 —— 这也解释了为什么此前几轮没抓到。

    修法只有一条正路：让对话框**脱离这个子树**。改 `position: absolute` 或调
    z-index 都没用 —— 包含块与裁剪是 containment 给的，只有 Teleport 能跳出。
    项目里 `ConfirmDialog` 本来就是 Teleport 到 body 的（它要叠在所有对话框之上），
    这里与之对齐，两层的层级关系也随之正确（确认框仍后挂载、仍在最上）。
  -->
  <Teleport to="body">
    <div class="vh-mask" @click.self="emit('close')">
    <div class="vh-dialog" role="dialog" aria-modal="true" aria-label="版本历史">
      <header class="vh-head">
        <h2>版本历史</h2>
        <!-- 5.9：双上限取交集，数量上限通常先触发 → 文案以"最近 N 个版本"为主句，
             且 N / 天数 / 去重间隔都读**当前配置**（第 32 轮修：原来写死 30）。 -->
        <p class="vh-retain">{{ retainText }}</p>
        <!--
          【第四十七轮 · 图标统一】关闭按钮原来是 `✕`（U+2715）**字符**：
          它是文本，随字体渲染，与全站 lucide 线性图标的线宽 / 圆角 / 视觉重量
          都不一致（同一个"关闭"动作在设置、快捷键、编辑器抽屉里都是 lucide `X`）。
          改为同一个 `X` 组件。
        -->
        <button type="button" class="vh-close" aria-label="关闭" @click="emit('close')">
          <X :size="16" />
        </button>
      </header>

      <div class="vh-body">
        <!-- 左：版本列表（时间倒序）。 -->
        <aside class="vh-list" aria-label="版本列表">
          <p v-if="errorText" class="vh-error" role="alert">{{ errorText }}</p>
          <p v-if="loading" class="vh-loading">加载中…</p>
          <!-- 空版本库不该是"一片空白 + 一个加载更多"，专业软件都给一句解释。 -->
          <p v-else-if="items.length === 0" class="vh-list-empty">
            {{ emptyText }}
          </p>
          <ul v-else>
            <li
              v-for="v in items"
              :key="v.id"
              class="vh-row"
              :class="{ 'as-against': against === v.id }"
            >
              <button
                type="button"
                class="vh-item"
                :class="{ on: selected === v.id }"
                :aria-current="selected === v.id"
                @click="selectVersion(v)"
              >
                <span class="vh-item-title">{{ v.title || '（无标题）' }}</span>
                <span class="vh-item-meta">{{ fmt(v.createdAt) }} · {{ fmtSize(v.size) }}</span>
              </button>
              <!--
                「设为对比方」：5.9.1 的 `?against=<vid>` 在后端与 script 里都早已
                就绪，缺的只是这个入口。按钮与主按钮**并列**（不是嵌套 button），
                且常驻可见 —— 藏进 hover 会让触屏完全没有这个能力。
              -->
              <button
                type="button"
                class="vh-compare"
                :title="`把版本 #${v.id} 设为对比方`"
                :aria-label="`把版本 #${v.id} 设为对比方`"
                @click="setAgainst(v)"
              >
                <GitCompareArrows :size="14" aria-hidden="true" />
              </button>
            </li>
          </ul>
          <div class="vh-more">
            <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="load(false)">
              {{ loadingMore ? '加载中…' : '加载更多' }}
            </button>
          </div>
        </aside>

        <!-- 右：与当前版本（或另一历史版本）的对比。
             【第五十轮】布局与比对格式重做，逐条理由见下方 <style> 里的大段注释。 -->
        <section class="vh-diff" aria-label="版本对比">
          <div class="vh-diff-head">
            <span class="vh-side">
              <span class="vh-side-tag">版本 #{{ selected ?? '—' }}</span>
              <span v-if="selectedMeta" class="vh-side-meta">
                {{ fmt(selectedMeta.createdAt) }}
              </span>
            </span>
            <ArrowRight :size="14" class="vh-arrow" aria-hidden="true" />
            <span class="vh-side">
              <span class="vh-side-tag">{{ rightTitle }}</span>
              <!-- 任意两版本对比时可一键回到"与当前版本比"，不留隐藏状态。 -->
              <button
                v-if="against !== null"
                type="button"
                class="vh-against-clear"
                title="改回与当前版本对比"
                aria-label="改回与当前版本对比"
                @click="clearAgainst()"
              >
                <X :size="12" aria-hidden="true" />
              </button>
            </span>
            <!--
              改动统计（`+N −M`）：用户判断"要不要继续看"的唯一依据。
              用等宽数字 + 方块底色（GitHub diffstat 的口径），不套 999px 胶囊 ——
              两个胶囊在一行里会读成"两个标签"，而它们其实是同一处的增删计数。
            -->
            <span v-if="viewMode === 'diff' && counts.add + counts.del > 0" class="vh-chips">
              <span class="vh-chip add" :title="`新增 ${counts.add} 行`">+{{ counts.add }}</span>
              <span class="vh-chip del" :title="`删除 ${counts.del} 行`">−{{ counts.del }}</span>
            </span>
            <!--
              【第十六轮】「差异 / 全文」分段：Notion / Google Docs 的版本历史都是
              "点版本即看到当时的完整状态"，恢复前尤其需要。用 `.vh-tab` 而不是
              DiffTable 的 `.dt-mode-btn`，两者是不同的维度（单/双栏 vs 差异/全文）。
            -->
            <span class="vh-tabs" role="group" aria-label="查看方式">
              <button
                type="button"
                class="vh-tab"
                :class="{ on: viewMode === 'diff' }"
                :aria-pressed="viewMode === 'diff'"
                @click="setViewMode('diff')"
              >差异</button>
              <button
                type="button"
                class="vh-tab"
                :class="{ on: viewMode === 'full' }"
                :aria-pressed="viewMode === 'full'"
                :disabled="selected === null"
                @click="setViewMode('full')"
              >全文</button>
            </span>
          </div>
          <!--
            【第十六轮】差异 / 全文两套视图。默认仍是差异（规格 4.11 的口径不变，
            现有回归判据也都跑在差异态）；切到全文才去拉单版本正文。
          -->
          <template v-if="viewMode === 'diff'">
          <p v-if="diffTruncated" class="vh-banner" role="status">
            版本正文超过 500 KB，服务端已截断，对比结果可能不完整。
          </p>
          <p v-if="diffError" class="vh-error" role="alert">{{ diffError }}</p>
          <div v-else-if="selected === null" class="vh-empty">
            <ArrowRight :size="18" class="vh-empty-ico" aria-hidden="true" />
            <p>在左侧选择一个版本，查看它与当前版本的差异</p>
          </div>
          <!--
            【第六十二轮】改用共用的 `DiffTable`：它只渲染"改动行 + 前后各 3 行上下文"，
            其余未改动行折叠成一条可展开的横条（GitHub / `git diff -U3` 口径）。

            原来这里把**全量行**塞进 `<tr>`：一篇 3000 行的笔记只改了两行，也要渲染
            3000 行 DOM —— 打开慢、滚动条细如发丝，用户还得自己翻过 2998 行找改动。
            diff 计算本身没有变（仍是 `diffRows`），省下的是渲染。

            【第七十四轮】`v-model:mode` + `loading`：
              · 视图模式由本对话框持有，换版本不再被重置（见 script 里 diffMode 的说明）；
              · 计算中**不再卸载表格**，只把正文区换成一行提示 —— 工具栏（即模式开关）
                始终在，用户切好的视图不会在加载的那一瞬间消失。
          -->
          <DiffTable
            v-else
            v-model:mode="diffMode"
            :rows="diffRowsData"
            :loading="diffLoading"
            label="与当前版本的差异"
            :left-label="selected === null ? '旧版本' : `版本 #${selected}`"
            :right-label="rightTitle"
          />
          </template>
          <template v-else>
            <div v-if="selected === null" class="vh-empty">
              <ArrowRight :size="18" class="vh-empty-ico" aria-hidden="true" />
              <p>在左侧选择一个版本，查看它当时的完整内容</p>
            </div>
            <template v-else>
              <!--
                行业口径：Google Docs 的 "Make a copy" / Notion 的"拷贝旧版本区块"。
                恢复之前能先复制一份全文，等价于给不可逆操作多留一条退路。
              -->
              <div class="vh-full-bar">
                <span>版本 #{{ selected }} 的完整内容</span>
                <button
                  type="button"
                  class="vh-copy"
                  :disabled="!fullText"
                  @click="copyFullText()"
                >
                  <Copy :size="14" aria-hidden="true" /><span>复制全文</span>
                </button>
              </div>
              <p v-if="fullTruncated" class="vh-banner" role="status">
                版本正文超过 500 KB，服务端已截断，此处只显示前半部分。
              </p>
              <p v-if="fullLoading" class="vh-loading">加载中…</p>
              <p v-else-if="fullError" class="vh-error" role="alert">{{ fullError }}</p>
              <pre v-else class="vh-full-text">{{ fullText || '（此版本为空）' }}</pre>
            </template>
          </template>
        </section>
      </div>

      <footer class="vh-foot">
        <!-- 恢复的后果写在按钮旁边（行业口径：破坏性动作的原因要贴着动作说）。
             D1：版本快照只存 title + content（方案书 5.9），恢复不会带回 metadata /
             标签 / 文件夹 / 归档状态。必须在这里如实说明，避免用户以为"整篇都回到过去"。 -->
        <span class="vh-foot-hint">
          恢复前会自动把当前内容存入版本历史；仅恢复正文与标题，封面 / 别名 / 自定义属性 / 标签 / 文件夹 / 归档状态保持当前值
        </span>
        <div class="vh-foot-acts">
          <button type="button" class="vh-btn" @click="emit('close')">关闭</button>
          <button
            v-if="selected !== null"
            type="button"
            class="vh-btn primary"
            :disabled="restoring"
            @click="confirmRestore = selected"
          >
            {{ restoring ? '恢复中…' : '恢复此版本' }}
          </button>
        </div>
      </footer>

      <!--
        4.12：恢复此版本需二次确认（4.11 原文）→ 走**全局唯一**的 ConfirmDialog。
        它 Teleport 到 body，故叠在本对话框之上（DOM 顺序在后），z-order 正确。
        Esc 的嵌套语义见 script 里的 onKeydown：确认框开着时只关确认框。
      -->
      <ConfirmDialog
        :payload="restorePayload"
        @confirm="doRestore"
        @close="confirmRestore = null"
      />
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.vh-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
}
.vh-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  /*
   * 960 而不是 880（第七十四轮）：双栏对比是"一左一右两段正文"，每半栏在 880 下
   * 只有约 300px，长段落会碎成三四行；960 时每半栏 340px，与 GitHub 的 split
   * 视图（正文区约 700px / 2）同一量级。判据 `acc-ui30` 同步改为 min(960, vw−48)。
   */
  width: min(960px, calc(100vw - 48px));
  height: min(680px, calc(100vh - 48px));
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  overflow: hidden;
}
.vh-head {
  position: relative;
  padding: 14px 52px 12px 20px;
  border-bottom: 1px solid var(--c-border);
}
.vh-head h2 {
  margin: 0;
  font-size: var(--fs-16);
  font-weight: 600;
  color: var(--c-text);
}
.vh-retain {
  margin: 3px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-close {
  position: absolute;
  top: 12px;
  right: 12px;
  /* 图标形态（第四十七轮）：`✕` 字符改用 lucide `X` 后必须显式居中（SVG 是
   * 替换元素，不享受按钮 UA 的 `text-align: center` 垂直居中）。 */
  display: flex;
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
.vh-close:hover {
  color: var(--c-text);
  background: var(--c-hover);
}

.vh-body {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  /* 4.2【移动优先】：基础态单列（版本列表在上、diff 在下），宽屏才左右分栏。 */
  grid-template-columns: 1fr;
  grid-template-rows: 180px 1fr;
}
.vh-list {
  border-right: 0;
  border-bottom: 1px solid var(--c-border);
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
}
.vh-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
/*
 * 版本项（第七十四轮重做）。
 *
 * 旧选中态是"强调色描边 + 浅底"，在一列 8px 内边距的列表里，描边框会与相邻项
 * 挤在一起、看起来像两个格子套在一起。行业口径（GitHub 的 commit 列表、
 * VS Code 的 timeline、Notion 的版本侧栏）一律是**左侧竖条 + 浅底**：
 * 竖条是"哪一项"的答案，浅底是"这一项被选中"的答案，两条视觉通道不打架。
 */
/*
 * 【第十六轮】一行 = 主按钮 + 「设为对比方」，两者**并列**——
 * HTML 不允许 button 嵌 button（点击会被内层吞掉），故拆成兄弟节点。
 */
.vh-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 2px;
}
/* 对比方用虚线 outline：不占盒尺寸，且与"基准"的左侧实心竖条是两条独立视觉通道。 */
.vh-row.as-against .vh-item {
  outline: 1px dashed var(--c-accent);
  outline-offset: -1px;
}
.vh-compare {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  opacity: 0.6;
  cursor: pointer;
}
.vh-compare:hover,
.vh-row.as-against .vh-compare {
  opacity: 1;
  color: var(--c-accent);
  background: var(--c-hover);
}
.vh-item {
  position: relative;
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.vh-item:hover {
  background: var(--c-hover);
}
.vh-item.on {
  background: var(--c-selected-soft);
}
.vh-item.on::before {
  content: '';
  position: absolute;
  left: 0;
  top: 8px;
  bottom: 8px;
  width: 2px;
  border-radius: 2px;
  background: var(--c-accent);
}
.vh-item-title {
  width: 100%;
  font-size: var(--fs-14);
  font-weight: 500;
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.vh-item-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.vh-list-empty {
  margin: auto;
  padding: 12px;
  text-align: center;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-more {
  padding: 8px 0 0;
}
.vh-more button {
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

/*
 * ── 对比栏（第二栏）──────────────────────────────────────────────────────
 *
 * 这里只剩"壳"：页头（两侧版本 + `+N −M` 统计）、提示/错误行，以及一个撑满
 * 剩余高度的 `DiffTable`。表格的逐条口径（双行号 / 符号列 / 行内高亮 / 未改动行
 * 折叠）都在 `components/DiffTable.vue` 里 —— 第五十轮把它们写在本文件时，
 * 冲突弹窗那边还是"两段全文并排"，同一个产品出现了两种比对格式。
 */
.vh-diff {
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
}
.vh-diff-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--c-border);
  font-size: var(--fs-14);
  color: var(--c-muted);
  min-width: 0;
}
.vh-side {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.vh-side-tag {
  color: var(--c-text);
  font-size: var(--fs-12);
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.vh-side-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.vh-arrow {
  flex: 0 0 auto;
  color: var(--c-muted);
}
/*
 * `+N −M`：方块底色 + 等宽数字（GitHub diffstat）。
 *
 * 不用 999px 胶囊 —— 胶囊是"标签"的形状，而这里是一组**计数**；两个胶囊并排
 * 还会与"对比版本"的语义抢读。方块 + 语义色（绿增红删）足够，且与下方 diff
 * 表里的行底色是同一套色相。
 */
.vh-chips {
  margin-left: auto;
  display: flex;
  gap: 4px;
  flex: 0 0 auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  font-variant-numeric: tabular-nums;
}
.vh-chip {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--radius-xs);
}
.vh-chip.add {
  color: var(--c-success);
  background: color-mix(in srgb, var(--c-success) 12%, transparent);
}
.vh-chip.del {
  color: var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 12%, transparent);
}
.vh-against-clear {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.vh-against-clear:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
/*
 * 「差异 / 全文」分段：连体两枚、零间隙、共享内分隔线（与 DiffTable 的
 * `.dt-mode-btn` 同一形态语言，但用独立类名，避免与"单栏/双栏"那组混淆）。
 * 激活态只换底色与前景色 —— `font-weight` 会改字形步进，让每个行内 flex
 * 子项重新量宽（真重排），项目已明令禁止。
 */
.vh-tabs {
  margin-left: 8px;
  display: inline-flex;
  flex: 0 0 auto;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  overflow: hidden;
}
.vh-tab {
  min-height: 24px;
  padding: 0 10px;
  border: 0;
  border-right: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
}
.vh-tab:last-child {
  border-right: 0;
}
.vh-tab:hover:not(:disabled) {
  color: var(--c-text);
  background: var(--c-hover);
}
.vh-tab.on {
  background: var(--c-selected-soft);
  color: var(--c-nav-active-fg);
}
.vh-tab:disabled {
  opacity: 0.5;
  cursor: default;
}
/* ── 全文视图（第十六轮）────────────────────────────────────────────── */
.vh-full-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--c-border);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-full-bar > span {
  flex: 1 1 auto;
  min-width: 0;
}
.vh-copy {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 28px;
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-12);
  cursor: pointer;
}
.vh-copy:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.vh-copy:disabled {
  opacity: 0.5;
  cursor: default;
}
.vh-full-text {
  flex: 1 1 auto;
  min-height: 0;
  margin: 0;
  padding: 16px;
  overflow: auto;
  /* 版本正文是 Markdown 源码，按源码读；不用渲染态样式去假装是预览。 */
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-14);
  line-height: 1.7;
  color: var(--c-text);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  tab-size: 2;
}
.vh-banner {
  margin: 8px 16px 0;
  padding: 6px 10px;
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-sm);
  font-size: var(--fs-12);
  color: var(--c-text);
}
.vh-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.vh-loading {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
/*
 * 空态：图标 + 一句说明，**在整栏里居中**。
 *
 * 旧版是一行贴顶的灰字，一栏空着会让人以为下面还在加载。给一个 18px 的方向
 * 图标（指向左侧列表）比纯文字更快传达"这一步要你做什么"。
 */
.vh-empty {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6);
  text-align: center;
}
.vh-empty-ico {
  color: var(--c-muted);
  opacity: 0.7;
  /* 图标朝左：指示"去左侧选一个版本"（`ArrowRight` 旋转 180°）。 */
  transform: rotate(180deg);
}
.vh-empty p {
  margin: 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
/*
 * 表格本身的样式（双行号 / 符号列 / 行内 mark / 折叠条）已随渲染逻辑一起移进
 * `components/DiffTable.vue`（第六十二轮）—— 那边与冲突弹窗共用同一份，
 * 在这里再写一遍就会出现"同一个产品两种 diff 外观"。
 */

.vh-foot {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 12px 20px;
  border-top: 1px solid var(--c-border);
}
/* 恢复的后果贴在动作旁边：破坏性操作的"为什么"不该只藏在二次确认里。 */
.vh-foot-hint {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-foot-acts {
  flex: none;
  display: flex;
  gap: 8px;
}
.vh-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.vh-btn:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.vh-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.vh-btn.primary:hover:not(:disabled) {
  color: var(--c-on-accent);
  filter: brightness(0.94);
}
.vh-btn:disabled {
  opacity: 0.6;
  cursor: default;
}

/* 4.2【移动优先】：宽度够了左右分栏（列表 + diff）。 */
@media (min-width: 721px) {
  .vh-body {
    grid-template-columns: 260px 1fr;
    grid-template-rows: auto;
  }
  .vh-list {
    border-right: 1px solid var(--c-border);
    border-bottom: 0;
  }
}

</style>
