<script setup lang="ts">
// 5.5.4 关系图谱（M3.7 第 5 批）。
//
// 口径（5.5.4 + 4.10）：
//  ① **中心化子图 + 硬上限**：`GET /api/graph?center=&depth=2&limit=500`，
//     节点 ≤ 500 / 边 ≤ 2000，超出服务端置 `truncated`，UI 顶部提示
//     "图谱过大，已截断"；
//  ② **空状态**：笔记数 < 2 → "建立笔记间的链接后即可查看图谱"（4.10 表格）；
//  ③ **节点 > 300 关闭力导向动画**（5.5.4 原文：改为预设布局，避免渲染卡死）；
//  ④ **点击节点 → 打开笔记**（4.10：图谱只读跳转，不在图谱内编辑）；
//  ⑤ **cytoscape 懒加载**（5.5.4 原文 + 2.3 的懒加载分组）：动态 import，
//     不进首屏主包；图数据本身 O(子图规模)，服务端已做 BFS 截断。
//
// 【第 58 轮】补两个范围（4.10 的"已实现但无处可点"）：
//   · 「全图」= `?mode=all&limit=500`；
//   · 「当前笔记」= `?center=<uid>&depth=2&limit=500`，中心由 `/graph?focus=<uid>` 带入。
//
// 默认进全图，而不是"以最近更新的那篇为中心" —— 后者是上一版的隐式行为，用户
// 打开图谱页看到的是一张**不知道以什么为中心**的子图，库里有链接却常常是空态。
// 行业口径（Obsidian / Logseq / Roam）也是"打开图谱 = 全局图谱，局部图谱从笔记里进"。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import type { GraphResult } from '@shared/types'
import { loadCytoscape } from '../markdown/lazy'
import { pushToast } from '../ui/toast'
import { resolvedTheme } from '../theme'

/**
 * cytoscape 的元素定义（**结构性类型，不从 cytoscape 导入**）。
 *
 * 2.3 的分片契约要求 cytoscape 只能经 `lazy.ts` 的**动态** import() 引入，
 * 首屏闸门（`scripts/spikes/vite-build.mjs`）在源码级断言"任何静态 import
 * 语句都不存在"。`import type` 虽会被编译期擦除、不进产物，但它过不了那条
 * 契约判定 —— 而为一个 ElementDefinition 类型名去改闸门的判据是本末倒置：
 * 这里要的只是 `{ data: {...} }` 的形状。
 *
 * 【注意】闸门那条判据是**纯文本**正则，注释里写完整的静态引入写法同样会被
 * 命中（第二十一轮实测踩到）。故本注释避免出现该字面量。
 */
interface CyElement {
  data: {
    id: string
    label?: string
    source?: string
    target?: string
    archived?: boolean
    /** 连边数：节点大小按它映射（对标 Obsidian 的 node size 口径）。 */
    degree?: number
  }
}

const router = useRouter()
const route = useRoute()

/**
 * 中心笔记（从笔记页的「在关系图谱中查看」带进来）。
 *
 * 只在进入时读一次 URL，之后由本地状态持有：图谱页是个临时视图，**模式切换不该
 * 变成 URL 往返** —— 若切到全图就把 query 删掉，用户再切回"当前笔记"时中心就丢了，
 * 只能靠浏览器后退，体验上等于单程票。
 */
const centerUid = typeof route.query.focus === 'string' ? route.query.focus : ''

/** 图谱范围：全图 / 以某篇笔记为中心。 */
const mode = ref<'all' | 'focus'>(centerUid ? 'focus' : 'all')

const loading = ref(true)
const errorText = ref('')
const result = ref<GraphResult | null>(null)
/** 容器就绪后才能构造 cytoscape 实例（动态 import 期间 DOM 已就绪）。 */
const host = ref<HTMLDivElement | null>(null)
/** 视图根（`.graph`）：宽度变化由侧栏折叠驱动，只有 ResizeObserver 看得到。 */
const root = ref<HTMLElement | null>(null)

