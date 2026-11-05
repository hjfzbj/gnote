<script setup lang="ts">
// 5.13「快捷操作菜单」+ 4.4.3.1「编辑器选区」右键菜单。
//
// 【第 15 章审查补录 · M3.3 第 3 批】5.13 表里有三项标了里程碑（命令面板
// → M3.10、表格增强 → M4、草稿恢复 → M3.3），**其余各项没有任何子阶段认领**，
// 快捷操作菜单即为其中之一。它随编辑器本体落地（选区变化是编辑器才有的事件），
// 故补入 M3.3。
//
// 4.4.3.1 明文：编辑器选区的右键菜单**复用本组件**，不另写一套。因此本组件
// 同时服务两个触发方式：有选区时自动浮起（5.13），选区内右键时同位置弹出。
//
// 按钮**只复用 editor/commands.ts 已定义的命令**，不新增渲染逻辑（4.4.2.2）。

import { computed, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import {
  Bold,
  ClipboardPaste,
  Code,
  Copy,
  Heading2,
  Highlighter,
  Italic,
  Link,
  Scissors,
  SquareSplitVertical,
  Strikethrough,
} from '@lucide/vue'
import type { EditorView } from '@codemirror/view'
import { runCommand, type CommandName } from '../editor/commands'
import { copyText } from '../ui/clipboard'
import { pushToast } from '../ui/toast'

const props = defineProps<{
  /** 编辑器实例：命令直接作用于它（组件不复制正文，避免两份真源）。 */
  view: EditorView | null
  /** 是否有选区（由编辑器 updateListener 计算后传入）。 */
  hasSelection: boolean
  /** 选区在视口中的位置（右键触发时同样有效）。 */
  rect: { top: number; left: number; bottom: number } | null
  /** 右键触发：即便选区未变化也要显示。 */
  forced?: boolean
  /** 只读（回收站）：拆分是写操作，不给入口（4.10：只读态不提供任何编辑入口）。 */
  readOnly?: boolean
}>()

/**
 * 选区格式命令（5.13 的六项 + 删除线）。
 *
 * 【第二十九轮 · 控件层】原来是 B / I / H / 🔗 / <> / H2 六个**字符**按钮：
 *   · 字号 12、按钮 36×36，字符在盒子里显得又小又散；
 *   · 🔗 是 emoji —— 与全站 lucide 线性图标不是一套语言，深浅主题下还会
 *     自带彩色（在纸白主题里是一块突兀的蓝）。
 * 改为 16px lucide 图标 + `title`/`aria-label`（图标本身 aria-hidden，
 * 与工具栏同一口径），可读性由形状承担，尺寸回归 4.6 的主档。
 *
 * 【第十六轮 · 行业对齐】补 `strike`（删除线 `~~`）：
 *   · Notion 选中文字的浮动菜单、Word 的 Mini Toolbar、Google Docs 的浮动
 *     工具条、Typora 的选区右键菜单**全部**包含删除线；它是"加粗/斜体/删除线"
 *     这组最基础的行内三态之一，少一项就是行业口径上的功能缺失；
 *   · 本项目顶部工具栏本来就有删除线（4.4.2 加粗组四件套），
 *     `editor/commands.ts` 的 `strike` 命令也早已实现 —— 只是选区浮层漏接，
 *     属于"能力已有、入口漏给"，不需要新增任何渲染逻辑。
 *
 * 【不提供的两项与理由】下划线 / 文字颜色：CommonMark 没有下划线语法，
 * 富文本颜色也无法无损落到 Markdown 源码；Typora / Obsidian 这类**源码型**
 * Markdown 编辑器同样不提供。它们属于 Word / Google Docs（富文本文档）的语汇，
 * 不是本项目同类产品的口径。
 */
const BUTTONS: { name: CommandName; text: string; title: string; icon: Component }[] = [
  { name: 'bold', text: '加粗', title: '加粗', icon: Bold },
  { name: 'italic', text: '斜体', title: '斜体', icon: Italic },
  { name: 'strike', text: '删除线', title: '删除线', icon: Strikethrough },
  { name: 'highlight', text: '高亮', title: '高亮', icon: Highlighter },
  { name: 'link', text: '链接', title: '链接', icon: Link },
  { name: 'inlineCode', text: '行内代码', title: '行内代码', icon: Code },
  { name: 'heading2', text: '二级标题', title: '二级标题', icon: Heading2 },
]

const el = ref<HTMLElement | null>(null)
const visible = computed(() => !!props.view && !!props.rect && (props.hasSelection || !!props.forced))

/**
 * 【第十六轮 · 修真实缺陷】浮层实际尺寸必须由**响应式 ref** 持有。
 *
 * 旧实现在 `style` computed 里直接读 `el.value?.offsetWidth`，然后 `watch(visible)`
 * 里 `requestAnimationFrame(() => void el.value?.offsetWidth)` 想"下一帧校正一次"——
 * 但那只是**读一次 DOM**，没有写任何响应式状态，computed 永远不会因此失效。
 * 首次显示时 `el.value` 还是 null，于是**整个可见期间**都拿兜底的 220×32 在算
 * 夹取：补了删除线 / 粘贴后实际宽度接近 480px，贴视口右缘选中文字时浮层右半截
 * 会被裁掉。这类"注释说修了、代码其实什么都没做"的静默失效最难发现。
 *
 * 现在测量写进 ref → computed 依赖它 → 重算真的发生；resize 会让浮层换行、
 * 高度变化，故 resize 也重测一次（不重测垂直夹取就会用旧高度算偏）。
 */
const boxW = ref(0)
const boxH = ref(0)
function measure(): void {
  const node = el.value
  if (!node) return
  boxW.value = node.offsetWidth
  boxH.value = node.offsetHeight
}
watch(visible, (v) => {
  if (v) requestAnimationFrame(measure)
})
onMounted(() => window.addEventListener('resize', measure))
onBeforeUnmount(() => window.removeEventListener('resize', measure))

/**
 * 定位：优先**浮在选区上方**（5.13），上方空间不足时落到下方。
 * 贴边时做水平夹取 —— 被视口裁掉一半的工具栏等于没有。
 */
const style = computed(() => {
  const r = props.rect
  if (!r) return {}
  const width = boxW.value || 220
  const height = boxH.value || 32
  /*
   * 水平夹取：贴边时不能把工具栏推出视口 —— 被裁掉一半的工具栏等于没有。
   */
  const left = Math.min(Math.max(8, r.left), Math.max(8, window.innerWidth - width - 8))
  /*
   * 【M3 第 4 批 · 响应式 · 第五轮】补**垂直夹取**。
   *
   * 原逻辑只判"上方放得下就放上方，否则放下方"，但**没有判下方放不放得下**。
   * 在长文末尾选中文字时 `r.bottom` 已经接近视口底部，`r.bottom + 8` 会把
   * 工具栏推到屏幕外 —— 用户选中文字后**看不到任何工具栏**，只会以为这个功能
   * 没做（且它不像"按钮变灰"那样有可见线索，属于静默失效）。
   * 手机上更容易触发：可视高度小、软键盘又占掉一截。
   *
   * 下方放不下时回落到上方（此时上方必然放得下 —— 若两边都放不下，说明视口
   * 比工具栏还高，取 8px 顶边至少保证它可见）。
   */
  const above = r.top - height - 8
  const below = r.bottom + 8
  const top =
    above >= 8
      ? above
      : below + height + 8 <= window.innerHeight
        ? below
        : Math.max(8, window.innerHeight - height - 8)
  return { left: `${left}px`, top: `${top}px` }
})

/*
 * 【第 15 章第六轮审查补录 · 5.2「笔记重组（拆分）」】
 *
 * 5.2 表格：拆分 = 前端取编辑器选区 → `POST /api/notes`（新笔记 content = 选区
 * 文本）→ `PUT /api/notes/:uid`（原笔记移除该段）。**不新增后端端点**。
 *
 * 入口放在**选区菜单**而不是标题栏「⋯」：拆分的前提就是"有一段选区"，
 * 放在别处要么禁用态常显、要么用户找不到为什么点不动。
 *
 * 本组件**不直接调 API**：它只负责"用户点了拆分 + 当前有选区"这个信号，
 * 真正的两次保存与失败分支由编辑器页处理（组件不持有 uid / version / 路由）。
 */
const emit = defineEmits<{ (e: 'split'): void }>()

function apply(name: CommandName): void {
  if (!props.view) return
  runCommand(props.view, name)
  props.view.focus()
}

// ── 4.4.3.1：编辑器选区菜单除格式化命令外，还要有「复制 / 剪切 / 粘贴」──
//
// 【第 15 章第二轮审查补录 · M3.5 第 4 批】4.4.3.1 的表格写明：编辑器选区 =
// "复用 5.13 的快捷操作菜单（加粗 / 斜体 / 高亮 / 链接 / 行内代码 / 标题）
// **+ 复制 / 剪贴**"。第一轮补录只做了六项格式化，复制 / 剪贴漏了 ——
// 而右键菜单里没有复制，是桌面端最容易被立刻发现的一类缺失（用户的第一反应
// 就是右键复制）。
//
// 这两项**不走 editor/commands.ts**：命令表是"改变文档内容"的语义，复制不改
// 文档、剪贴还要动剪贴板，混进命令表会让"所有命令都进撤销栈"这条口径出现例外。
//
// 【第十六轮 · 两处修正】
//   · **术语**："剪贴"是 clipboard / 剪贴板 / 剪贴画，Cut 的中文是「**剪切**」。
//     规格书 4.4.3.1 里那处是笔误，菜单文案不能跟着把行业术语写错。
//   · **补粘贴**：本组件在选区内右键时 `preventDefault()` 屏蔽了浏览器原生菜单
//     （见 NoteEditorView 的 contextmenu 扩展），用户因此失去原生的「粘贴」入口。
//     桌面端选区菜单的复制 / 剪切 / 粘贴三件套是 Word / Google Docs / Notion /
//     Typora 的共同口径，缺一项就是功能倒退。
const canPaste =
  typeof navigator !== 'undefined' && typeof navigator.clipboard?.readText === 'function'

async function copySelection(): Promise<void> {
  const v = props.view
  if (!v) return
  const { from, to } = v.state.selection.main
  if (from === to) return
  const text = v.state.sliceDoc(from, to)
  // 走共享降级链（clipboard → execCommand）。此前直接调 `navigator.clipboard`
  // 在局域网 HTTP（非安全上下文）下 clipboard 整个不存在，复制**静默失效**：
  // execCommand 不受安全上下文限制，这条兜底在这里才是真正能用的那条。
  const ok = await copyText(text)
  v.focus()
  if (!ok) pushToast('复制失败，请检查浏览器剪贴板权限', 'error')
}

async function cutSelection(): Promise<void> {
  const v = props.view
  if (!v) return
  const { from, to } = v.state.selection.main
  if (from === to) return
  const text = v.state.sliceDoc(from, to)
  const ok = await copyText(text)
  if (!ok) {
    v.focus()
    pushToast('复制失败，未删除选区', 'error')
    return
  }
  // 剪切 = 复制 + 删除。删在复制**成功之后**：先删再复制，一旦复制失败
  // 选区内容就没了（且这一步会进撤销栈，Ctrl+Z 可回退，但用户不一定知道）。
  v.dispatch({ changes: { from, to, insert: '' } })
  v.focus()
}

/**
 * 粘贴：替换当前选区，光标落在插入内容之后。
 *
 * `readText()` 只在安全上下文 + 已授权时可用，`execCommand('paste')` 又被现代
 * 浏览器禁用，没有等效降级链 —— 所以按**能力检测**决定是否给入口（不给一个
 * 点了永远没反应的假按钮，4.10 同口径）：不可用时菜单少一项，但 CodeMirror
 * 的 Ctrl/⌘+V 始终可用，不会真的失去粘贴能力。
 */
async function pasteSelection(): Promise<void> {
  const v = props.view
  if (!v || !canPaste) return
  let text = ''
  try {
    text = await navigator.clipboard.readText()
  } catch {
    text = ''
  }
  if (!text) {
    v.focus()
    pushToast('无法读取剪贴板，请用 Ctrl/⌘+V 粘贴', 'error')
    return
  }
  const { from, to } = v.state.selection.main
  v.dispatch({
    changes: { from, to, insert: text },
    selection: { anchor: from + text.length },
  })
  v.focus()
}
</script>

<template>
  <!--
    【M3 第 4 批 · UI 修复】Teleport 到 body：选区浮层被"第三栏的 transform"推偏了。
    *
    * 桌面端第三栏是 `transform: translateX(var(--rail-shift))` 的固定画布
    * （4.14.4：折叠只平移、不重排）。而**变换后的祖先会篡夺 `position: fixed`
    * 的包含块** —— 本组件的 `position: fixed; left/top` 于是按第三栏盒子解析，
    * 盒子左缘在 x = rail（全展开时 560px），浮层整体右移 560px。
    * 表现与用户实测完全吻合："三栏都呈现时快捷菜单被推向右边；只有第一、第二栏
    * 都折叠（rail-shift = 0）时才正常"。
    *
    * Teleport 到 body 后它不再是任何变换元素的后代，`coordsAtPos()` 给出的
    * 视口坐标语义正好对上 —— 与 ContextMenu / ConfirmDialog 同一条既有惯例。
    -->
  <Teleport to="body">
  <div v-if="visible" ref="el" class="ft" :style="style" role="toolbar" aria-label="快捷操作">
    <button
      v-for="b in BUTTONS"
      :key="b.name"
      class="ft-btn ft-icon"
      type="button"
      :title="b.title"
      :aria-label="b.title"
      @mousedown.prevent="apply(b.name)"
    >
      <component :is="b.icon" :size="16" aria-hidden="true" />
    </button>
    <!-- 4.4.3.1：与格式化命令分隔开 —— 前者改格式，后者动剪贴板。 -->
    <span class="ft-sep" aria-hidden="true"></span>
    <button class="ft-btn" type="button" title="复制" aria-label="复制" @mousedown.prevent="copySelection()">
      <Copy :size="16" aria-hidden="true" /><span>复制</span>
    </button>
    <button class="ft-btn" type="button" title="剪切" aria-label="剪切" @mousedown.prevent="cutSelection()">
      <Scissors :size="16" aria-hidden="true" /><span>剪切</span>
    </button>
    <button
      v-if="canPaste"
      class="ft-btn"
      type="button"
      title="粘贴"
      aria-label="粘贴"
      @mousedown.prevent="pasteSelection()"
    >
      <ClipboardPaste :size="16" aria-hidden="true" /><span>粘贴</span>
    </button>
    <!--
      与剪贴隔开：前两组改的是格式与剪贴板，拆分是**笔记级**写操作。
      只读态整项移除（置灰仍会让人去找"为什么不能点"，4.10 同口径）。
    -->
    <template v-if="!readOnly">
      <span class="ft-sep" aria-hidden="true"></span>
      <button
        class="ft-btn"
        type="button"
        title="将选中段落拆分为新笔记"
        aria-label="将选中段落拆分为新笔记"
        @mousedown.prevent="emit('split')"
      >
        <SquareSplitVertical :size="16" aria-hidden="true" /><span>拆分</span>
      </button>
    </template>
  </div>
  </Teleport>
</template>

<style scoped>
/*
 * 选区浮层的密度口径（第二十九轮）：
 *   · 容器 padding 4px、按钮高 36（4.5 的桌面下限，不缩）、图标 16；
 *   · 文字型按钮 14px（原 12px 在 36px 高按钮里明显偏小），左右 10px；
 *   · 圆角 8 / 阴影取 `--shadow-2` —— 浮层必须与背景拉开层级（4.6 只把阴影
 *     留给浮层），原来写死的 `0 4px 14px` 在深色主题下是一团黑。
 *   · 分组线 16px 高，与 36px 按钮居中对齐。
 */
.ft {
  position: fixed;
  z-index: 350;
  display: flex;
  align-items: center;
  gap: 2px;
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-2);
  /*
   * 【第十六轮 · 响应式】补删除线 / 粘贴后一行接近 480px：手机上（375px）
   * 旧代码只做水平夹取、不限宽，浮层右侧一截必然被视口裁掉，而且被裁的
   * 恰好是"剪切 / 粘贴 / 拆分"这几项 —— 用户会以为功能没做。
   *
   * 行业口径（Notion / Google Docs 的选区工具条）在窄容器里是**换行**而不是
   * 横向滚动：滚动条会把后半组藏起来，换行则所有动作一屏可见。换行后高度
   * 变化由 `measure()` 实测写进 boxH，垂直夹取仍按真实高度算，不会砸到选区上。
   */
  max-width: calc(100vw - 16px);
  flex-wrap: wrap;
}
.ft-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  border: 0;
  background: transparent;
  color: var(--c-text);
  border-radius: var(--radius-xs);
  height: var(--tap-min);
  min-width: var(--tap-min);
  padding: 0 10px;
  font-size: var(--fs-14);
  line-height: 1.4;
  white-space: nowrap;
  cursor: pointer;
}
.ft-icon {
  padding: 0;
}
.ft-btn:hover {
  background: var(--c-hover);
}
.ft-btn:active {
  background: var(--c-surface-2);
}
/* 4.4.3.1：格式化命令与剪贴板动作之间的分组线。 */
.ft-sep {
  flex: 0 0 auto;
  width: 1px;
  height: 16px;
  margin: 0 var(--sp-1);
  background: var(--c-border);
}

</style>
