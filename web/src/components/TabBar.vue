<script setup lang="ts">
// 4.8 多标签条（M3.10 第 6 批）：打开 / 固定 / 关闭 / 拖拽排序。
//
// 形态取 VS Code / 浏览器标签条：横向一条，当前项有底部强调线，**固定项不给
// 关闭按钮**（Chrome 的固定标签同样如此，固定的意义就是"别误关"）。
// **只做桌面端**（≤1080px 隐藏，见下方媒体查询）—— 移动端屏幕宽度放不下一条
// 标签条，4.3 已为它定义了底部导航栏，两者不冲突。
//
// 4.8 规定的四件事逐条落在这里：
//   ① 拖拽调整顺序 —— HTML5 `draggable`：标签条是**桌面端**控件（移动端隐藏），
//      而 4.3.6 要求"手势一律用 Pointer Events"针对的是**触屏手势**；
//      HTML5 DnD 在触屏上不派发事件，正好与本组件"移动端不出现"一致。
//      看板卡片那种需要触屏的场景才必须自研（见 TasksView）。
//   ② 固定 —— 固定的标签不被"关闭其它"清掉；
//   ③ 关闭 —— 中键关闭（浏览器惯例）与 × 按钮两条；
//   ④ 状态存 `useTabs` + localStorage（5.16：纯本地，不进 preferences）。

import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Pin, X } from '@lucide/vue'
import ContextMenu from './ContextMenu.vue'
import {
  type Tab,
  closeAll,
  closeLeft,
  closeOthers,
  closeRight,
  closeTabAndNext,
  moveTab,
  tabs,
  tabTitle,
  togglePin,
} from '../state/tabs'

const route = useRoute()
const router = useRouter()

/**
 * 当前 uid：**路由是唯一真源**（标签条只是它的另一种呈现）。
 *
 * 用 `computed` 而不是 `ref` + `afterEach`：后者在"路由先变、回调后到"的那
 * 一拍里给出旧值，而关闭标签后的导航恰恰发生在这一拍（先改数组、再 push），
 * 用 computed 才能保证"标签条与内容区永远读同一个来源"。
 */
const currentUid = computed(() =>
  route.path.startsWith('/note/') ? route.path.slice('/note/'.length) : '',
)

/**
 * 【第二十三轮 · 标签条只在"笔记"路由出现】。
 *
 * 标签条描述的是"我打开了哪几篇笔记"，它在任务 / 看板 / 日历 / 图谱 /
 * 回收站这些**非笔记视图**里没有任何意义 —— 那些视图占的是同一个右侧容器，
 * 用户点第一栏「任务」时内容区已经换成任务列表，顶部却还挂着上一篇笔记的
 * 标签，看起来就是"两块内容各说各话"。
 *
 * 行业口径（VS Code / Obsidian / Notion）：标签条属于**编辑器这一栏**，
 * 切到其它视图时整条跟着这一栏消失，回来时再出现（打开的集合不变）。
 */
const visible = computed(() => currentUid.value !== '' && tabs.value.length > 0)

function open(t: Tab): void {
  if (t.uid === currentUid.value) return
  void router.push({ path: `/note/${t.uid}` })
}

/**
 * 关闭一个标签，并在**关的是当前这一篇**时把正文一起切走。
 *
 * 激活顺序取行业口径（详见 `closeTabAndNext`）：右邻 → 左邻 → 空态。
 * 关的是**非当前**标签时不动路由 —— 用户正在看的那篇不该被别人的关闭动作换掉。
 */
function closeAndActivate(uid: string): void {
  const wasCurrent = uid === currentUid.value
  const next = closeTabAndNext(uid)
  if (!wasCurrent) return
  void router.push(next ? { path: `/note/${next}` } : { path: '/' })
}

/** 拖拽排序：记录起止下标，落下时整体移动一次。 */
const dragFrom = ref(-1)
const dragOver = ref(-1)

function onDragStart(i: number): void {
  dragFrom.value = i
}
function onDragEnter(i: number): void {
  dragOver.value = i
}
function onDragEnd(): void {
  const from = dragFrom.value
  const to = dragOver.value
  dragFrom.value = -1
  dragOver.value = -1
  if (from >= 0 && to >= 0) moveTab(from, to)
}