type CyInstance = {
  destroy(): void
  on(events: string, selector: string, handler: (evt: { target: { id(): string } }) => void): void
  one(events: string, handler: () => void): void
  resize(): void
  /** 按当前容器重新取景（`padding` 为四周留白）。 */
  fit(elements?: unknown, padding?: number): void
  /** 整体替换样式表（主题切换时用，不销毁实例、不重置缩放与节点位置）。 */
  style(s: unknown): void
}
let cy: CyInstance | null = null
/**
 * 用户是否自己拖过 / 缩放过。
 *
 * 只有"没动过"时容器变化才重新取景 —— 用户特意放大看某一片，被一次侧栏
 * 折叠按住 fit 复位，是比"缩在角落"更烦人的事（Obsidian 同样保留用户视口）。
 */
let userMovedView = false

/**
 * 读主题令牌的**计算值**。
 *
 * 【第二十二轮审查修正 · 4.6】cytoscape 把图元画在 `<canvas>` 上，**不解析
 * CSS 变量**。原实现里 `color: 'var(--c-text)'` / `'line-color': 'var(--c-border)'`
 * / `'background-color': 'var(--c-muted)'` 全都被当作非法颜色值丢掉，退回
 * cytoscape 的默认色（黑），深色主题下节点标签直接在深底上消失、连边是黑线。
 *
 * 唯一正确的取值路径是 `getComputedStyle(document.documentElement)` —— 拿到的
 * 是**当前主题解析后**的具体色值，六套主题各自生效。
 *
 * 同时把写死的 `#0b6bcb` 换成 `--c-accent`：那个字面量只是 paper 主题的强调色，
 * 在 graphite / sand / 三套深色下都与界面主色不符（sand 的强调色是砖红）。
 */
function token(name: string, fallback: string): string {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  return v || fallback
}

/**
 * 图谱样式表。
 *
 * 抽成函数而不是常量：主题切换时要用**新**令牌重建一份交给 `cy.style()`。
 */
function graphStyle(): unknown[] {
  return [
    {
      selector: 'node',
      style: {
        label: 'data(label)',
        'text-valign': 'bottom',
        'text-margin-y': 4,
        'font-size': 10,
        /*
         * 【第六十三轮】节点大小与连边数挂钩（对标 Obsidian Graph view 官方
         * 说明："Node size correlates with the number of incoming links"）。
         * 后端 GraphNode.degree 已算好，这里用 cytoscape 的 mapData 映射：
         * 孤立节点 18px、8 条及以上 42px（封顶，避免中心节点大到盖住邻居）。
         * 原来一律 24px，库一大就分不出"枢纽"与"孤儿"，而发现这两类节点正是
         * 图谱的核心用途（4.10）。
         */
        width: 'mapData(degree, 0, 8, 18, 42)',
        height: 'mapData(degree, 0, 8, 18, 42)',
        'background-color': token('--c-accent', '#0b6bcb'),
        color: token('--c-text', '#1f2328'),
        'text-outline-color': token('--c-surface', '#ffffff'),
        'text-outline-width': 2,
      },
    },
    {
      selector: 'node[archived = "true"]',
      style: { 'background-color': token('--c-muted', '#656d76'), opacity: 0.6 },
    },
    {
      selector: 'edge',
      style: {
        width: 1,
        'line-color': token('--c-border', '#d0d7de'),
        'curve-style': 'bezier',
        'target-arrow-shape': 'triangle',
        'arrow-scale': 0.6,
      },
    },
  ]
}

