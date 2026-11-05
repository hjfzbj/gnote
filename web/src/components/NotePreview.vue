<script setup lang="ts">
// 编辑器内的预览渲染（4.4.2.3 的"仅预览"与"分屏"共用）。
//
// 为什么不直接复用 M3.2 的 NoteStubView：它**自己发 GET 取笔记**再渲染，
// 而分屏的预览必须反映**当前正在输入的正文**（否则同步滚动无从谈起，
// 用户改一个字预览也不动）。故抽出一个"吃 content 出 HTML"的纯渲染组件，
// 编辑器与分屏共用同一份，避免两处各写一套渲染。
//
// 5.17.0：预览区任务 checkbox 勾选是"阅读模式不保存"这一直觉的**唯一例外** ——
// 勾选要改正文并走普通 PUT（进 outbox），漏掉它等于阅读模式下勾待办静默丢失。
// 只读态（回收站）下 checkbox 必须 `disabled`（4.10 补充 / 手动 7 判据）。

import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { render, renderWithMath } from '../markdown/pipeline'
import { TYPOGRAPHY_EVENT } from '../state/typography'
import { applyImageSizes, enhance } from '../markdown/phase2'
import { attachCodeCopy } from '../markdown/fence'
import { attachLightbox, closeLightbox } from '../markdown/lightbox'
import { attachInternalAnchor, attachInternalNoteLinks } from '../markdown/anchor'
import { hydrateWikiLinks } from '../markdown/wikiLink'
import { applyAttachmentPreview } from '../markdown/attachment'
import { attachScrollHint, refreshScrollX } from '../markdown/scrollHint'

/** 5.14：图片尺寸档位。键是附件 uid，值是档位名（具体尺寸由 CSS 决定）。 */
type ImageSize = 'small' | 'medium' | 'full'

const props = defineProps<{
  content: string
  imageSizes?: Record<string, ImageSize>
  /** 只读态：任务 checkbox 渲染为 disabled，勾选不改变正文。 */
  disabled?: boolean
  /**
   * 5.10.1：uid → MIME，用于把 PDF 附件链接换成内联 iframe 预览。
   * 由编辑器页从 `GET /api/attachments?noteUid=` 取来后传入 —— 预览区自己不
   * 发请求（渲染会跑很多次，逐链接发请求在长文里会放大成几十个请求）。
   */
  attachmentMimes?: Record<string, string>
  /**
   * 窄栏（阅读舒适宽度，居中，4.6 的 `--content-max-width`）。
   *
   * false = 按容器铺满，用于两种场景：分屏的预览栏（4.4.2.3 / 782 行：
   * 分屏取消内容列上限）与用户显式选择的全屏预览。铺满态**仍有 32px
   * 左右内边距**（见 .np-body 的基础 padding），不是贴边。
   */
  narrow?: boolean
}>()

const emit = defineEmits<{
  (e: 'toggle-task', line: number): void

  (e: 'rendered'): void
}>()

const html = ref('')
const warn = ref('')
const el = ref<HTMLElement | null>(null)

let detachCopy: (() => void) | null = null
let detachLightbox: (() => void) | null = null
let detachAnchor: (() => void) | null = null
let detachNoteLinks: (() => void) | null = null
let detachScroll: (() => void) | null = null
let controller: AbortController | null = null
/**
 * 【第十二轮】阶段二增强自己的中止器，**与渲染的 controller 解耦**。
 *
 * 旧实现把 `controller.signal` 同时喂给 `renderWithMath` 与 `enhance`：每次
 * `renderNow()` 开头的 `controller.abort()` 会把上一轮**增强**也一并掐掉。
 * 而 `watch(html)` 只在 HTML 字符串真的变化时触发 —— HTML 没变（改排版设置、
 * 重复渲染、快速连续导航后落到同一份正文）就不会有人补跑增强，那块"高亮 /
 * 流程图还没替换"的中间态就永久留在 DOM 里。症状正是"正文在、代码没高亮、
 * 流程图还是源码，刷新一下又好"。
 */
let enhanceCtrl: AbortController | null = null
/** 增强轮次：只有最后一轮能 emit('rendered') / 刷新横滑提示。 */
let enhanceSeq = 0

