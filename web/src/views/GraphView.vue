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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Maximize2, Minus, Plus } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { GraphResult } from '@shared/types'
import { loadCytoscape } from '../markdown/lazy'
import { pushToast } from '../ui/toast'
import { resolvedTheme } from '../theme'
import { recentNotes } from '../state/recents'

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
 * URL 上带进来的中心（笔记页 / 命令面板「在关系图谱中查看本篇」）。
 *
 * 只读一次，之后由本地状态持有：图谱页是个临时视图，**模式切换不该变成 URL 往返**
 * —— 若切到全图就把 query 删掉，用户再切回"当前笔记"时中心就丢了，只能靠浏览器
 * 后退，体验上等于单程票。
 */
const focusFromUrl = typeof route.query.focus === 'string' ? route.query.focus : ''

/**
 * 中心笔记。
 *
 * 【第六十四轮】原实现 `centerUid` **只**取自 URL，于是从左侧栏直接进图谱时它恒为
 * 空串，「当前笔记」那枚按钮永远 `disabled` —— 用户报的"始终为灰、点不了"就是它。
 *
 * 修法是补上缺省来源：**最近查看的笔记**（4.8 的 `recentNotes`，就是"我刚才在看
 * 的那一篇"）。这也是行业口径 —— Obsidian 的 Local graph 跟随当前 / 最近的活动笔记，
 * 不需要用户先把 uid 拼进地址栏；方案书 5.5.4 里 `center` 的缺省值同样写的是
 * "最近编辑的笔记"。URL 的 `focus` 优先级更高：显式指定的中心不该被覆盖。
 *
 * 只有当"确实没有任何一篇可当中心"（空库或本次会话还没打开过笔记）时才为空，
 * 此时禁用按钮并给出 title 说明怎么才能用。
 */
const centerUid = ref(focusFromUrl || recentNotes.value[0]?.uid || '')

/**
 * 图谱范围：全图 / 以某篇笔记为中心。
 *
 * 默认仍是**全图**：只有 URL 显式带 `focus`（用户从某篇笔记里点进来）才默认局部。
 * 行业口径（Obsidian / Logseq / Roam）就是"打开图谱 = 全局图谱，局部图谱从笔记里进"，
 * 反过来会让用户看到一张不知道以什么为中心的子图。
 */
const mode = ref<'all' | 'focus'>(focusFromUrl ? 'focus' : 'all')

/** 隐藏"没有任何链接"的笔记（孤立节点）。默认关：孤立节点是图谱要暴露的信息之一。 */
const hideIsolated = ref(false)

const loading = ref(true)
const errorText = ref('')
const result = ref<GraphResult | null>(null)

/*
 * 顶部统计条的数字（第六十四轮）。
 *
 * 图谱"看不出有什么用"有一半原因是**没有告诉用户看的是什么**：三个数字把
 * "这张图的规模与稀疏程度"一次说清，孤立节点数还兼作"待整理"的提示（Obsidian
 * 的 Orphans、多家图谱工具都把它作为一个独立指标）。
 *
 * 命名用 `stat*` 前缀：`nodeCount` / `edgeCount` 已被 `layoutOptions()` 的形参占用，
 * 同名会让读到的人误以为是同一个东西。
 */
const statNodes = computed(() => result.value?.nodes.length ?? 0)
const statEdges = computed(() => result.value?.edges.length ?? 0)
const statIsolated = computed(
  () => result.value?.nodes.filter((n) => (n.degree ?? 0) === 0).length ?? 0,
)

/**
 * 枢纽笔记的 uid（连接数最多的那一篇，并列取列表中靠前的一篇）。
 *
 * 用途只有一个：钳到可读缩放后把视口对准它（见 `fitReadable`）。全图没有边时为空。
 */
const hubUid = computed(() => {
  let best = ''
  let max = 0
  for (const n of result.value?.nodes ?? []) {
    const d = n.degree ?? 0
    if (d > max) {
      max = d
      best = n.uid
    }
  }
  return best
})
/** 容器就绪后才能构造 cytoscape 实例（动态 import 期间 DOM 已就绪）。 */
const host = ref<HTMLDivElement | null>(null)
/** 视图根（`.graph`）：宽度变化由侧栏折叠驱动，只有 ResizeObserver 看得到。 */
const root = ref<HTMLElement | null>(null)