/** 当前范围对应的请求 URL。两种模式都受 `limit=500` 的硬上限约束（5.5.4）。 */
function graphUrl(): string {
  if (mode.value === 'focus' && centerUid) {
    return `/api/graph?center=${encodeURIComponent(centerUid)}&depth=2&limit=500`
  }
  return '/api/graph?mode=all&limit=500'
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    result.value = await api.get<GraphResult>(graphUrl())
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

/**
 * 切换范围并重绘。
 *
 * 必须重新 `render()` 而不是只换数据：`result` 变了但 cytoscape 实例里装的还是旧
 * 元素集 —— 它是命令式画在 canvas 上的，不跟随响应式。`render()` 内部会
 * `cy?.destroy()` 后重建，所以这里不用担心残留。
 */
async function setMode(m: 'all' | 'focus'): Promise<void> {
  if (m === mode.value) return
  if (m === 'focus' && !centerUid) return
  mode.value = m
  await load()
  await nextTick()
  // 空态时 host 处于 `v-show` 隐藏（零宽），cytoscape 在零宽容器上会算出错误布局，
  // 所以只在"确实有图可画"时才重建实例。
  if ((result.value?.nodes.length ?? 0) >= 2) {
    requestAnimationFrame(() => {
      void render()
    })
  }
}

/**
 * 布局选择（5.5.4 原文）：节点 > 300 时关闭力导向动画。
 *
 * `preset` 需要每个节点带 position —— 我们没有坐标，故用 `grid`（确定性
 * 网格布局、零动画、零迭代）作为"预设布局"的落地形态；≤ 300 节点用 `cose`
 * 力导向。
 *
 * 【第六十三轮】补两条真实约束：
 *
 *  ① **`nodeDimensionsIncludeLabels`**：cytoscape 默认只按**节点圆点**的直径
 *     算间距，完全不看标签宽度 —— 笔记标题动辄十几个汉字，于是圆点排得整齐、
 *     标签糊成一团（实测一屏 20 个节点，标签两两叠在一起，一个标题都读不完整）。
 *     打开它之后布局按"圆点 + 标签"的外接盒排布，这才是图谱能读的前提。
 *
 *  ② **无边时用 `grid`**：纯 `cose` 在零连边的图上没有斥力可算（力来自边），
 *     结果是把所有节点挤成一条窄带。孤立节点占多数恰恰是个人笔记库的常态
 *     （新库、或用文件夹分类而很少写 `[[链接]]`），必须能看清每一篇。
 */
function layoutOptions(nodeCount: number, edgeCount: number): unknown {
  const useGrid = nodeCount > 300 || edgeCount === 0
  if (useGrid) {
    return {
      name: 'grid',
      // 按"标签也算进占位"排格，避免标题互相压字
      nodeDimensionsIncludeLabels: true,
      avoidOverlap: true,
      condense: false,
      spacingFactor: 1.15,
      animate: false,
    }
  }
  return {
    name: 'cose',
    nodeDimensionsIncludeLabels: true,
    // 边的理想长度：太短则标签叠、太长则图形松散到看不出聚类
    idealEdgeLength: 96,
    nodeOverlap: 24,
    avoidOverlap: true,
    animate: false,
  }
}

async function render(): Promise<void> {
  const el = host.value
  const g = result.value
  if (!el || !g) return
  // 换了一张图（全图 ↔ 当前笔记）：视口是新的，重新取景。
  userMovedView = false
  try {
    const cytoscape = await loadCytoscape()
    const elements: CyElement[] = []
    for (const n of g.nodes) {
      elements.push({
        data: { id: n.uid, label: n.title || '（无标题）', archived: n.isArchived, degree: n.degree },
      })
    }
    for (const e of g.edges) {
      elements.push({ data: { id: `${e.source}->${e.target}`, source: e.source, target: e.target } })
    }
    cy?.destroy()
    cy = cytoscape.default({
      container: el,
      elements,
      layout: layoutOptions(g.nodes.length, g.edges.length) as never,
      // `as never`：cytoscape 的 StylesheetJson 类型要求从它的包里导入类型名，
      // 而 2.3 的分片契约禁止本文件出现指向该包的 import（含 `import type`，
      // 首屏闸门按纯文本判定）。样式表的**形状**由 graphStyle() 保证。
      style: graphStyle() as never,
      // 4.10：图谱只读，禁止平移之外的编辑交互（cytoscape 默认没有编辑，
      // 这里只关掉双击缩放，避免与"双击节点打开"的预期冲突）。
      minZoom: 0.2,
      maxZoom: 3,
    }) as unknown as CyInstance
    // 点击节点 → 打开笔记（4.10 只读跳转）。
    cy.on('tap', 'node', (evt) => {
      const uid = evt.target.id()
      if (uid) void router.push({ path: `/note/${uid}` })
    })
    /*
     * 【第六十三轮·修】布局结束后按**实际**容器取景。
     *
     * 症状：打开图谱，所有节点缩在左上角一小块里，右边大片空白。
     *
     * 原因是时序：`render()` 之前只等了一帧，但路由切换后容器宽度要等
     * `--rail-shift` 与三栏布局落定才稳定 —— cytoscape 拿到的是那个**过渡中的
     * 小尺寸**，cose 按它把节点铺开；之后容器变宽只走 `cy.resize()`，而 resize
     * 改的是画布，**不改节点坐标**，于是图留在原来的小坐标区里。
     *
     * `layoutstop` 是布局真正结束的时刻（cose 是异步迭代收敛的，创建后立刻
     * fit 会取到还没铺开的空包围盒），此时 fit 才能算出正确的包围盒。
     */
    cy.one('layoutstop', () => {
      cy?.fit(undefined, 48)
    })
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '图谱渲染失败', 'error')
  }
}

