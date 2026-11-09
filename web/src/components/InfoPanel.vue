<script setup lang="ts">
// 4.4.3.2 桌面端信息面板（大纲 / 出链 / 反链 / 导图）。
//
// 5.6 已在后端完整实现这四项能力，但桌面端三栏布局里**没有任何打开它们的入口**。
// 本组件就是那个入口的内容侧：编辑器标题栏的「信息面板」按钮负责呼出容器，
// 容器与本组件之间只传 `uid` 与 `content`。
//
// 与 4.4.2.5 属性面板的关系（方案书写死）：
//   · **互斥**：同时只允许展开一个（两者都占右侧 320px）；
//   · **对称**：同一套折叠组件、同一套 `localStorage` 键规范、同一套挤压/覆盖
//     规则（见 state/panel.ts 与 NoteEditorView 的 .body / .panel 布局）。
//
// 移动端**不引入本组件**：4.4.3.2 明文"移动端沿用 4.3.5 的右抽屉"。
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api/client'
import type { BacklinkRef, OutgoingLink, MentionRef, MentionsResult } from '@shared/types'
import { buildOutline, type OutlineItem } from '../editor/outline'
import ConfirmDialog from './ConfirmDialog.vue'
import { loadMarkmap } from '../markdown/lazy'

type Tab = 'outline' | 'outgoing' | 'backlinks' | 'mindmap'

const TABS: { key: Tab; text: string }[] = [
  { key: 'outline', text: '大纲' },
  { key: 'outgoing', text: '出链' },
  { key: 'backlinks', text: '反向链接' },
  { key: 'mindmap', text: '思维导图' },
]

const props = defineProps<{
  uid: string
  /** 源码正文：大纲与导图都由它现算（预览组件未必挂载）。 */
  content: string
  /**
   * 5.6：编辑器可视区顶部的**源码行号**（1-based），由编辑器页滚动时算出并
   * 节流传入。大纲据此高亮"当前所在章节"。
   *
   * 【第七轮代码审查补录】此前没有这个 prop —— 5.6 的"监听编辑器滚动，当前
   * 滚动位置对应的大纲条目高亮"没有任何载体。
   */
  activeLine?: number
  /**
   * 【M3 第 6 批】外部（命令面板的四个可搜索动作，4.4.3.2）要求切到某个标签。
   *
   * 选中态默认是**组件内部**的（用户点标签即在组件内完成，不必惊动父级），
   * 但"显示反向链接"这条命令的发起点在命令面板，它拿不到本组件的实例 ——
   * 故补一条**单向下传**的 prop，父级改它就切标签，组件内点标签仍走自己的
   * `tab`，不做双向绑定（双向会让"点标签"这个纯本地动作变成一次跨组件写）。
   */
  activeTab?: Tab
}>()

const emit = defineEmits<{
  /**
   * 跳到本篇第 N 行（1-based，与 data-line 同基准）。
   *
   * 大纲比正文晚一拍（`content` 走 200 ms 节流），点击时 `line` 可能已经偏了。
   * 故一并回传 `text` 与 `occurrence`（同名标题第几次出现，0-based）：这是
   * **不随行号漂移**的稳定标识，父级据此在当前正文里重新解析行号。
   * 只靠"最近的同名标题"会在重复标题上跳错章节（第二十八轮实测）。
   */
  (e: 'goto-line', line: number, text: string, level: number, occurrence: number): void
  /**
   * 打开另一篇笔记。`line` 可选 —— **只有反链上下文能带**：
   * 反链的 contexts[].line 命中行就在被打开的那篇里（5.6 跳转协议）；
   * 出链的 line 是链接写在**当前篇**里的行号，带到目标篇没有意义，故不带。
   */
  (e: 'open-note', uid: string, line?: number): void
  (e: 'error', message: string): void
  /**
   * 【第三轮专项审查】**大纲是否真的在屏幕上**。
   *
   * `activePanel === 'info'` 只能说明信息面板开着，但面板有四个标签
   * （大纲 / 出链 / 反向链接 / 思维导图）—— 停在"出链"时大纲一个像素都没渲染，
   * 父级却仍在每帧跑 `computeActiveLine`。父级拿不到组件内部的 `tab`，
   * 故由本组件在标签变化时主动上报。
   */
  (e: 'outline-visible', visible: boolean): void
}>()

const tab = ref<Tab>('outline')