/**
 * 元素集合（`cy.elements()` / `node.closedNeighborhood()` 的返回形状）。
 *
 * `addClass` / `removeClass` 返回**集合本身**而不是 void —— cytoscape 的集合方法
 * 一律可链式调用（`el.removeClass(a).addClass(b)`）。写成 void 会让链路在第二环
 * 断掉（`vue-tsc` 实测报 TS2339：`Property 'addClass' does not exist on type 'void'`）。
 */
type CyCollection = {
  addClass(cls: string): CyCollection
  removeClass(cls: string): CyCollection
}

type CyNode = {
  id(): string
  /** 节点自身 + 直接相连的边 + 边对端的节点。 */
  closedNeighborhood(): CyCollection
}

type CyInstance = {
  destroy(): void
  on(events: string, selector: string, handler: (evt: { target: CyNode }) => void): void
  on(events: string, handler: () => void): void
  one(events: string, handler: () => void): void
  resize(): void
  /** 按当前容器重新取景（`padding` 为四周留白）。 */
  fit(elements?: unknown, padding?: number): void
  /** 读当前缩放；传参则设为该档（单参数形式是 setter）。 */
  zoom(): number
  zoom(level: number): void
  /** 把图的包围盒中心对齐到视口中心（不改缩放）；传元素则对准该元素的包围盒。 */
  center(elements?: unknown): void
  /** 按 id 取元素集合（取景对准枢纽节点时用）。 */
  getElementById(id: string): unknown
  /** 整体替换样式表（主题切换时用，不销毁实例、不重置缩放与节点位置）。 */
  style(s: unknown): void
  /** 全部节点 + 边（悬停高亮时用它做"整体淡化 + 局部还原"）。 */
  elements(): CyCollection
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
        /*
         * 【第六十四轮】标签从 10px 提到 12px，并补两条**可读性**约束。
         *
         * 用户原话："图字太小了，完全没法阅读。"
         *
         * 根因不是"10 这个数字偏小"这一件事，而是三件事叠在一起：
         *   ① cytoscape 的 `font-size` 是**模型单位**，随画布缩放一起缩 —— 打开图谱
         *      时 `fit()` 把整张图压进视口，缩放常在 0.3–0.5，10px 落到屏幕上只剩
         *      3–5px，汉字直接糊成墨点（这不是"略小"，是不可读）；
         *   ② 长标题不截断时，一个 40 字的标题在模型里占 ~400px 宽，把布局的包围盒
         *      撑大几倍 ⇒ fit 后的缩放更低 ⇒ 字更小（自我放大的恶性循环）；
         *   ③ 缩放很低时所有标签一起变小，屏幕上是"一片黑芝麻"，比只显示圆点更难读。
         *
         * 对策：
         *   · `font-size: 12` —— 中文正文的可读下限（12px 是系统 UI 与 WCAG 对
         *     "次要但需阅读"的小字尺寸）；
         *   · `text-max-width` + `text-wrap: ellipsis` —— 标签按宽度截断，包围盒不再
         *     被长标题撑爆，`nodeDimensionsIncludeLabels` 的占位也随之变准；
         *   · **低缩放时整片标签淡出**（走 `.gv-nolabel` 类，见 `syncLabelVisibility`）。
         *     注意 cytoscape **没有** `min-zoomed-font-size`（那是 vis.js 的选项，
         *     写进 cytoscape 样式表会被静默忽略 —— 本轮实测踩过：属性写了、屏幕上
         *     依旧是一屏 6px 的糊字），只能自己按 zoom 切类。
         */
        'font-size': 12,
        'text-max-width': '112px',
        'text-wrap': 'ellipsis',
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
    /*
     * 【第六十四轮】悬停高亮的三个类。
     *
     * 只改 `opacity` 与 `border-width`，**不改颜色、不改尺寸**：
     *   · 换色会在六套主题下各自产生一个新颜色，等于把"高亮"做成六套配方；
     *   · 改尺寸会让布局在悬停瞬间重算（cose 已算好的间距被打破），节点跟着抖。
     * 压暗到 0.16 而不是 0：完全透明的连边在深色主题下与背景无法区分，
     * 反而丢失"这张图上还有别的东西"这个信息。
     *
     * 节点描边用 2px 同色环：它是"被选中"的普遍表达，且不占布局空间。
     */
    {
      selector: '.gv-dim',
      style: { opacity: 0.16 },
    },
    {
      selector: '.gv-hl',
      style: { opacity: 1 },
    },
    /*
     * 低缩放时整片标签淡出（见 `syncLabelVisibility`）。
     *
     * 用 `text-opacity: 0` 而不是改 `label: ''` 或 `font-size: 0`：
     * 后两者都会让 cytoscape 重新计算标签的包围盒（每次缩放都要重排一遍文本），
     * 而 `text-opacity` 只影响绘制。语义上也对得上 —— 我们要的是"看不见"，
     * 不是"没有标签"（布局的占位仍按有标签算，所以缩放时节点不会跳动）。
     */
    {
      selector: '.gv-nolabel',
      style: { 'text-opacity': 0 },
    },
    {
      selector: 'node.gv-hl',
      style: {
        'border-width': 2,
        'border-color': token('--c-text', '#1f2328'),
        'font-weight': 'bold',
      },
    },
  ]
}