let resizeRaf = 0
let sizeObserver: ResizeObserver | null = null
function onResize(): void {
  if (resizeRaf !== 0) return
  resizeRaf = requestAnimationFrame(() => {
    resizeRaf = 0
    if (!cy) return
    cy.resize()
    // 容器变宽/变窄后若还停在旧视口，图会贴在一角或跑出边界；
    // 用户自己调过视口就尊重他的选择（见 `userMovedView` 的说明）。
    if (!userMovedView) cy.fit(undefined, 48)
  })
}

onMounted(() => {
  window.addEventListener('resize', onResize)
  /*
   * 用户自己动过视口就标记下来（滚轮缩放 / 按住拖动）。
   * 只认 pointer/wheel，不认 cytoscape 的 zoom 事件 —— 我们自己的 `fit()`
   * 也会触发 zoom，用它判定会把"程序取景"误记成"用户意图"。
   */
  const markMoved = (): void => {
    userMovedView = true
  }
  host.value?.addEventListener('pointerdown', markMoved, { passive: true })
  host.value?.addEventListener('wheel', markMoved, { passive: true })
  /*
   * 【第二十五轮】补 ResizeObserver：视图根宽度是 `calc(100% - rail-shift)`
   * （AppShell 的固定画布补偿），侧栏折叠 / 展开时**视口宽度不变**、
   * window resize 不触发，但容器宽度变了 —— canvas 不跟着变，图谱会留在
   * 旧宽度里（右侧一条空白或画到看不见的溢出区）。
   *
   * 观察根而不是内层 host：根是宽度变化的源头，host 跟随变化；根上还挂着
   * banner / 空态等兄弟节点，观察它语义更准。RO 对 display:none 不触发，
   * 而 cy 未构造时 onResize 是空转，均安全。
   */
  if (root.value && typeof ResizeObserver !== 'undefined') {
    sizeObserver = new ResizeObserver(onResize)
    sizeObserver.observe(root.value)
  }
  void load().then(() => {
    // 数据到位后等一帧，确保容器已有布局尺寸（cytoscape 对零宽容器会画错）。
    requestAnimationFrame(() => {
      void render()
    })
  })
})

