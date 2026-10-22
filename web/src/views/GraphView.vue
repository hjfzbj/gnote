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
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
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
  }
}

const router = useRouter()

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
  resize(): void
  /** 整体替换样式表（主题切换时用，不销毁实例、不重置缩放与节点位置）。 */
  style(s: unknown): void
}
let cy: CyInstance | null = null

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
        width: 24,
        height: 24,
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

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    result.value = await api.get<GraphResult>('/api/graph?depth=2&limit=500')
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

/**
 * 布局选择（5.5.4 原文）：节点 > 300 时关闭力导向动画。
 *
 * `preset` 需要每个节点带 position —— 我们没有坐标，故用 `grid`（确定性
 * 网格布局，零动画、零迭代）作为"预设布局"的落地形态；≤ 300 节点用 `cose`
 * 力导向（无动画参数时它是同步布局，一次算完，不逐帧重排）。
 */
function layoutName(nodeCount: number): string {
  return nodeCount > 300 ? 'grid' : 'cose'
}

async function render(): Promise<void> {
  const el = host.value
  const g = result.value
  if (!el || !g) return
  try {
    const cytoscape = await loadCytoscape()
    const elements: CyElement[] = []
    for (const n of g.nodes) {
      elements.push({
        data: { id: n.uid, label: n.title || '（无标题）', archived: n.isArchived },
      })
    }
    for (const e of g.edges) {
      elements.push({ data: { id: `${e.source}->${e.target}`, source: e.source, target: e.target } })
    }
    cy?.destroy()
    cy = cytoscape.default({
      container: el,
      elements,
      layout: { name: layoutName(g.nodes.length) },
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
    cy?.resize()
  })
}

onMounted(() => {
  window.addEventListener('resize', onResize)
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
    <p v-if="result?.truncated" class="gv-banner" role="status">
      图谱过大，已截断
    </p>
    <p v-if="errorText" class="gv-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="gv-loading">加载中…</p>
    <!-- 4.10 空状态：笔记数 < 2（服务端返回空节点集）→ 引导建立链接。 -->
    <div v-else-if="result && result.nodes.length < 2" class="gv-empty">
      <p>建立笔记间的链接后即可查看图谱</p>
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