/** 当前范围对应的请求 URL。两种模式都受 `limit=500` 的硬上限约束（5.5.4）。 */
function graphUrl(): string {
  if (mode.value === 'focus' && centerUid.value) {
    return `/api/graph?center=${encodeURIComponent(centerUid.value)}&depth=2&limit=500`
  }
  return '/api/graph?mode=all&limit=500'
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    result.value = await api.get<GraphResult>(graphUrl())
  } catch (e) {
    /*
     * 【第六十四轮】"当前笔记"取的是最近查看，而那条记录可能已被彻底删除
     * （`recents` 是 localStorage，不随笔记删除而清理）。此时后端 404「笔记不存在」，
     * 而用户看到的只是"按钮点了没反应 + 一行红字"。
     *
     * 降级到全图并重试一次（**只一次**，降级后仍是错误才把错误显示出来）：
     * 用户点「当前笔记」要的是"看关联"，给不出局部图时给全图，比给一个错误有用。
     */
    let failed: unknown = e
    if (mode.value === 'focus') {
      mode.value = 'all'
      centerUid.value = ''
      try {
        result.value = await api.get<GraphResult>(graphUrl())
        loading.value = false
        return
      } catch (e2) {
        // 降级后仍失败，此时要报的是**全图**那个错误，不是"笔记不存在"。
        failed = e2
      }
    }
    errorText.value = failed instanceof ApiRequestError ? failed.message : '加载失败'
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
  if (m === 'focus' && !centerUid.value) return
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
 * 切换"隐藏孤立笔记"后重画。
 *
 * 过滤发生在**渲染层**（不是再发一次请求）：数据没变，只是这一屏要不要画出那些点。
 * 重画会重置视口 —— 这正合适，过滤后节点集变了，旧的缩放与位置没有意义。
 */
async function toggleIsolated(): Promise<void> {
  hideIsolated.value = !hideIsolated.value
  if ((result.value?.nodes.length ?? 0) >= 2) {
    await nextTick()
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
      // 【第六十四轮】1.15 → 1.25：标签放大到 12px 后，15% 的余量只剩十几个像素。
      spacingFactor: 1.25,
      animate: false,
    }
  }
  return {
    name: 'cose',
    nodeDimensionsIncludeLabels: true,
    // 边的理想长度：太短则标签叠、太长则图形松散到看不出聚类。
    // 【第六十四轮】96 → 110：标签从 10px 提到 12px 后占位变宽，96 会让相邻两条
    // 标签的边距只剩几个像素（`nodeDimensionsIncludeLabels` 只保证不重叠，
    // 不保证"看得出是两组"）。
    idealEdgeLength: 110,
    nodeOverlap: 32,
    /*
     * 【第六十四轮】**把力调紧，让整张图落在一个可读的缩放上**。
     *
     * cose 的默认 `nodeRepulsion = 400000` 是为"节点是纯圆点"的网络图调的：
     * 29 个节点会被推到 2600×1800 的模型面积（约视口的 2 倍），于是 fit 只有
     * 46% —— 12px 的标签落到屏幕上 5.5px，等于没有。实测截图里"打开就被裁掉
     * 一半、中心那篇还在屏幕外"就是它。
     *
     * 降到 120000 并给 `gravity` 一个真实的向心力后，同一批节点收在视口 1 倍
     * 以内 ⇒ `fit()` 落在 90%–100% ⇒ **整张图看得全，标签也是 12px**。
     * 这两个值不是"调参数调出来的手感"，是"fit 后缩放必须 ≥ 可读线"倒推的。
     */
    nodeRepulsion: 120000,
    gravity: 60,
    /*
     * 【第六十四轮】**`componentSpacing` 必须大于标签宽度**，否则孤立节点会被排成
     * 一行紧贴的"连读"标题。
     *
     * 实测（本轮截图）：15 篇没有链接的日记被 cose 排在底部一行，圆心间距约 55px，
     * 而每条标签 ~110px 宽 ⇒ 相邻两条标签首尾相接，读起来是
     * "2026-10-03 日记2026-10-04 日记2026-10-05 日记" —— 一个都读不完整。
     *
     * 原因是 **`nodeDimensionsIncludeLabels` 只管同一连通分量内的排布**：每个孤立
     * 节点自成一个分量，分量之间由 cose 的 `componentSpacing`（默认 40）打包，
     * 而那个值只按圆点算、不看标签。故这里把它抬到 120（≥ 标签宽），
     * 让孤立节点之间留出真正的空隙。
     */
    componentSpacing: 120,
    avoidOverlap: true,
    animate: false,
  }
}