/**
 * 4.6 / 4.6.1：主题切换后重取令牌重绘。
 *
 * 为什么不是 `cy.style(graphStyle())` 之外的更轻做法：canvas 上的颜色是**画上去
 * 的像素**，CSS 变了它不会自己变。只换样式表就够（不 destroy / 不重排布局），
 * 用户的缩放与节点位置都保持原样。
 *
 * `resolvedTheme` 而不是 `theme`：`system` 不是主题，它的解析结果变化（OS 切
 * 浅色/深色）同样要重绘，而 `theme` 一直是 `'system'`、不会变。
 */
watch(resolvedTheme, () => {
  cy?.style(graphStyle())
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', onResize)
  if (resizeRaf !== 0) cancelAnimationFrame(resizeRaf)
  sizeObserver?.disconnect()
  sizeObserver = null
  cy?.destroy()
  cy = null
})
</script>

<template>
  <main class="graph" ref="root" aria-label="关系图谱">
    <!--
      范围切换（第 58 轮）。用分段控件而不是两个独立按钮：两个选项互斥、
      且"当前选中哪个"必须一眼可见 —— 这正是 `aria-pressed` 的语义。
      「当前笔记」在无中心时禁用（而不是隐藏）：隐藏会让用户以为功能不存在，
      禁用 + title 说明"怎么才能用"才是可发现的做法。
    -->
    <div class="gv-bar" role="group" aria-label="图谱范围">
      <button
        type="button"
        class="gv-seg"
        :class="{ 'is-on': mode === 'all' }"
        :aria-pressed="mode === 'all'"
        @click="setMode('all')"
      >
        全图
      </button>
      <button
        type="button"
        class="gv-seg"
        :class="{ 'is-on': mode === 'focus' }"
        :aria-pressed="mode === 'focus'"
        :disabled="!centerUid"
        :title="centerUid ? '只看这篇笔记及其两跳以内的关联' : '从一篇笔记里打开关系图谱时可用'"
        @click="setMode('focus')"
      >
        当前笔记
      </button>
    </div>
    <p v-if="result?.truncated" class="gv-banner" role="status">
      图谱过大，已截断<template v-if="mode === 'all'"
        >。打开一篇笔记后可用「当前笔记」查看它的局部关系</template
      >
    </p>
    <p v-if="errorText" class="gv-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="gv-loading">加载中…</p>
    <!-- 4.10 空状态：按范围给不同的引导话术 —— "建立链接"与"这篇还没有链接"是两回事。 -->
    <div v-else-if="result && result.nodes.length < 2" class="gv-empty">
      <p v-if="mode === 'focus'">这篇笔记还没有与其它笔记建立链接</p>
      <p v-else>建立笔记间的链接后即可查看图谱</p>
    </div>
    <div v-show="!loading && !errorText && result && result.nodes.length >= 2" ref="host" class="gv-host" />
  </main>
</template>

<style scoped>
.graph {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}
.gv-bar {
  display: flex;
  flex: 0 0 auto;
  align-self: flex-start;
  gap: 2px;
  margin: 12px 16px 0;
  padding: 2px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}
.gv-seg {
  padding: 3px 12px;
  border: 0;
  border-radius: calc(var(--radius-sm) - 1px);
  background: transparent;
  color: var(--c-muted);
  font: inherit;
  font-size: var(--fs-14);
  cursor: pointer;
  /* 44px 热区交给外层留白补足（4.5 的最小点按口径对分段控件可适度放宽），
     但保持不出现文字换行 —— 两个标签都是 2 字与 4 字，窄容器下必须同高。 */
  white-space: nowrap;
}
.gv-seg:hover:not(:disabled) {
  color: var(--c-text);
  background: var(--c-hover);
}
.gv-seg.is-on {
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.gv-seg.is-on:hover {
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.gv-seg:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.gv-banner {
  margin: 8px 16px 0;
  padding: 6px 12px;
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-sm);
  color: var(--c-text);
  font-size: var(--fs-14);
}
.gv-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.gv-loading {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.gv-empty {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.gv-host {
  flex: 1 1 auto;
  min-height: 0;
  width: 100%;
}
</style>