/*
 * 【第二十四轮 · 标签右键菜单】
 *
 * 4.8 只规定了 × 与"关闭其它"，而**批量关闭**是浏览器标签条用了二十年的
 * 操作：Chrome / Edge / Firefox 的右键菜单都给"关闭右侧标签"（Firefox 还有
 * "关闭左侧"），VS Code 另有"关闭已保存 / 全部关闭 / 关闭其它"。
 *
 * 缺了它们，用户想"留下左边三篇、清掉右边七篇"只能逐条点 × —— 八次点击做
 * 一件一次点击就能完成的事，且中途点错没有撤销。
 *
 * 菜单项的顺序按浏览器的惯例排：单条关闭 → 关闭其它 → 关闭右侧 → 关闭左侧
 * → 全部关闭 → 固定。把**破坏性越大**的放越后面，是各家长久一致的取舍。
 *
 * 只有一条标签时，"关闭右侧 / 左侧 / 其它 / 全部"都没有意义 —— 全部隐藏，
 * 不渲染点了没反应的假入口（4.1 第 5 条：不给出不可用的入口）。
 */
const menu = ref<{ open: boolean; x: number; y: number; uid: string }>({
  open: false,
  x: 0,
  y: 0,
  uid: '',
})

const menuItems = computed<{ key: string; text: string; danger?: boolean }[]>(() => {
  const t = tabs.value.find((x) => x.uid === menu.value.uid)
  const single = tabs.value.length <= 1
  const out: { key: string; text: string; danger?: boolean }[] = [{ key: 'close', text: '关闭' }]
  if (!single) {
    out.push(
      { key: 'others', text: '关闭其它' },
      { key: 'right', text: '关闭右侧标签' },
      { key: 'left', text: '关闭左侧标签' },
      { key: 'all', text: '全部关闭', danger: true },
    )
  }
  out.push({ key: 'pin', text: t?.pinned ? '取消固定' : '固定标签' })
  return out
})

function onContextMenu(e: MouseEvent, uid: string): void {
  e.preventDefault()
  menu.value = { open: true, x: e.clientX, y: e.clientY, uid }
}

/**
 * 菜单动作。方向性关闭**可能关掉当前这一篇**（例如"关闭右侧"而当前就在右侧），
 * 那时必须按 `closeTabAndNext` 的口径把正文切走，其余情况当前不动。
 */
function onMenuSelect(key: string): void {
  const uid = menu.value.uid
  if (!uid) return
  let next = ''
  let currentChanged = false
  switch (key) {
    case 'close':
      currentChanged = uid === currentUid.value
      next = closeTabAndNext(uid)
      break
    case 'others':
      closeOthers(uid)
      // "关闭其它"以被右键的那条为保留项：把正文也切到它上面（浏览器同口径：
      // 右键菜单里的"关闭其它"之后，被右键那条成为当前）。
      currentChanged = true
      next = uid
      break
    case 'right':
      next = closeRight(uid, currentUid.value)
      currentChanged = next !== ''
      break
    case 'left':
      next = closeLeft(uid, currentUid.value)
      currentChanged = next !== ''
      break
    case 'all': {
      /*
       * 【第二十四轮】"全部关闭"要把当前这篇**也**关掉（除非它被固定），
       * 此时必须导航去空态 —— 而 `closeAll` 的返回值分不清"没关掉当前"
       * （当前是固定项，返回 ''）与"全关光了"（同样返回 ''）。故先在调用前
       * 记下当前这项会不会被保留：不保留 ⇒ 当前已不在 ⇒ 必须 push('/')。
       * 少了这一条，用户点"全部关闭"后标签条空了、正文却还停在刚关掉的那篇上
       * （与第二十三轮"关闭标签不动路由"是同一类不同步）。
       */
      const currentKept = tabs.value.some((t) => t.uid === currentUid.value && t.pinned)
      next = closeAll(currentUid.value)
      currentChanged = !currentKept
      break
    }
    case 'pin':
      togglePin(uid)
      return
    default:
      return
  }
  if (currentChanged) {
    void router.push(next ? { path: `/note/${next}` } : { path: '/' })
  }
}
</script>