/**
 * 初始取景的缩放区间（第六十四轮）。
 *
 * `fit()` 的语义是"把整张图压进视口"，它只保证**看得全**，不保证**看得清**：
 * 节点一多，缩放就到 0.3 以下，标签随之缩成几个像素。
 *
 * 行业口径是"打开时给一个可读的比例，看不全就让用户自己缩"——
 * Obsidian 的图谱打开在 100% 附近、缩小时标签淡出；
 * 网络可视化工具（Gephi / Neo4j Bloom）同样把 zoom 钳在一个可用区间，而不是一味 fit。
 *
 * 取值：**下限 1.0**、上限 1.35。下限取 1.0 而不是 0.85，是因为标签的实际字号 =
 * `font-size × zoom`：12px 的标签在 0.85 下只剩 10.2px，中文已明显发糊（实测截图
 * 就是"能认但费劲"）。取 1.0 等于承诺"打开图谱时标签就是 12px"。看不全由
 * 「显示整张图」承担 —— 那一次是有意的缩小，标签按 `syncLabelVisibility` 淡出，
 * 屏幕上只剩圆点，也不会出现一屏糊字。
 */
const ZOOM_MIN_READABLE = 1
const ZOOM_MAX_INITIAL = 1.35

/**
 * 取景：先按整图铺开，再把缩放钳进可读区间，并对准枢纽节点。
 *
 * 不用 `cy.zoom(level)` 直接设值就走"围绕当前视口中心"的语义 —— 图可能偏在一角，
 * 故随后重新对心。**对心对象是连接最多的那一篇**而不是包围盒中心：钳到 1.0 时
 * 大图必然看不全，此时屏幕该给的是"这张图的核心"（索引 / 枢纽笔记），
 * 而包围盒中心经常落在两团之间的空白上（实测截图：枢纽被裁到屏幕外）。
 */
function fitReadable(): void {
  if (!cy) return
  cy.fit(undefined, 48)
  const z = cy.zoom()
  const target = Math.min(ZOOM_MAX_INITIAL, Math.max(ZOOM_MIN_READABLE, z))
  if (Math.abs(target - z) > 0.01) {
    cy.zoom(target)
    const hub = hubUid.value ? cy.getElementById(hubUid.value) : null
    if (hub) cy.center(hub)
    else cy.center()
  }
}

/**
 * 手动缩放（按钮 / 键盘用户没有滚轮也能用）。
 *
 * 倍数取 1.25：太小则按十几次才看得出变化，太大则一步就丢失上下文
 * （cytoscape 滚轮默认约 1.06/格，按钮是"大跨步"，两者互补）。
 */
function zoomBy(factor: number): void {
  if (!cy) return
  // 用户主动改了视口 ⇒ 之后容器尺寸变化不再自动复位（见 `userMovedView`）。
  userMovedView = true
  cy.zoom(cy.zoom() * factor)
}

/** 「适应窗口」：**不做**可读钳制 —— 用户要的就是"一眼看全"，此时标签由 `syncLabelVisibility` 淡出。 */
function fitWhole(): void {
  if (!cy) return
  // 不置 `userMovedView`：点"看全"表达的是"按窗口取景"，之后容器变宽变窄理应
  // 继续自动取景（与"我特意放大看某一片"是相反的意图）。
  userMovedView = false
  cy.fit(undefined, 48)
}