/**
 * 站内笔记链接（双链）走路由跳转，而不是整页刷新（第六十八轮）。
 *
 * 注意只**换路由**、不碰 lightbox：容器上因此会有两个 click 委托（锚点滚动 +
 * 笔记跳转），各自只认自己的 `href` 前缀，互相不干扰。
 */
const router = useRouter()
function openNoteByUid(uid: string): void {
  void router.push(`/note/${uid}`)
}

/*
 * 悬空 wiki 链接（`[[不存在的标题]]`）被点击时的说明（第六十九轮）。
 *
 * 它是"没有 href 的 <a>"，点上去浏览器不会有任何反应 —— 静默无响应会被读成
 * "链接坏了"。Obsidian 在这种情况下直接创建那篇笔记；这里**不自动创建**
 * （一次误点就在库里留一篇空笔记，代价不对称），改为给出可操作的说明。
 */
let missingTimer: number | null = null
function onWikiMissing(title: string): void {
  if (title === '') return
  warn.value = `《${title}》这篇笔记还不存在。先在列表里新建它，这段 [[${title}]] 会自动连上。`
  if (missingTimer !== null) window.clearTimeout(missingTimer)
  missingTimer = window.setTimeout(() => {
    warn.value = ''
    missingTimer = null
  }, 4000)
}

/** 5.3.1：data-line 是 1-based（与后端 taskService 的 LineNo 同一口径）。 */
function lineOf(node: Element): number {
  //
  // 行号属性打在**列表项 `<li>`** 上（lines.ts 的 list_item_open 分支），
  // checkbox 自身是否带它取决于 markdown-it 的 token 嵌套形态，不可依赖。
  // 只读自身属性时取到 null → 返回 0 → 被调用方静默丢弃，表现为"点了
  // 勾选正文没反应"（手动 13）。向上找最近的带属性祖先，两种形态都成立。
  //
  const holder = node.closest('[data-line]') ?? node
  const raw = holder.getAttribute('data-line')
  const n = Number(raw)
  return Number.isFinite(n) && n > 0 ? n : 0
}

function onBoxChange(ev: Event): void {
  const target = ev.target as HTMLInputElement | null
  if (!target || props.disabled) return
  const line = lineOf(target)
  if (line === 0) return
  // 不在这里改 DOM：勾选的真实结果是**改正文**，正文变了自然会重新渲染。
  // 直接改 checkbox 状态会出现"界面勾上了、源码没变"的假象。
  emit('toggle-task', line)
}

/** 渲染后把所有任务 checkbox 置为当前只读态并挂上监听。 */
function applyTaskState(root: HTMLElement | null): void {
  if (!root) return
  const boxes = root.querySelectorAll<HTMLInputElement>('.task-list-item input[type="checkbox"]')
  for (const b of Array.from(boxes)) {
    b.disabled = !!props.disabled
    if (props.disabled) {
      b.removeEventListener('change', onBoxChange)
      continue
    }
    b.removeEventListener('change', onBoxChange)
    b.addEventListener('change', onBoxChange)
  }
}

async function renderNow(): Promise<void> {
  controller?.abort()
  controller = new AbortController()
  const signal = controller.signal
  warn.value = ''
  let out = ''
  try {
    out = await renderWithMath(props.content ?? '')
  } catch {
    // 公式插件不可用时降级为纯文本。
    const hasMath = /\$[^\s]/.test(props.content ?? '')
    if (hasMath) warn.value = '公式未能渲染（已降级为纯文本）'
    try {
      out = render(props.content ?? '')
    } catch {
      out = ''
    }
  }
  if (signal.aborted) return
  /*
   * 【第十二轮】HTML 未变时 `html.value = out` 是**空操作**（ref 的值相等，
   * `watch(html)` 一次都不触发）。而上一轮增强可能已被中止在半路，没人补。
   * 见 enhanceCtrl 的注释。这里显式补跑，`mountAndEnhance()` 是幂等的。
   */
  if (out === html.value) {
    await nextTick()
    void mountAndEnhance()
    return
  }
  html.value = out
}