/*
 * 监听外部下传的 `activeTab`。
 *
 * 只在**传入值与当前值不同**时才写：同一个动作连按两次（"显示大纲"×2）
 * 不该有任何可见变化。用 watch 而不是把 prop 直接当 v-model —— 后者会让
 * 组件内点标签反过来要求父级同步，把一个纯本地动作升级成跨组件写。
 */
watch(
  () => props.activeTab,
  (v) => {
    if (v && v !== tab.value) tab.value = v
  },
)

/*
 * 把"大纲是否可见"告诉父级（声明处有完整理由）。
 *
 * `immediate: true` 是必要的：面板刚打开时若停在"出链"，父级必须立刻知道
 * "不要挂滚动监听"，否则要等用户切一次标签才生效 —— 而默认标签就是大纲，
 * 最常见的情形其实是"打开即为可见"，这次上报让父级无需猜初值。
 */
watch(
  tab,
  (v) => emit('outline-visible', v === 'outline'),
  { immediate: true },
)

// ── 大纲 ──────────────────────────────────────────────────────────────

/*
 * 【第三轮专项审查】大纲的解析与查找**只在"大纲"标签被选中时发生**。
 *
 * 原实现无条件 `buildOutline(props.content)`，而 `outline` 又被
 * `activeOutlineIndex` 依赖、后者被一个 `watch` 订阅 —— Vue 会在依赖变化时
 * **立即求值**被 watch 的 computed，所以哪怕停在"出链"标签，每敲一次字
 * （`panelContent` 每 200 ms 更新）也要全文扫一遍标题树，滚动时每帧还要再
 * 二分一次。停在这个标签的用户根本看不到大纲，却一直在为它付费。
 *
 * 非大纲标签时返回空数组：短路掉 `props.content` 的读取后，这个 computed 的
 * 依赖就只剩 `tab` 本身 —— 敲字不再让它失效，解析也自然不发生。
 */
const outline = computed<OutlineItem[]>(() =>
  tab.value === 'outline' ? buildOutline(props.content) : [],
)

/**
 * 与 `outline` 同序：该标题文本在全文里的**第几次出现**（0-based）。
 *
 * 这是大纲条目的稳定标识 —— 行号会因为在前面插入/删除一段而整体漂移，
 * 出现序号不会。父级点击时用它在当前正文里重新解析行号，避免"点了第 3 个
 * 同名章节却跳到第 1 个"（第二十八轮 CDP 实测缺陷）。与 `outline` 一样门控
 * 在大纲标签上，停在别的标签时连这个 O(n) 的 Map 都不建。
 */
const outlineOccurrences = computed<number[]>(() => {
  if (tab.value !== 'outline') return []
  const seen = new Map<string, number>()
  return outline.value.map((o) => {
    const n = seen.get(o.text) ?? 0
    seen.set(o.text, n + 1)
    return n
  })
})

/**
 * 5.6：当前所在的标题索引 —— **最后一个行号 ≤ activeLine 的标题**。
 *
 * 取"最后一个 ≤"而不是"最近的一个"：两个标题之间可能有几十行，用户在中间
 * 任何位置都应归属**上一个**标题 —— 这是所有编辑器的通行做法（VS Code 大纲、
 * Typora 目录、Notion 目录同理）。
 *
 * activeLine 小于第一个标题行号时返回 -1（标题之前的导言区不高亮任何项）。
 */
/**
 * 【M3 第 4 批 · 第十三轮】**auto-reveal**：高亮项变化时把它滚进可视区。
 *
 * 行业标准（VS Code 大纲 / Typora 目录 / Obsidian outline / Notion 目录）都有
 * 这一条 —— 只有"高亮"而没有"把高亮项带进视野"，长文档里高亮发生在列表
 * 下半部，用户看到的是"大纲一动不动"，等于没有。
 *
 * 性能取舍（4.14 性能第一）：
 *   · **只在索引变化时跑**，不是每次滚动 —— 滚动监听那一路已经由 `activeLine`
 *     的 rAF 合并 + `scrollTop` 早退闸收敛过（见 NoteEditorView）；
 *   · **只在真的越界时才写 `scrollTop`**。改 scrollTop 不触发重排（滚动是
 *     合成/绘制层的事），但读 `getBoundingClientRect` 是一次强制布局 ——
 *     故把它限制在"章节切换"这个低频事件上；
 *   · 不用 `scrollIntoView({ behavior: 'smooth' })`：smooth 是**逐帧动画**，
 *     且它可能连带滚动祖先容器。这里手动算差值、一次写入，等价 `block:'nearest'`。
 */