<template>
  <!--
    ① 标签为空时不渲染：一条空的横条会永久占掉一条高度，而"只打开一篇"是常态。
    ② 【第二十三轮】**非笔记路由一律不渲染**：任务 / 日历 / 图谱等视图占用同一个
       右侧容器，那里没有"打开了哪几篇笔记"这回事（见 script 里 `visible` 的说明）。
       用 `v-if` 而不是 CSS 隐藏：藏在 DOM 里的标签条仍会被读屏按 tablist 播报，
       而它此刻与屏幕上的内容毫无关系。
  -->
  <div v-if="visible" class="tb" role="tablist" aria-label="已打开的笔记">
    <div
      v-for="(t, i) in tabs"
      :key="t.uid"
      class="tb-item"
      :class="{
        'is-on': t.uid === currentUid,
        'is-drag': dragOver === i && dragFrom !== i,
      }"
      role="tab"
      :aria-selected="t.uid === currentUid ? 'true' : 'false'"
      tabindex="0"
      draggable="true"
      @click="open(t)"
      @keydown.enter.prevent="open(t)"
      @keydown.space.prevent="open(t)"
      @dragstart="onDragStart(i)"
      @dragenter="onDragEnter(i)"
      @dragend="onDragEnd"
      @dragover.prevent
      @auxclick.middle.prevent="closeAndActivate(t.uid)"
      @contextmenu="onContextMenu($event, t.uid)"
    >
      <!--
        4.13 键盘可达：标签条是 `div` 而非 `button`（内部还嵌着两个按钮，
        按钮不能嵌套按钮），故必须显式给 `tabindex="0"` + Enter/Space 激活，
        否则它整个缺席键盘 Tab 序列 —— 只有里面的 × 能按到，"切换标签"这件
        主事反而只能靠鼠标。

        这里**不采用** WAI-ARIA 的 roving tabindex（只让当前项可 Tab、
        其余靠方向键）：那条模式要求同时实现 ←/→ 与 Home/End，而我们没有
        `tabpanel` 语义（标签切换的是整个视图容器，不是一块面板），
        半套实现比全套更糟。全部可 Tab 是 4.13 明文那条口径。
      -->
      <!--
        【第二十二轮审查修正 · 4.8「固定」】

        原实现把固定按钮写成 `v-if="t.pinned"` —— **只有已固定的标签才有
        固定按钮**，于是未固定的标签**没有任何固定入口**，"支持固定"这条
        永远用不出来（`togglePin` 只在取消方向可达）。这是典型的"控件存在、
        入口缺失"：源码里能搜到 pin，界面上点不到。

        改法取浏览器 / 编辑器标签条的通行做法（Chrome、Edge、VS Code）：
          · 未固定 → 固定按钮**常驻 DOM、默认淡出**，悬停或键盘聚焦才显形；
            常驻而不是 `v-if`，因为它必须留在 Tab 序列里（4.13：键盘可达）；
          · 已固定 → 图标转强调色（`aria-pressed=true`），并且**隐藏 ×**
            （Chrome 的固定标签同样没有关闭按钮）—— 固定的意义就是"别误关"。
      -->
      <button
        type="button"
        class="tb-pin"
        :class="{ 'is-pinned': t.pinned }"
        :aria-pressed="t.pinned ? 'true' : 'false'"
        :aria-label="t.pinned ? `取消固定 ${tabTitle(t)}` : `固定 ${tabTitle(t)}`"
        :title="t.pinned ? '取消固定' : '固定（关闭其它时保留）'"
        @click.stop="togglePin(t.uid)"
      >
        <Pin :size="12" />
      </button>
      <span class="tb-text">{{ tabTitle(t) }}</span>
      <!-- 已固定的标签不给关闭按钮：见上方说明。 -->
      <button
        v-if="!t.pinned"
        type="button"
        class="tb-x"
        :aria-label="`关闭 ${tabTitle(t)}`"
        title="关闭（中键亦可）"
        @click.stop="closeAndActivate(t.uid)"
      >
        <X :size="12" />
      </button>
    </div>
    <!--
      【第四十五轮】**删掉常驻的「关闭其它」按钮**，只保留右键菜单里的那一项。

      原来的实现照 4.8 的字面意思，在标签条最右挂了一个文字按钮（`margin-left:
      auto`）。用户实测后问"这个按钮有存在的必要吗" —— 逐条查下来是**没有必要，
      而且有害**：

        · **行业里没有这个形态**。Chrome / Edge / Firefox 的标签条只有 ×，
          "关闭其他标签页"在右键菜单；VS Code 是右键 + 命令面板；Obsidian、
          Joplin 同样只在右键菜单。常驻按钮一处都没有；
        · **它在溢出容器里**。`overflow-x: auto` + `margin-left: auto` 意味着
          标签多到需要横向滚动时，这个按钮正好被推到**滚出可视区的那一侧** ——
          它存在的唯一理由是"标签太多"，而标签一多它就点不到了；
        · **误触代价不对称**。它紧邻当前标签的 ×，点歪一次清掉一堆标签且无法撤销；
        · **右键菜单已经更完整**：关闭 / 关闭其它 / 关闭右侧标签 / 关闭左侧标签 /
          全部关闭 / 固定标签，且保留固定项的语义一致。两个入口做同一件事，
          其中一个还更弱，就是冗余。

      **不要加回来**。判据见 check_p 的 P191（反向断言）与 acc-uifix 的标签条组。
    -->
    <!--
      右键菜单（4.4.3.1：桌面端必须有等价入口）。菜单本身 Teleport 到 body，
      故放在标签条内部也不会被标签条的 `overflow-x: auto` 裁掉。
    -->
    <ContextMenu
      :open="menu.open"
      :x="menu.x"
      :y="menu.y"
      :items="menuItems"
      @select="onMenuSelect"
      @close="menu.open = false"
    />
  </div>