/**
 * 第六十三轮：设置页改了「严格换行」后，已渲染的预览要即时重画。
 *
 * createMarkdown 每次都重新读 getStrictBreaks()，所以只要再跑一次 renderNow
 * 即可 —— 不必重建组件，也不必缓存/替换 markdown-it 实例。abort 由 renderNow
 * 开头的 controller 负责，连点几次也只会留最后一次的结果。
 */
function onTypographyChange(): void {
  void renderNow()
}
onMounted(() => {
  window.addEventListener(TYPOGRAPHY_EVENT, onTypographyChange)
})
onBeforeUnmount(() => {
  window.removeEventListener(TYPOGRAPHY_EVENT, onTypographyChange)
})

/**
 * 把交互挂到当前 DOM 上，然后跑阶段二增强。
 *
 * 【第十二轮】从 `watch(html)` 里抽出来，供两条路径共用：
 *   ① HTML 变了（正常重渲染）；
 *   ② HTML 没变但上一轮增强被中止了（`renderNow` 的补跑分支）。
 * 自身幂等：委托先 detach 再 attach，增强会 abort 上一轮（`enhanceCtrl`）。
 */
async function mountAndEnhance(): Promise<void> {
  const root = el.value
  if (!root) return
  const seq = ++enhanceSeq
  enhanceCtrl?.abort()
  const ctrl = new AbortController()
  enhanceCtrl = ctrl

  detachCopy?.()
  detachCopy = attachCodeCopy(root)
  detachLightbox?.()
  detachLightbox = attachLightbox(root)
  applyTaskState(root)
  detachAnchor?.()
  detachAnchor = attachInternalAnchor(root)
  detachNoteLinks?.()
  detachNoteLinks = attachInternalNoteLinks(root, openNoteByUid, onWikiMissing)
  /*
   * `[[标题]]` 的占位 `<a>` 需要解析成 uid 才能点（第六十九轮）。
   *
   * 不 await：解析是网络往返，正文不该等它；resolve 回来后自己回填 href。
   */
  void hydrateWikiLinks(root)
  // 横滑提示：先挂监听（初始状态在里面算一次），增强跑完后再补算一次 ——
  // Shiki / KaTeX 是在这之后才把占位换成真实结构的，届时宽度才定下来。
  detachScroll?.()
  detachScroll = attachScrollHint(root)
  if (props.attachmentMimes && Object.keys(props.attachmentMimes).length > 0) {
    applyAttachmentPreview(root, props.attachmentMimes)
  }
  try {
    await enhance(root, { imageSizes: props.imageSizes, signal: ctrl.signal })
  } catch {
    // 增强失败不阻断：正文已渲染出来，降级为无高亮纯文本好过整页空白。
  }
  // 期间又起了一轮 ⇒ 这一轮的结果已经过期，别再用它去 emit / 量宽度。
  if (seq !== enhanceSeq || ctrl.signal.aborted) return
  refreshScrollX(root)
  emit('rendered')
}

// html 落地后再挂交互（早于此拿到的是空容器）。
watch(html, async () => {
  await nextTick()
  void mountAndEnhance()
})

watch(() => props.disabled, () => applyTaskState(el.value))

// ── 5.14：图片尺寸档位变化必须重渲染 ──────────────────────────────────────
//
// 尺寸 class（`img-small` / `img-medium` / `img-full`）是在**阶段二增强**里
// 追加到已渲染 DOM 上的（`phase2.applyImageSizes`），不是 Vue 模板产出的。
// 因此只把 `imageSizes` 传进来是不够的：DOM 不重建，`applyImageSizes` 就不会
// 再跑一次，右键改完尺寸界面上毫无变化 —— 4.4.3.1 手动验收的判据恰恰是
// "图片**真的变大**（不是菜单有了但界面没变化）"。
//
// 不走 150 ms 防抖：这是一次性的点击结果，不是击键流，防抖只会让反馈变迟钝。
//
// 也不能靠 `renderNow()`：改尺寸**不改变正文**，重渲染产出的 HTML 与旧值
// 逐字节相同，`watch(html)` 压根不会触发，阶段二（追加 class 的那一步）也就
// 不会重跑。所以这里直接对现有 DOM 打档位 class —— 传进来的 `imageSizes`
// 变了，DOM 就得跟着变，不看正文有没有变。
watch(
  () => props.imageSizes,
  () => {
    applyImageSizes(el.value, props.imageSizes)
  },
  { deep: true },
)