/** 当前缩放百分比（给了按钮"现在多大"的读数，也是点击后的即时反馈来源）。 */
const zoomPct = ref(100)
function syncZoomPct(): void {
  if (!cy) return
  zoomPct.value = Math.round(cy.zoom() * 100)
}

/**
 * 节点标签的模型字号（与 `graphStyle()` 里的 `font-size` **必须同源**）。
 *
 * 抽成常量是因为下面那条阈值要用它反推屏幕字号：两处各写一个 12，改一处漏一处
 * 就会出现"字变大了但淡出阈值没跟着动"。
 */
const LABEL_FONT_PX = 12

/**
 * 屏幕上的标签字号低于这个值时，整片标签淡出。
 *
 * 10px 是 CJK 的实用下限：低于它，笔画粘连（横竖都糊在一起），"能看到有字"
 * 却"读不出是什么字"。宁可只留圆点，让用户知道该放大。
 */
const LABEL_MIN_SCREEN_PX = 10

/**
 * 是否已经处于"标签淡出"状态（只在跨越阈值时切一次类，避免每帧重算样式）。
 */
let labelsHidden = false

/**
 * 按当前缩放决定标签要不要淡出。
 *
 * 为什么不是一条样式属性：cytoscape **没有** `min-zoomed-font-size`（那是 vis.js
 * 的选项；写进 cytoscape 样式表不会报错，也不生效 —— 本轮实测：写了阈值，屏幕上
 * 依旧是一屏 6px 的糊字）。官方没有对应能力，只能自己按 `font-size × zoom` 判定。
 *
 * Obsidian 的图谱做法相同（缩小时标签淡出、只剩圆点），所以这里不是在补丁，
 * 而是在补一个行业工具的默认行为。
 */
function syncLabelVisibility(): void {
  if (!cy) return
  const screenPx = LABEL_FONT_PX * cy.zoom()
  const hide = screenPx < LABEL_MIN_SCREEN_PX
  if (hide === labelsHidden) return
  labelsHidden = hide
  if (hide) cy.elements().addClass('gv-nolabel')
  else cy.elements().removeClass('gv-nolabel')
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
    /*
     * 【第六十四轮】"隐藏孤立笔记"：过滤发生在**这里**而不是请求参数。
     * 后端只给一种子图（5.5.4 契约不变），是否画出度为 0 的节点是查看偏好。
     */
    const visibleUids = new Set<string>()
    for (const n of g.nodes) {
      if (hideIsolated.value && (n.degree ?? 0) === 0) continue
      visibleUids.add(n.uid)
      elements.push({
        data: { id: n.uid, label: n.title || '（无标题）', archived: n.isArchived, degree: n.degree },
      })
    }
    for (const e of g.edges) {
      if (!visibleUids.has(e.source) || !visibleUids.has(e.target)) continue
      elements.push({ data: { id: `${e.source}->${e.target}`, source: e.source, target: e.target } })
    }
    cy?.destroy()
    // 新实例上没有任何类，状态必须跟着归零（否则第一帧会按"已淡出"跳过切类）。
    labelsHidden = false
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
     * 【第六十四轮】悬停高亮邻域（hover to highlight）。
     *
     * 这是图谱从"几个点"变成**可读**的关键一步，也是行业标配（Obsidian 的图谱
     * 悬停、OmniCanvas 的 "Hover to Highlight"、各家网络可视化工具的第一交互）：
     * 一屏几十个节点时，只靠连边去追"这条线连到谁"根本做不成，必须把无关部分
     * 压暗、把当前节点与它的直接邻居提亮 —— 回答的是"这篇和哪些相关"。
     *
     * 用 rAF 合并：鼠标扫过密集节点时 mouseover 会连发，每次都全量加类会让
     * 500 节点的画布跟着抖。
     */
    cy.on('mouseover', 'node', (evt) => {
      const node = evt.target
      scheduleHover(() => {
        const inst = cy
        if (!inst) return
        inst.elements().addClass('gv-dim')
        node.closedNeighborhood().removeClass('gv-dim').addClass('gv-hl')
      })
    })
    cy.on('mouseout', 'node', () => {
      scheduleHover(() => {
        cy?.elements().removeClass('gv-dim gv-hl')
      })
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
      fitReadable()
      syncZoomPct()
      syncLabelVisibility()
    })
    // 缩放读数与标签淡出都跟着实际缩放走（滚轮 / 双指 / 按钮三路都覆盖）。
    cy.on('zoom', () => {
      syncZoomPct()
      syncLabelVisibility()
    })
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '图谱渲染失败', 'error')
  }
}