</template>

<style scoped>
/*
 * 基础态 = **隐藏**（4.1 移动优先：基础样式是最小屏，断点只做增强）。
 *
 * 原来这里写的是 `@media (max-width: 1080px) { display: none }` —— 那是
 * 桌面优先的写法，直接违反 4.1 第 1 条，且与 AppShell 的 `min-width: 1081px`
 * 在 1080 这一像素上给出相反答案。改法与 AppShell 完全一致。
 */
.tb {
  display: none;
  align-items: stretch;
  gap: 2px;
  flex: 0 0 auto;
  /*
   * 4.5：按钮最小高度取令牌 `--tap-min`（桌面档 = 36px，原为 34，低于下限）。
   * 标签条只出现在 ≥1081px，故实际解析为桌面档；写成令牌是为了**不再有
   * 第二个硬编码数字**（4.5 的档位只在 tokens.css 里定义一次）。
   */
  height: var(--tap-min);
  padding: 0 8px;
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface-2);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}
/* 4.2：Desktop（> 1080px）才显示标签条。 */
@media (min-width: 1081px) {
  .tb {
    display: flex;
  }
}
.tb::-webkit-scrollbar {
  height: 0;
}
.tb-item {
  display: flex;
  align-items: center;
  gap: 4px;
  flex: 0 0 auto;
  max-width: 200px;
  padding: 0 6px 0 10px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  border-right: 1px solid var(--c-border);
  cursor: pointer;
  /* 拖拽排序期间不要触发浏览器的文本选中 */
  user-select: none;
}
.tb-item:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.tb-item.is-on {
  color: var(--c-text);
  background: var(--c-bg);
  box-shadow: inset 0 -2px 0 var(--c-accent);
}
.tb-item.is-drag {
  box-shadow: inset 2px 0 0 var(--c-accent);
}
.tb-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/*
 * 4.5：**图标按钮**最小尺寸取令牌 `--tap-min`（桌面档 36×36）。
 *
 * 原为 18×18 —— 只有下限的一半。改成与标签条等高之后，悬停底色是一块齐高的
 * 圆角块（Edge / Chrome 的标签关闭按钮就是这个形态），图标本身仍是 12px，
 * 视觉密度没有变化，只是命中区域合规。
 */
.tb-pin,
.tb-x {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.tb-pin:hover,
.tb-x:hover {
  background: var(--c-border);
  color: var(--c-text);
}
/*
 * 未固定的标签：固定按钮**淡出但不移出可达树**。
 * 用 `opacity` 而不是 `display:none` / `visibility:hidden` —— 后两者会把它
 * 从 Tab 序列里摘掉，键盘用户就再也固定不了任何标签（同一个 bug 换个形态）。
 */
.tb-pin {
  opacity: 0;
  transition: opacity var(--transition);
}
.tb-item:hover .tb-pin,
.tb-item:focus-within .tb-pin,
.tb-pin.is-pinned {
  opacity: 1;
}
/* 已固定：强调色，与未固定态形成一眼可辨的差别。 */
.tb-pin.is-pinned {
  color: var(--c-accent);
}
</style>