// 分屏时正文随击键变化：不做防抖会每个按键都触发一次完整渲染（含 KaTeX /
// mermaid 增强），长文下直接掉帧。
//
// **150 ms**（5.3「渲染时机约束」与 9.5 两处明文），**不是**字数统计的 200 ms
// （4.4.2.4 / 5.8.3）——两者是两条独立的口径，合并成同一拍会让预览比规定慢
// 50 ms。此处单列常量，避免再次被"与字数统计同拍"的说法带偏。
const RENDER_DEBOUNCE_MS = 150
let debounce: number | null = null
watch(
  () => props.content,
  () => {
    if (debounce !== null) window.clearTimeout(debounce)
    debounce = window.setTimeout(() => {
      debounce = null
      void renderNow()
    }, RENDER_DEBOUNCE_MS)
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (debounce !== null) window.clearTimeout(debounce)
  if (missingTimer !== null) window.clearTimeout(missingTimer)
  controller?.abort()
  // 增强有自己的中止器（见 enhanceCtrl）：渲染停了不等于高亮要停，但卸载必须停。
  enhanceCtrl?.abort()
  detachCopy?.()
  detachLightbox?.()
  detachAnchor?.()
  detachNoteLinks?.()
  detachNoteLinks = null
  detachScroll?.()
  detachScroll = null
  // 遮罩是**追加到 body** 上的（不在本组件的 DOM 里），卸载组件不会带走它。
  // 必须显式关闭：否则切走视图 / 切到编辑态 / 路由跳走后，一个
  // `position: fixed` + z-index 1000 的黑色遮罩会一直盖在新页面上。
  closeLightbox()
  applyTaskStateOff(el.value)
})

function applyTaskStateOff(root: HTMLElement | null): void {
  if (!root) return
  for (const b of Array.from(
    root.querySelectorAll<HTMLInputElement>('.task-list-item input[type="checkbox"]'),
  )) {
    b.removeEventListener('change', onBoxChange)
  }
}

/** 供父组件（分屏同步滚动）取预览容器。 */
function rootEl(): HTMLElement | null {
  return el.value
}

defineExpose({ rootEl })
</script>

<template>
  <div class="np">
    <p v-if="warn" class="np-warn" role="status">{{ warn }}</p>
    <!--
      v-html 的内容来自渲染管线，管线已设 html:false（第 10 章 XSS 防线），
      原始 HTML 不会被解析。
    -->
    <!--
      5.14：点击图片放大由 `markdown/lightbox.ts` 的 `attachLightbox` 承担
      （事件委托挂在容器上）。**不得**再在容器上加一层 click 处理 —— 那会让
      一次点击弹出两个遮罩。
    -->
    <div ref="el" class="np-body markdown-body" :class="{ narrow: narrow }" v-html="html"></div>
  </div>
</template>