const bodyEl = ref<HTMLElement | null>(null)
const olList = ref<HTMLElement | null>(null)

function revealActive(i: number): void {
  const c = bodyEl.value
  const li = olList.value?.children[i] as HTMLElement | undefined
  if (!c || !li) return
  const cr = c.getBoundingClientRect()
  const lr = li.getBoundingClientRect()
  // 8px 呼吸：贴着边缘看不出"它已经在视野里了"。
  const M = 8
  if (lr.top < cr.top + M) c.scrollTop -= cr.top + M - lr.top
  else if (lr.bottom > cr.bottom - M) c.scrollTop += lr.bottom - cr.bottom + M
}

/*
 * 【第十轮】**声明顺序即依赖顺序**：下面这个 `watch` 必须排在
 * `activeOutlineIndex` 的 `const` **之后**。
 *
 * 曾经被调到了前面 —— `const` 有暂时性死区（TDZ），watch 在声明之前读它
 * 会抛 `ReferenceError: Cannot access 'activeOutlineIndex' before
 * initialization`。而**生产构建下 Vue 的 logError 不 rethrow**（4.15 记录过
 * 同一个坑）：setup 抛错只进 console.error，组件被渲染成 `<!---->` 注释占位
 * —— 表现就是"信息面板能打开，但大纲一片空白，连『这篇笔记还没有标题』
 * 都没有"，且构建 / typecheck / vitest 全绿，只有实跑才看得见。
 *
 * 故这里不改 watch 本身，只把它挪到正确的位置；若将来还要在两者之间插入
 * 别的语句，请保持 `computed` 在前、`watch` 在后。
 */