let resizeRaf = 0
let sizeObserver: ResizeObserver | null = null

/**
 * 悬停高亮的 rAF 合并（见 `render()` 里 mouseover 处的说明）。
 *
 * 只保留**最后一次**待办：连发时中间那些"亮了又暗"是纯粹的抖动，用户看到的
 * 应该只是"最终停在哪个节点上"。
 */
let hoverRaf = 0
let hoverTask: (() => void) | null = null
function scheduleHover(task: () => void): void {
  hoverTask = task
  if (hoverRaf !== 0) return
  hoverRaf = requestAnimationFrame(() => {
    hoverRaf = 0
    const t = hoverTask
    hoverTask = null
    t?.()
  })
}

function onResize(): void {
  if (resizeRaf !== 0) return
  resizeRaf = requestAnimationFrame(() => {
    resizeRaf = 0
    if (!cy) return
    cy.resize()
    // 容器变宽/变窄后若还停在旧视口，图会贴在一角或跑出边界；
    // 用户自己调过视口就尊重他的选择（见 `userMovedView` 的说明）。
    if (!userMovedView) {
      fitReadable()
      syncZoomPct()
    }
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
  // 悬跳高亮的待办帧也要撤：它闭包里握着 `cy`，晚一帧执行会碰已销毁的实例。
  if (hoverRaf !== 0) cancelAnimationFrame(hoverRaf)
  hoverRaf = 0
  hoverTask = null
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
        :title="
          centerUid ? '只看这篇笔记及其两跳以内的关联' : '打开任意一篇笔记后，这里可看它的局部关系'
        "
        @click="setMode('focus')"
      >
        当前笔记
      </button>
      <!--
        【第六十四轮】隐藏孤立笔记。
        它是"看图"的辅助开关，不是范围切换，故不与上面两枚同组（同组会让用户
        以为"全图 / 当前笔记 / 隐藏孤立"是三选一）。
      -->
      <button
        type="button"
        class="gv-seg gv-toggle"
        :class="{ 'is-on': hideIsolated }"
        :aria-pressed="hideIsolated"
        title="隐藏没有任何链接的笔记，只看互相连起来的部分"
        @click="toggleIsolated()"
      >
        隐藏孤立
      </button>
    </div>
    <!--
      【第六十四轮】统计 + 用法提示。

      图谱"看不出有什么用"有一半原因是**没有说清在看什么**：三个数字给出规模与
      稀疏度，孤立节点数兼作"待整理"的指标（Obsidian 的 Orphans 同此）。
      用法那句常驻 —— 悬停高亮是这个视图的主要读法，不写出来用户只会看到几个点。
    -->
    <p v-if="!loading && !errorText && result && result.nodes.length >= 2" class="gv-stats">
      <span>{{ statNodes }} 篇笔记</span>
      <span>{{ statEdges }} 条链接</span>
      <span v-if="statIsolated > 0">{{ statIsolated }} 篇孤立</span>
      <span class="gv-stats-hint">拖动平移 · 悬停看关联 · 点击打开</span>
    </p>
    <p v-if="result?.truncated" class="gv-banner" role="status">
      图谱过大，已截断<template v-if="mode === 'all'"
        >。打开一篇笔记后可用「当前笔记」查看它的局部关系</template
      >
    </p>
    <p v-if="errorText" class="gv-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="gv-loading">加载中…</p>
    <!--
      4.10 空状态：按范围给不同的引导话术 —— "建立链接"与"这篇还没有链接"是两回事。
      【第六十四轮】"全部笔记都没有链接"时把**怎么做**写出来：只说"建立链接后即可
      查看"等于把用户丢在原地，他不记得 1.3 里的 `/note/<uid>` 写法是什么。
    -->
    <div v-else-if="result && result.nodes.length < 2" class="gv-empty">
      <p v-if="mode === 'focus'">这篇笔记还没有与其它笔记建立链接</p>
      <template v-else>
        <p>建立笔记间的链接后即可查看图谱</p>
        <p class="gv-empty-hint">
          在正文里用 <code>[标题](/note/&lt;uid&gt;)</code> 链接到另一篇笔记，或输入
          <code>[</code> / <code>@</code> 从列表里选一篇
        </p>
      </template>
    </div>
    <div v-show="!loading && !errorText && result && result.nodes.length >= 2" ref="host" class="gv-host" />
    <!--
      【第六十四轮】缩放控件（右下角浮动）。

      行业口径：Obsidian / Excalidraw / Figma 的图谱与画布都在右下角给
      「缩小 / 放大 / 适应窗口」+ 当前比例。理由有两层：
        · **可恢复性**：标签在低缩放下会被淡出（`syncLabelVisibility`），
          没有放大的入口，用户就只剩滚轮一条路 —— 触控板用户还行，纯鼠标用户
          与键盘用户等于没有；
        · **可解释性**：比例读数让"为什么字这么小"变成"我现在是 60%"，
          用户知道往哪调。
      不给"还原到 100%"那一项：`适应窗口` 已经覆盖"我想重新看一遍"，再多一枚
      按钮只会让这一簇变长。
    -->
    <div
      v-if="!loading && !errorText && result && result.nodes.length >= 2"
      class="gv-zoom"
      role="group"
      aria-label="缩放"
    >
      <button type="button" class="gv-zoom-btn" title="放大" aria-label="放大" @click="zoomBy(1.25)">
        <Plus :size="15" />
      </button>
      <button
        type="button"
        class="gv-zoom-btn"
        title="缩小"
        aria-label="缩小"
        @click="zoomBy(1 / 1.25)"
      >
        <Minus :size="15" />
      </button>
      <button
        type="button"
        class="gv-zoom-btn"
        title="显示整张图（缩小时标签会自动淡出，放大即可看清）"
        aria-label="显示整张图"
        @click="fitWhole()"
      >
        <Maximize2 :size="15" />
      </button>
      <span class="gv-zoom-pct" aria-live="off">{{ zoomPct }}%</span>
    </div>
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
/*
 * 【第六十四轮】「隐藏孤立」是**开关**而不是分段控件的成员，故与左右两枚之间
 * 留一段间距并画一条分隔线 —— 三个连成一排的按钮会被读成"三选一"。
 */
.gv-toggle {
  margin-left: 6px;
  padding-left: 12px;
  border-left: 1px solid var(--c-border);
}
/*
 * 统计条：一行小字，`margin` 与上面工具条对齐。
 * 不做成浮层 —— 它会盖住节点，而图谱的画布本来就紧张。
 */
.gv-stats {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  gap: var(--sp-3);
  margin: 6px 16px 0;
  color: var(--c-muted);
  font-size: var(--fs-12);
}
.gv-stats-hint {
  margin-left: auto;
  color: var(--c-muted);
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
/*
 * 空态改成**竖排**：主句 + 一句"怎么做"。
 * 原来只有一行居中文字，用户读完只知道"不能看"，不知道下一步该干什么。
 */
.gv-empty {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: 0 var(--sp-4);
  color: var(--c-muted);
  font-size: var(--fs-14);
  text-align: center;
}
.gv-empty-hint {
  margin: 0;
  font-size: var(--fs-12);
  line-height: 1.6;
}
.gv-empty-hint code {
  padding: 1px 4px;
  border: 1px solid var(--c-border);
  border-radius: 3px;
  background: var(--c-surface-2);
  font-size: var(--fs-12);
}
.gv-host {
  flex: 1 1 auto;
  min-height: 0;
  width: 100%;
}
/*
 * 缩放簇：右下角浮在画布上（`.graph` 已经是 `position: relative`）。
 *
 * 用 `--c-surface` + 阴影而不是半透明：图谱的底是画布，节点与连边会从按钮下面
 * 经过，半透明会让图标在深色主题下直接看不见。
 * `bottom: 16px` 避开移动端底栏（底栏高 56px，但只在有去处的页面出现，图谱页
 * 属于侧栏视图、不显示底栏 —— 这里仍留 16px 的呼吸位）。
 */
.gv-zoom {
  position: absolute;
  right: 16px;
  bottom: 16px;
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 2px;
  padding: 3px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.12);
}
.gv-zoom-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  cursor: pointer;
}
.gv-zoom-btn:hover {
  background: var(--c-hover);
}
.gv-zoom-btn:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: -2px;
}
.gv-zoom-pct {
  padding: 1px 0 2px;
  font-size: var(--fs-12);
  font-variant-numeric: tabular-nums;
  color: var(--c-muted);
  text-align: center;
}
</style>