<style scoped>
.np {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  /* 画布色：正文列之外的留白（预览态的"纸边"）。见 NoteEditorView .body-main。 */
  background: var(--c-bg);
}
.np-warn {
  /*
   * 警告条自己带水平边距：它挂在滚动容器**外面**，拿不到 .np-body 的
   * 内边距。分屏态下 .split-preview 的水平内边距已取消（改由 .np-body
   * 统一提供），不补这条边距警告文字会贴到栏边缘。
   */
  margin: var(--sp-3) var(--sp-4) var(--sp-2);
  color: var(--c-muted);
  font-size: var(--fs-12);
}
.np-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  /*
   * 纸面：正文列自己是 surface（铺满态时就是整栏白，看不出接缝；
   * 舒适宽度档时两侧露出 .np 的画布色，形成纸边 —— 不加边框，见 4.6）。
   */
  background: var(--c-surface);
  /*
   * 铺满态（全屏预览 / 分屏预览）的上下左右内边距。
   *
   * 【M3.3 第三轮 UI 修正】此前**只有 .narrow 有 padding**，铺满态是 0 ——
   * 浏览器实测全屏预览下 padL/padR = 0、段落左右各 0px，文字直接贴屏幕
   * 边缘（第三轮问题 1：用户原话"没有左右内边距，文字内容直接贴边"）。
   * 行业惯例（GitHub / Notion / 各 CMS）即使内容铺满也保留 24–32px 侧向
   * 留白：长行顶到屏幕边时眼睛找不到行的终点，串行率显著上升。
   * 取 --sp-8（32px）侧向 / --sp-6（24px）上下。
   *
   * 注意内边距必须落在**滚动容器自身**（.np-body 就是滚动容器）：
   * 落在外层父元素上时，滚到底部后边距会消失（内容滚出父元素）。
   *
   * 【M3 第 4 批 · 移动优先】这里是**小屏基准值** 24/16；
   * ≥ 600px 的 32px 侧向由下方断点叠加（不再用 max-width 反向撤销）。
   */
  padding: var(--sp-6) var(--sp-4);
}
/*
 * 阅读舒适宽度（4.6：`--content-max-width` 编辑与预览共用，宽屏居中、
 * 左右留白自适应）。默认预览态必须走这一档 —— 曾因把分屏的"取消上限"
 * 当成全局默认，纯预览模式内容贴左边缘铺满，长行串行率显著上升。
 * 分屏 / 全屏两个场景由父组件传 narrow=false 铺满，不在此处特判
 * （铺满态的内边距见上方 .np-body 基础规则）。
 *
 * 【M3.3 第五轮修正】令牌已由 720 调至 800（排版学 45–75 字符区间，
 * 见 tokens.css）。侧向内边距保持 --sp-4（16px）：这一档本身就是居中
 * 窄栏，视口余量已经由 margin:auto 提供，再加大内边距只会压缩正文。
 *
 * **`width: 100%` 不能删**（第五轮实测踩坑）：`.np-body` 是 `.np`
 * （flex column）的 item，而 `margin: 0 auto` 是**交叉轴 auto margin** ——
 * 它会让 item 的交叉尺寸从"撑满容器"变成 **fit-content（内容宽）**！
 * 于是短笔记的盒子只有几十 px（实测"你好"= 64px），长笔记才涨到 800px
 * 停下——正是用户报的"宽度随内容增长，到设定宽度就停下来"。
 * 显式给 width:100% 后盒子恒为 min(容器, 800)，max-width 才重新变成
 * "上限"而不是"目标宽度"。
 */
.np-body.narrow {
  width: 100%;
  max-width: var(--content-max-width);
  margin: 0 auto;
  padding: var(--sp-6) var(--sp-4);
}
/*
 * 【M3 第 4 批 · 移动优先】铺满态的侧向内边距：**基础态取 16px**，≥ 600px 才放宽
 * 到 32px。
 *
 * 原写法是基础 32px、`max-width:600px` 里降到 16px —— 那是"桌面默认、小屏例外"。
 * 移动优先下应该是"小屏默认、大屏增强"。
 *
 * 数值理由不变：32px 是按桌面 800px 列宽配的，那时两侧留白是"正文之外的余量"；
 * 而 375px 的屏上它直接吃掉 17% 的宽度，正文只剩 311px —— 边距的舒适价值远
 * 小于被挤掉的可读宽度。16px 也是移动端正文边距的通行值（iOS HIG / Material
 * 均在 16 上下）。纵向恒为 24px：上下留白不与侧向争宽度。
 */
@media (min-width: 600px) {
  /*
   * 【M3 第 4 批 · UI 修复】**只给铺满态**（`:not(.narrow)`）。
   *
   * 4.6 的口径是两档：舒适宽度档（800px 列）每侧 16px，铺满档每侧 32px。
   * 旧写法把它加在 `.np-body` 上，于是 ≥600px 的**窄栏**也吃到了 32px ——
   * 与编辑态 `.cm-host` 的 16px 不一致，同一篇笔记在编辑 / 预览之间切换时
   * 正文左右跳动 16px；且 800 − 64 = 736px，比方案书承诺的 768px 少一行字。
   */
  .np-body:not(.narrow) {
    padding: var(--sp-6) var(--sp-8);
  }
}
</style>