const activeOutlineIndex = computed<number>(() => {
  // 非大纲标签：不高亮、不二分、也不触发 auto-reveal（与 `outline` 的门控同源）。
  if (tab.value !== 'outline') return -1
  const line = props.activeLine
  if (!line || line <= 0) return -1

  /*
   * 【M3 第 4 批 · 性能 · 第二轮】**二分查找**取代线性扫描。
   *
   * 原实现从 0 扫到第一个 `line > 目标` 的位置，即 O(k)（k = 命中位置）。
   * 长文标题可达数百个，而这个 computed 在滚动时**每帧都可能重算** ——
   * 线性扫描在最坏情况下就是"每帧几百次比较"。
   *
   * 大纲是按行号**升序**生成的（buildOutline 逐行扫描），天然有序，
   * 故可直接二分：找**最后一个 `line <= 目标`** 的下标，O(log n)。
   * 这正是不额外建索引的理由 —— 有序性是大纲结构的固有属性。
   */
  const items = outline.value
  let lo = 0
  let hi = items.length - 1
  let ans = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (items[mid].line <= line) {
      ans = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  return ans
})

/*
 * auto-reveal 的挂载（说明与顺序理由见上方 `activeOutlineIndex` 前的注释）。
 *
 * `flush: 'post'` —— 等 DOM 更新完再量。大纲条目数会随正文变化，
 * 索引只有在列表重渲染之后才对得上。
 */
watch(activeOutlineIndex, (i) => {
  if (i >= 0) revealActive(i)
}, { flush: 'post' })

// ── 出链 / 反链：切到该标签时才取数（首屏不为两个面板各发一次请求）──────

const outgoing = ref<OutgoingLink[]>([])
const backlinks = ref<BacklinkRef[]>([])
/** 第六十三轮：未链接提及（反链面板的 Unlinked mentions 区，对标 Obsidian）。 */
const unlinked = ref<MentionRef[]>([])
const loading = ref(false)
const loaded = ref<Record<string, boolean>>({})

async function loadLinks(kind: 'outgoing' | 'backlinks'): Promise<void> {
  if (loaded.value[kind]) return
  loading.value = true
  try {
    if (kind === 'outgoing') {
      const r = await api.get<OutgoingLink[]>(`/api/notes/${props.uid}/outgoing-links`)
      outgoing.value = r ?? []
    } else {
      const r = await api.get<BacklinkRef[]>(`/api/notes/${props.uid}/backlinks`)
      backlinks.value = r ?? []
      /*
       * 【第六十三轮】未链接提及与反链同属"谁在提到本篇"，一起取。
       * 它是**增强区**：端点失败不应把已取到的反链一起带没，故单独 try/catch。
       */
      try {
        const mn = await api.get<MentionsResult>(`/api/notes/${props.uid}/mentions`)
        unlinked.value = mn?.incoming ?? []
      } catch {
        unlinked.value = []
      }
    }
    loaded.value[kind] = true
  } catch (e) {
    emit('error', e instanceof Error ? e.message : '加载失败')
  } finally {
    loading.value = false
  }
}

watch(
  () => props.uid,
  () => {
    // 换笔记：缓存作废，否则会拿上一篇的链接关系渲染。
    loaded.value = {}
    outgoing.value = []
    backlinks.value = []
    unlinked.value = []
    mmApproved.value = false
    destroyMindmap()
  },
)

function onTab(k: Tab): void {
  tab.value = k
  /*
   * 【第六十三轮】离开思维导图就销毁实例。
   *
   * 导图容器在模板里是 `v-else` 的最后一条分支 —— 切走的时候**整个 div 会被
   * 卸载**，再切回来则是一个全新的空 div。而 `renderMindmap()` 开头有
   * `if (mm) return`（本意是"同一次打开别重复建图"），于是第二次进来直接
   * 早退，用户看到一栏空白。要么别卸容器，要么卸了就一起销毁实例 ——
   * 后者更省内存，导图是懒加载的重资产。
   */
  if (k !== 'mindmap') destroyMindmap()
  if (k === 'outgoing' || k === 'backlinks') void loadLinks(k)
  if (k === 'mindmap') void renderMindmap()
}

// ── 思维导图 ──────────────────────────────────────────────────────────

/**
 * 5.6 / 9.5 的同一阈值：正文 **> 50 KB** 时二次确认。
 *
 * 方案书明文"**按字节判而非按行判**，因为超长单行同样拖慢渲染"——
 * `content.length` 是 UTF-16 code unit 数，中文一个字算 1，会低估到 1/3；
 * 必须走 TextEncoder 拿真实字节数。
 */
const MINDMAP_CONFIRM_BYTES = 50 * 1024

const mmHost = ref<HTMLDivElement | null>(null)
let mm: { destroy: () => void } | null = null
/** 正文变化后重画导图的防抖句柄（见文件末尾的 content watch）。 */
let mmTimer: ReturnType<typeof setTimeout> | null = null
const mmPending = ref(false)
const mmBusy = ref(false)
/** 5.6 / 9.5：> 50 KB 的二次确认载荷（走 4.12 的全局确认对话框）。 */
const mmConfirm = ref<{ title: string; detail: string; confirmText: string } | null>(null)
/**
 * 本篇是否已被用户批准"大正文也渲染"。
 * 批准一次即可：否则每次输入触发重画都要再弹一次确认，等于把导图变成不可用。
 */
const mmApproved = ref(false)

function onMindmapConfirmed(): void {
  mmConfirm.value = null
  mmPending.value = false
  mmApproved.value = true
  void doRenderMindmap()
}

function onMindmapCancelled(): void {
  mmConfirm.value = null
  mmPending.value = false
}

const contentBytes = computed(() => {
  try {
    return new TextEncoder().encode(props.content).length
  } catch {
    // TextEncoder 在极老环境缺失：退回按 code unit 估（偏保守，因为中文 1 字 3 字节）。
    return props.content.length * 3
  }
})

function destroyMindmap(): void {
  if (mmTimer !== null) {
    clearTimeout(mmTimer)
    mmTimer = null
  }
  try {
    mm?.destroy()
  } catch {
    /* markmap 在未完成渲染时 destroy 可能抛，忽略即可 */
  }
  mm = null
  if (mmHost.value) mmHost.value.innerHTML = ''
}

async function renderMindmap(): Promise<void> {
  if (mm) return
  /*
   * 【第六十三轮】先等这一帧的 patch。
   *
   * 宿主 div 是 `v-else` 分支，切到该标签时它**这一帧才被创建**；`onTab()` 里
   * 同步调进来的话 `mmHost` 仍是 null，`doRenderMindmap()` 会静默早退 ⇒
   * 第一次点"思维导图"永远是空白。`nextTick` 之后才是真实存在的元素。
   */
  await nextTick()
  if (!mmHost.value) return
  if (!mmApproved.value && contentBytes.value > MINDMAP_CONFIRM_BYTES && !mmPending.value) {
    // 二次确认：不确认就直接渲染会把主线程钉住数秒，用户只能强制刷新。
    //
    // 【第十轮】改用 4.12 的**全局**确认对话框，不再用 `window.confirm`：
    // 4.12 把确认对话框列为"全局唯一、任何页面不得自造"的反馈组件。原生
    // confirm 的按钮文案、默认焦点、配色全都不可控，且阻塞主线程（正在跑的
    // 防抖保存会被一起冻住）。
    mmPending.value = true
    mmConfirm.value = {
      title: '正文较大，渲染可能较卡',
      detail: `正文 ${(contentBytes.value / 1024).toFixed(0)} KB，思维导图渲染可能持续数秒。是否继续？`,
      confirmText: '继续渲染',
    }
    return
  }
  void doRenderMindmap()
}

/** 确认后的实际渲染（从同步流程拆出来，因为对话框是异步的）。 */
async function doRenderMindmap(): Promise<void> {
  if (!mmHost.value || mmBusy.value) return
  mmBusy.value = true
  try {
    const [lib, view] = await loadMarkmap()
    const { root } = new lib.Transformer().transform(props.content)
    destroyMindmap()
    /*
     * 【第六十三轮·修】必须传真正的 `<svg>`，不能传 div。
     *
     * 上一版凭一句"实测 div 容器渲染正常"做了 `as unknown as SVGElement` 断言。
     * 实测下来 markmap 的做法是 `this.svg = select(容器); this.g = this.svg.append('g')`
     * —— 传 div 时那个 `<g>` 被直接挂在 div 下，而 `<g>` 在 SVG 之外**不渲染**。
     * 表现是：DOM 里 `<g class="markmap-inner">` 与 `.markmap-node` 都在、断言全过，
     * 屏幕上却一片空白（用户看到的就是"思维导图打不开"）。
     *
     * 现在自己建 `<svg>` 挂进高度受限的 div：容器负责尺寸（`min(320px, 50dvh)`），
     * svg 只负责承接图形（100% 铺满，见 `.ip-mm-host :deep(svg)`），两个诉求各自成立。
     */
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.setAttribute('width', '100%')
    svg.setAttribute('height', '100%')
    mmHost.value.appendChild(svg)
    mm = view.Markmap.create(svg, undefined, root)
  } catch (e) {
    emit('error', e instanceof Error ? e.message : '导图渲染失败')
  } finally {
    mmBusy.value = false
  }
}

/*
 * 【第六十三轮】正文变了要重画。
 *
 * `mm` 一旦存在，`renderMindmap()` 就早退（"同一次打开别重复建图"）。但面板
 * 是常驻的：用户在左侧编辑时正文一直在变，导图却停在打开那一刻。Obsidian 的
 * 大纲 / 反链 / 局部图谱都是随输入刷新的，导图同理。
 *
 * 400 ms 防抖：markmap 每次都是全量重建，逐字重画会把主线程打满。
 * 只在"导图已经渲染过"时重画（`mm` 非空），没打开过的标签页零成本。
 */
watch(
  () => props.content,
  () => {
    if (tab.value !== 'mindmap' || !mm) return
    if (mmTimer !== null) clearTimeout(mmTimer)
    mmTimer = setTimeout(() => {
      mmTimer = null
      destroyMindmap()
      void renderMindmap()
    }, 400)
  },
)

onBeforeUnmount(destroyMindmap)
</script>

<template>
  <div class="ip">
    <ConfirmDialog
      :payload="mmConfirm"
      @confirm="onMindmapConfirmed"
      @close="onMindmapCancelled"
    />
    <h2 class="ip-title">信息</h2>

    <div class="ip-tabs" role="tablist" aria-label="信息面板">
      <button
        v-for="t in TABS"
        :key="t.key"
        type="button"
        class="ip-tab"
        :class="{ 'ip-tab-on': tab === t.key }"
        role="tab"
        :aria-selected="tab === t.key"
        @click="onTab(t.key)"
      >
        {{ t.text }}
      </button>
    </div>

    <div ref="bodyEl" class="ip-body">
      <!-- 大纲 -->
      <ul v-if="tab === 'outline'" ref="olList" class="ip-list">
        <li v-for="(o, i) in outline" :key="`${o.line}-${o.text}`" class="ip-item">
          <button
            type="button"
            class="ip-ol"
            :class="{ 'is-active': i === activeOutlineIndex }"
            :style="{ paddingLeft: `${(o.level - 1) * 12 + 8}px` }"
            :data-line="o.line"
            :data-occ="outlineOccurrences[i]"
            :aria-current="i === activeOutlineIndex ? 'true' : undefined"
            @click="emit('goto-line', o.line, o.text, o.level, outlineOccurrences[i])"
          >
            <span class="ip-tx">{{ o.text || '（无标题文本）' }}</span>
          </button>
        </li>
        <li v-if="outline.length === 0" class="ip-empty">这篇笔记还没有标题</li>
      </ul>

      <!-- 出链 -->
      <ul v-else-if="tab === 'outgoing'" class="ip-list">
        <li v-for="(l, i) in outgoing" :key="`${l.uid || 'dangling'}:${l.line}:${i}`" class="ip-item">
          <!--
            第六十三轮：悬空链接**不可点**。它指向的 uid 在服务端尚不存在，点开只会
            落到 404 / 空笔记；行业口径（Obsidian）是"点击创建"，但本项目创建流程
            不接受指定 uid，贸然跳转等于一条坏链。故禁用 + 文字说明，与可跳转的
            已解析链接在视觉上明确区分。后端已按目标去重并保留 uid（见 linkService）。
          -->
          <button
            type="button"
            class="ip-link"
            :class="{ 'is-dangling': l.isDangling }"
            :disabled="l.isDangling"
            :title="l.isDangling ? '这篇笔记尚未创建' : `打开《${l.title}》`"
            @click="emit('open-note', l.uid)"
          >
            <span class="ip-tx">{{ l.title }}</span>
            <span v-if="l.isDangling" class="ip-badge">未创建</span>
            <span v-else class="ip-line">第 {{ l.line }} 行</span>
          </button>
        </li>
        <li v-if="!loading && outgoing.length === 0" class="ip-empty">还没有指向其它笔记的链接</li>
        <li v-if="loading" class="ip-empty">加载中…</li>
      </ul>

      <!-- 反向链接（含上下文行 ±1 行） -->
      <ul v-else-if="tab === 'backlinks'" class="ip-list">
        <li v-for="b in backlinks" :key="b.uid" class="ip-blk">
          <button type="button" class="ip-link" @click="emit('open-note', b.uid)">
            <span class="ip-tx">{{ b.title }}</span>
          </button>
          <p v-for="c in b.contexts" :key="c.line" class="ip-ctx">
            <!-- 5.6 跳转协议：带 line 打开来源笔记并定位到命中行 -->
            <button type="button" class="ip-ctx-btn" @click="emit('open-note', b.uid, c.line)">
              第 {{ c.line }} 行
            </button>
            <span class="ip-snip">{{ c.snippet }}</span>
          </p>
        </li>
        <li v-if="!loading && backlinks.length === 0 && unlinked.length === 0" class="ip-empty">还没有笔记链接到本篇</li>
        <li v-if="loading" class="ip-empty">加载中…</li>

        <!--
          第六十三轮：**未链接的提及**（对标 Obsidian Backlinks 面板的
          "Unlinked mentions" 区）。正文里出现了本篇标题/别名，但没写成
          [[...]] 或 Markdown 链接。它与上面的"已链接"是两类关系，分开展示
          才不会把"提到过"误读成"链接了"（5.5.1 分表的初衷）。
          sourceLine 是**来源笔记**里的行号，带 line 跳转与反链上下文同协议。
        -->
        <li v-if="!loading && unlinked.length > 0" class="ip-blk ip-unlinked">
          <p class="ip-subhead">未链接的提及</p>
          <p class="ip-subhint">提到了本篇的标题或别名，但尚未写成链接</p>
          <div v-for="(m, i) in unlinked" :key="`${m.uid}:${m.sourceLine}:${i}`" class="ip-mention">
            <button type="button" class="ip-link" @click="emit('open-note', m.uid, m.sourceLine)">
              <span class="ip-tx">{{ m.title }}</span>
              <span class="ip-line">第 {{ m.sourceLine }} 行</span>
            </button>
            <span class="ip-snip">「{{ m.matchedText }}」</span>
          </div>
        </li>
      </ul>

      <!-- 思维导图 -->
      <div v-else class="ip-mm">
        <div ref="mmHost" class="ip-mm-host" />
        <p v-if="mmBusy" class="ip-empty">渲染中…</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ip {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.ip-title {
  margin: 0;
  padding: var(--sp-4) var(--sp-4) var(--sp-2);
  font-size: var(--fs-18);
  line-height: var(--lh-heading);
}
.ip-tabs {
  display: flex;
  gap: var(--sp-1);
  padding: 0 var(--sp-4) var(--sp-2);
  border-bottom: 1px solid var(--c-border);
}
.ip-tab {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: transparent;
  border: none;
  border-bottom: 2px solid transparent;
  border-radius: 0;
}
.ip-tab-on {
  color: var(--c-text);
  border-bottom-color: var(--c-accent);
}
.ip-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: var(--sp-2) var(--sp-4) var(--sp-4);
}
.ip-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
/*
 * 【第十三轮】条目间距收紧到行业标准。
 *
 * 旧值：`.ip-item { padding: 4px 0 }` **叠加** `.ip-ol { padding: 4px }`
 * —— 两层 padding 相乘，单条目实际上下各留 8px，行高约 38px。行业口径
 * （VS Code 大纲 22px、Obsidian outline 26px、Notion 目录 28px、Typora 目录 28px）
 * 都在 **26–30px** 一档，38px 明显松散，一屏能看到的条目数少三成。
 *
 * 新值：外层**归零**（条目之间不留额外间距，大纲是连续列表）、内层 `4px 8px`
 * —— 行高 = 内容行高 20 + 上下 4×2 = **28px**，正落在行业区间内。
 * 左右 8px：与层级缩进的基数一致，H1 也能有一个可点击的左内边距。
 */
.ip-item,
.ip-blk {
  padding: 0;
}
.ip-ol,
.ip-link {
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
  width: 100%;
  text-align: left;
  font-size: var(--fs-14);
  line-height: 20px;
  background: transparent;
  border: none;
  padding: 4px 8px;
  border-radius: var(--radius-sm);
  /*
   * 只过渡 `color`：纯绘制属性，不触发重排。高亮是滚动中的高频事件，
   * 任何布局属性（width / padding / margin / font）都会把它变成逐帧重排。
   */
  transition: color 120ms ease;
}
/*
 * 【第十八轮 · 用户定稿 · 再修订】大纲条目默认**次级导航灰** `--c-outline`，
 * 激活项取**链接蓝** `--c-outline-active`（不再是 `--c-accent`）。
 *
 * 第十七轮把激活/空闲的明度差拉到 5.0:1 后，用户复测仍"辨识度不够"——墨黑 vs
 * 中灰只差一个明度轴。目录是**导航信号**，"哪一项是当前项"要在扫视半秒内命中，
 * 行业主流（GitHub / VitePress / MDN 的 outline 与侧边导航）一律给激活项上
 * **链接蓝**：色相差是比明度差更快的识别通道。这是 4.6"彩色配额 = 一处
 * （danger）"纪律的定向放宽 —— 激活蓝与 danger 的暗朱红同属**功能色**
 * （表达状态而非装饰），且都只出现在小面积文字上。
 *
 * 为什么非激活不能停在 `--c-muted`：`--c-muted` 是给"正文旁的次要说明文字"调的
 * （4.9:1 / 6.2:1 都过 AA），但它相对正文色的明度差只有 3.4:1（浅）/ 2.1:1
 * （深）—— 与激活项放在一起时用户实测"几乎区分不出来，可辨度很差"
 * （第十七轮原话）。故用专用令牌 `--c-outline`（tokens.css，与主题三态同步
 * 维护）；激活/空闲两色对面板底色均 ≥ 4.5:1，几何实测判据在 acc-ui11。
 */
.ip-ol {
  color: var(--c-outline);
}
/* 出链 / 反链两个页签没有"当前项"概念，保持正文色。 */
.ip-link {
  color: var(--c-text);
}
/*
 * 大纲条目是**列表行**，不是卡片 —— 行高亮按行业惯例（VS Code 大纲 / Obsidian
 * outline）就是直角，圆角会把 hover 底色切成一颗颗药丸。
 */
.ip-ol {
  border-radius: 0;
}
/*
 * 5.6：当前所在章节高亮（由正文滚动位置驱动）。
 *
 * 【第十七轮定稿、第十八轮再修订】**只要前景色一样**：激活项取**链接蓝**
 * `--c-outline-active`，非激活项取次级导航灰 `--c-outline`（见上方 `.ip-ol`
 * 处的说明）—— 色相差 + 明度差双通道，两色对面板底色均 ≥ 4.5:1。
 *
 * 去掉的几样，各有明确代价（都不是"更好看"能换回来的）：
 *   · `transform: translateX(3px)`（位移）—— 用户实测"往右移位会误以为
 *     层级问题"：大纲靠缩进表达 H1/H2/H3，激活项整体右移与"降了一级"
 *     在视觉上无法区分。**取消**。
 *   · `background` —— 整行重绘；高亮是滚动中的高频事件，底色意味着每换
 *     一次章节重画一整行像素，而前景色只重画字形。
 *   · `box-shadow: inset 2px 0 0`（左边框）—— 同一量级的重绘，且圆角跟着
 *     `border-radius` 走，视觉上是一颗圆头短棒（用户实测"圆角太大"）。
 *   · `font-weight: 600` —— 字重改变文字宽度 ⇒ 改变 flex 行内每个子项的
 *     尺寸 ⇒ **每次章节切换重排一整条**，是几项里最贵的一条。
 */
.ip-ol.is-active {
  color: var(--c-outline-active);
}

.ip-ol:hover,
.ip-link:hover {
  background: var(--c-bg);
}
/* 悬空出链是"禁用控件"而不是"可点条目"：不给 hover 反馈，避免误以为能跳。 */
.ip-link:disabled,
.ip-link:disabled:hover {
  background: transparent;
  cursor: default;
}
.ip-tx {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ip-line,
.ip-badge {
  flex: 0 0 auto;
  margin-left: auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ip-badge {
  color: var(--c-warning);
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-lg);
  padding: 0 var(--sp-1);
}
.ip-ctx {
  margin: var(--sp-1) 0 0;
  padding-left: var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  display: flex;
  gap: var(--sp-2);
  align-items: baseline;
}
.ip-ctx-btn {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-accent);
  background: transparent;
  border: none;
  padding: 0;
}
.ip-snip {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 未链接提及：与"已链接"区之间一条分隔，标题用小字加粗，避免抢主区注意力。 */
.ip-unlinked {
  margin-top: var(--sp-2);
  padding-top: var(--sp-2);
  border-top: 1px solid var(--c-border);
}
.ip-subhead {
  margin: 0 0 var(--sp-1);
  font-size: var(--fs-12);
  font-weight: 600;
  color: var(--c-text);
}
.ip-subhint {
  margin: 0 0 var(--sp-1);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ip-mention {
  padding-left: var(--sp-2);
}
.ip-mention .ip-snip {
  display: block;
  padding: 0 8px var(--sp-1);
}
.ip-mm {
  height: 100%;
}
.ip-mm-host {
  width: 100%;
  /*
   * 【M3 第 4 批 · 响应式 · 第四轮】补**高度上限**。
   *
   * 移动端面板是底部抽屉（`max-height: 72dvh`）。小屏手机（如 568px 高的 SE）
   * 上 72dvh ≈ 409px，扣掉抽屉头与标签条约 76px，只剩约 330px —— 而导图固定
   * 占 320px，加上它上方的段落几乎必然溢出，且溢出部分在 `overflow:hidden`
   * 的抽屉里**看不到也滚不到**（导图是唯一的 children，不进滚动流）。
   * 用 `min(320px, 50dvh)`：大屏维持 320px 的既定观感，小屏自动让位。
   */
  height: min(320px, 50dvh);
  /*
   * 【第六十三轮】导图文字取主题色。
   *
   * markmap 自己的样式表里文字一律用 `currentColor`（`fill: currentColor` /
   * 继承 color），而它 `<style>` 里给的是**页面级默认色**。深色主题下若容器
   * 不显式给色，节点文字会取到浏览器默认的近黑色 ⇒ 深色面板上几乎看不见。
   * 这里锚到主题变量，两种主题都不用各写一套覆盖。
   */
  color: var(--c-text);
}
.ip-mm-host :deep(svg) {
  width: 100%;
  height: 100%;
}
/*
 * 【第六十三轮】导图文字取主题色。
 *
 * markmap 把自己的样式表（`--markmap-text-color: #333` 等）注入到容器里，
 * 节点文字实际渲染在 `<foreignObject class="markmap-foreign">` 的 `<div>` 中，
 * 拿到的是那个写死的 #333。浅色主题看着正常，深色主题上是深灰压深底 ——
 * 整张图"渲染成功但几乎看不见"（实测 color: rgb(51,51,51) / 背景 #0d1117）。
 *
 * 两条一起给：变量（markmap 内部某些规则读它）+ 元素本身（HTML 内容是继承色）。
 */
.ip-mm-host {
  --markmap-text-color: var(--c-text);
}
.ip-mm-host :deep(.markmap-foreign),
.ip-mm-host :deep(.markmap-foreign *) {
  color: var(--c-text);
}
.ip-mm-host :deep(text) {
  fill: var(--c-text);
}
.ip-empty {
  padding: var(--sp-2) 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
</style>
