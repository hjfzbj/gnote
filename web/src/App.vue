<script setup lang="ts">
// M3.1：应用根组件。
//
// 替换 M0 的占位组件（11.1：真实前端产物替换 M2.0 的占位 index.html 内容）。
//
// **根组件只做两件事**：渲染当前路由、承载全局挂载点。
//
// M3.3 新增两个全局挂载，二者都必须在**根级**而非某个页面内：
//   · 4.12 连接状态条 —— 在全部页面显示，不随编辑器关闭而消失；
//   · 5.17.5 离开页面三道拦截 —— 注册范围写死为"outbox 非空"，与当前处于哪个
//     页面无关。用户完全可能在"编辑 → 断网 → 切到列表页 → 关闭标签"这条路径上
//     丢内容，而列表页没有状态栏。
//
// 【第 4 批】新增第三个全局挂载：4.10 的 **`Ctrl+K` 搜索面板**。它同样必须是
// 根级的 —— 4.10 写死"桌面端入口 = `Ctrl+K` 模态框（覆盖全屏，**不占栏**）"，
// 而"栏"只存在于列表页/编辑器页；挂在任何页面内都会让"在设置页按 Ctrl+K"
// 变成无反应。
//
// 【第 6 批】再增两个全局挂载，理由与搜索面板**完全相同**：它们的触发键位
// （`Ctrl+P` / `Ctrl+/`）必须在任何页面都能按出，包括那些没有工具栏、没有
// 侧边栏的页面（登录页除外，但那由路由守卫保证，不被快捷键覆盖）：
//   · 5.13 **命令面板**（`Ctrl+P`）；
//   · 5.13 **快捷键参考**（`Ctrl+/`，含自定义）。
// 同时本组件成为**全局键位的派发点**：14 个动作里属于"应用级"的那几个
// （命令面板 / 快捷键参考 / 搜索 / 导航前进后退）在这里落到具体动作上，
// 编辑器内的四个由 NoteEditorView 自己接。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import ConnectionBar from './components/ConnectionBar.vue'
import SearchPanel from './components/SearchPanel.vue'
import CommandPalette from './components/CommandPalette.vue'
import ShortcutsDialog from './components/ShortcutsDialog.vue'
import MobileTabBar from './components/MobileTabBar.vue'
import ConflictDialog from './components/ConflictDialog.vue'
import { bindingFor, matches } from './composables/useKeybindings'
import { back as navBack, forward as navForward } from './state/navHistory'
import { type SyncStatus, subscribe, startNetworkSignals, setHandlers } from './sync/connection'
import { installLifecycle } from './sync/lifecycle'
import * as save from './sync/save'
import * as outbox from './sync/outbox'
import { type ConflictPayload } from './sync/save'
import { type ToastItem, subscribeToasts, dismissToast, pushToast } from './ui/toast'
import { copyContent, downloadMarkdown } from './sync/backup'

const router = useRouter()
const route = useRoute()

/**
 * 【第五十二轮】底部导航栏的显示条件。
 *
 * 判据只有一条：**这个页面有没有"底栏要去的地方"**。
 *
 *   · 登录 / 首次设置 / 修改密码：都还没有导航上下文，底栏的五个位置里
 *     "列表/任务"会被路由守卫弹回来、"菜单"没有外壳可开 —— 全是死键。
 *     用户实测反馈的第一条就是"登录页面底下就已经有一排按钮"。
 *   · 打印页（`/print/:uid`）：产物是一份文档，不是应用界面。
 *   · **笔记详情页（`/note/:uid`）**：下钻到内容 = 全屏。这是移动端的行业口径
 *     （Apple Notes / Notion / Bear / 语雀在详情页都收起 tab bar），也是
 *     原先"App 底栏 101px + 编辑器操作栏 56px 叠成 156px"的解法。
 *
 * 其余页面（列表 / 任务 / 收藏 / 回收站 / 标签 / 图谱 …）都保留 —— 它们是
 * 平级的一级视图，底栏是回到列表的**唯一常驻入口**（要打开侧栏抽屉才能回，
 * 多一步）。
 */
const showTabBar = computed(() => {
  const p = route.path
  if (p === '/login' || p === '/setup' || p === '/change-password') return false
  if (p.startsWith('/print/')) return false
  if (p.startsWith('/note/')) return false
  return true
})

const status = ref<SyncStatus>({ state: 'synced', reason: null, pending: 0, attempt: 0 })
const conflict = ref<ConflictPayload | null>(null)
const toasts = ref<ToastItem[]>([])
const escalateMsg = ref('')

// ── 4.12 + 4.13：升级告警模态的焦点进入与归还 ──────────────────────────
//
// 【第四轮代码审查补录】5.17.7 的这条告警是**模态**（4.12 规范），此前只有
// `Esc` 与点遮罩关闭，没有焦点管理：打开后键盘用户 Tab 不到"我知道了"，
// 关闭后焦点丢失。4.13 明写"模态框焦点不逃逸（`Esc` 关闭并归还焦点）"。
//
// 焦点默认落在"我知道了"（.esc-btn 第一项）而不是"复制正文"：这条告警的
// 目的是"告知"，不是催促备份 —— 直接把焦点放在备份按钮上会诱导用户每次
// 都做一次无谓的导出。备份两个按钮留在可见位置，需要时再 Tab 过去。
const escBox = ref<HTMLElement | null>(null)
let escPrevFocus: HTMLElement | null = null

watch(escalateMsg, (v) => {
  if (v) {
    escPrevFocus = document.activeElement as HTMLElement | null
    requestAnimationFrame(() => {
      const first = escBox.value?.querySelector<HTMLElement>('.esc-btn')
      ;(first ?? escBox.value)?.focus()
    })
  } else if (escPrevFocus) {
    escPrevFocus.focus?.()
    escPrevFocus = null
  }
})
/**
 * 4.10：`Ctrl+K` 搜索面板。
 *
 * 用 `v-if` 而不是 `v-show`：面板每次打开都要重新聚焦输入框、重新取一次
 * 列表上下文（`listContext`），藏在 DOM 里只会让这些"打开时该做的事"变成
 * 需要额外清理的状态。
 */
const searchOpen = ref(false)
/** 5.13 命令面板（`Ctrl+P`）。 */
const commandOpen = ref(false)
/** 5.13 快捷键参考面板（`Ctrl+/`）。 */
const shortcutsOpen = ref(false)

let unsubStatus: (() => void) | null = null
let unLifecycle: (() => void) | null = null
let unsubToast: (() => void) | null = null

/**
 * 全局键位派发。
 *
 * 【为什么不用"每个动作一个 if"】14 个动作里属于应用级的只有 4 个，但
 * **键位是可自定义的** —— 硬编码 `Ctrl+K` 会让用户改了键位之后按新键没反应、
 * 按旧键（已被别人占用）反而触发。故一律走 `bindingFor(id)` 取当前生效值，
 * 与参考面板、设置页显示的是同一个函数。
 *
 * `Ctrl+P` 必须 `preventDefault`：它原本是浏览器打印，不拦的话命令面板与
 * 打印对话框会同时出现（4.7 已把这个连带后果写死）。
 */
function onShortcut(e: KeyboardEvent): void {
  if (matches(bindingFor('search'), e)) {
    e.preventDefault()
    searchOpen.value = true
    return
  }
  if (matches(bindingFor('commandPalette'), e)) {
    e.preventDefault()
    commandOpen.value = true
    return
  }
  if (matches(bindingFor('showShortcuts'), e)) {
    e.preventDefault()
    shortcutsOpen.value = true
    return
  }
  // 4.8 导航栈：与浏览器后退键分开（5.13.1 明文），故单独两个动作。
  if (matches(bindingFor('navBack'), e)) {
    e.preventDefault()
    navBack()
    return
  }
  if (matches(bindingFor('navForward'), e)) {
    e.preventDefault()
    navForward()
  }
}

/**
 * 【第 6 批】命令总线的应用级分支。
 *
 * 命令面板是根级模态框，拿不到外壳 / 编辑器的实例；用一次自定义事件转发
 * （与既有 `gnote:open-folder` 同一惯例），避免为了"让模态框能按个按钮"
 * 把一大片状态提升成全局。
 *
 * 这里只处理**本组件持有开合状态**的两项与"提示"这一类；其余
 * （新建 / 捕获 / 设置 / 侧边栏 / 编辑器命令）由各自的持有者监听同一事件。
 */
async function onCommand(e: Event): Promise<void> {
  const d = (e as CustomEvent<{ id?: string; text?: string }>).detail
  if (!d?.id) return
  switch (d.id) {
    case 'search':
      searchOpen.value = true
      return
    /*
     * 【第六十轮】命令面板此前**只能靠 `Ctrl+P` 打开**。
     *
     * 触屏设备上不存在这个键位，而命令面板是"大纲 / 出链 / 反链 / 导图、
     * 快速访问六项、保真导出"这一整类动作的唯一入口 —— 按不到就等于这套能力
     * 在手机与平板上整组缺失。侧栏新加的可点入口走这条分支。
     */
    case 'palette':
      commandOpen.value = true
      return
    case 'shortcuts':
      shortcutsOpen.value = true
      return
    case 'toast':
      if (d.text) pushToast(d.text, 'info')
      return
    /*
     * 【第五十五轮】命令面板里的两个"保真导出"动作（5.17.4）。
     *
     * 它们此前只挂在两处**故障态** UI 上（编辑器状态栏 error、连接条 quota），
     * 正常状态下无处可点。实现放在这里而不是命令面板里：`copyContent` /
     * `downloadMarkdown` 取的是"编辑器登记的当前正文"（`sync/backup.ts` 的
     * 提供方注册），面板不该知道这件事。
     */
    case 'note.copy': {
      const ok = await copyContent()
      showToast(ok ? '正文已复制到剪贴板' : '复制失败，请手动选中正文复制', ok ? 'info' : 'error')
      return
    }
    case 'note.download': {
      const ok = downloadMarkdown()
      showToast(ok ? '已下载 .md 文件' : '下载失败，请手动复制正文', ok ? 'info' : 'error')
      return
    }
  }
}

onMounted(() => {
  unsubStatus = subscribe((s) => (status.value = s))
  unsubToast = subscribeToasts((items) => (toasts.value = items))
  startNetworkSignals()
  unLifecycle = installLifecycle()
  window.addEventListener('keydown', onShortcut)
  window.addEventListener('gnote:command', onCommand)

  save.setSaveHandlers({
    // 冲突弹窗**串行**弹出：处理完一篇再弹下一篇，禁止同时堆叠多个模态框。
    conflict: async (p) => {
      conflict.value = p
    },
    orphan: (_uid, t) => {
      showToast(`《${t}》已被删除，本地未保存的改动未应用`, 'error')
    },
  })

  setHandlers({
    flush: () => save.flush(),
    reconnected: (n) => showToast(`已恢复，${n} 项改动已保存`),
    // 5.17.7：长时间离线升级告警，**只打扰一次**。
    escalate: (minutes) => {
      escalateMsg.value = `已离线 ${minutes} 分钟，本笔记的改动只保存在这个浏览器里。`
    },
    // 5.17.2：探活 401 —— 草稿已在跳登录之前落盘，这里只负责把用户送去登录。
    authExpired: () => {
      void router.push({ path: '/login', query: { reason: 'unauthorized' } })
    },
  })

  outbox.setDraftListeners(
    // 【第十七轮】草稿不再被淘汰删除，文案必须跟着改：说"已清除"是谎报丢数据。
    // 真实后果只是"本会话不再自动补传"，内容仍在本地草稿里，下次打开可恢复。
    (t) => showToast(`《${t}》已移出待保存队列，本地草稿仍保留（下次打开可恢复）`, 'error'),
    () => showToast('本地草稿空间已满，改动只存在于内存中', 'error'),
  )
})

onBeforeUnmount(() => {
  unsubStatus?.()
  unLifecycle?.()
  unsubToast?.()
  window.removeEventListener('keydown', onShortcut)
  window.removeEventListener('gnote:command', onCommand)
})

function showToast(msg: string, kind: 'info' | 'error' = 'info'): void {
  pushToast(msg, kind)
}

/**
 * 4.12 模态框：`Esc` 关闭。
 *
 * 遮罩是 div，没有焦点就不会收到 keydown，故挂着窗口上而不是用
 * `@keydown.esc` —— 后者看起来写了，实际永远不触发。
 */
function onGlobalKey(e: KeyboardEvent): void {
  if (e.key === 'Escape' && escalateMsg.value) escalateMsg.value = ''
}

watch(escalateMsg, (v) => {
  if (v) window.addEventListener('keydown', onGlobalKey)
  else window.removeEventListener('keydown', onGlobalKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKey)
})

/*
 * 【第十三轮 · 修真 bug】**根级冲突弹窗此前根本没有渲染**。
 *
 * `save.setSaveHandlers({ conflict })` 把载荷存进了 `conflict.value`，但模板里
 * 没有任何组件消费它，`onConflictResolve` 也从未被调用 —— 于是"不在编辑器页时
 * 发生保存冲突"的表现是：状态栏提示冲突，点它毫无反应，冲突永远无法裁决，
 * 那篇笔记的改动一直卡在 outbox 里。
 *
 * 编辑器页（NoteEditorView）是完整接线的，它有自己的 `ConflictDialog`；
 * 本组件是**根级兜底**（列表页 / 设置页触发 flush 时走这里），故同样要渲染。
 *
 * 三个出口里，"保留我的修改"在编辑器页靠"以 serverVersion 为基线重试 PUT"实现，
 * 而根级没有编辑器实例、无从重试 —— 故这里把它**退回 pending**（用户下次打开
 * 该笔记时编辑器页会再弹一次并给出完整三选），而不是假称"已保留"。
 */
async function onConflictResolve(action: 'mine' | 'copy' | 'theirs'): Promise<void> {
  const p = conflict.value
  conflict.value = null
  if (!p) return
  if (action === 'mine') {
    save.restorePendingConflict(p)
    /*
     * 【第六十轮】只留一句"打开该笔记时会再提示"，用户实际很难兜完这一段。
     *
     * 根级这条链路上没有任何东西还能把弹窗重新唤起来：连接状态条对 `conflict`
     * 态不可见（`visible` 只认 deferred / error），"版本冲突 · 点击解决"这条可
     * 点提示只存在于编辑器页的状态栏。于是除非用户恰好记得是哪一篇，这条提示
     * 就是死胡同 —— 队列里的快照会一直卡着，每次 flush 都重试一次同样的 409。
     * 补一次显式跳转：进到笔记页，编辑器自然会再弹一次给出完整的三选。
     */
    showToast('改动仍保存在本地，正在打开该笔记解决冲突', 'info')
    void router.push({ path: `/note/${p.uid}` })
    return
  }
  // 另存为副本：ConflictDialog 内部已用 POST /api/notes 落了一篇新笔记，
  // 这里只负责收口（清队列快照与草稿，否则下次 flush 还会撞同一把锁）。
  // 放弃我的修改：采用服务端内容，本地那份明确不要了，同样收口。
  save.settleConflict(p.uid)
  showToast(action === 'copy' ? '已另存为副本' : '已放弃你的修改', 'info')
}

/** `Esc` / 点遮罩关闭：未裁决，载荷必须还回 pending（否则再也无法打开）。 */
function onConflictDismiss(): void {
  const p = conflict.value
  conflict.value = null
  if (p && outbox.get(p.uid)) save.restorePendingConflict(p)
}

async function onEscalateCopy(): Promise<void> {
  const ok = await copyContent()
  showToast(ok ? '正文已复制到剪贴板' : '复制失败，请手动选中正文复制', ok ? 'info' : 'error')
}

function onEscalateDownload(): void {
  const ok = downloadMarkdown()
  showToast(ok ? '已下载 .md 文件' : '下载失败，请手动复制正文', ok ? 'info' : 'error')
}
</script>

<template>
  <div class="app">
    <!--
      4.13 无障碍：skip link（跳到主内容）。

      键盘与读屏用户进入页面后，Tab 的第一站是连接状态条与随后的整片导航；
      要走到正文得按十几次 Tab，**每一页都要重按一遍**。skip link 是 WAI-ARIA
      与 WCAG 2.4.1（绕过区块）的标准解法，且实现成本只有一个锚点。

      平时用 `.skip-link` 移出视口（**不用 `display:none` 也不用 `visibility:hidden`**
      —— 两者都会把它从可聚焦元素里摘掉，键盘永远 Tab 不到）；聚焦时用
      `:focus-visible` 把它拉回视口左上角。样式在 tokens.css 的全局块里，
      与本组件的 scoped 样式分开。
    -->
    <a class="skip-link" href="#main-content">跳到主内容</a>

    <ConnectionBar :status="status" />

    <!--
      5.17.7：长时间离线的升级告警。用**模态**而不是又一条顶部横幅 ——
      它的目的是"打断正在无感知写作的用户"，一条可以随手忽略的横幅达不到
      这个目的。按 4.12 的模态框规范：`Esc` 关闭、点遮罩关闭。
    -->
    <div
      v-if="escalateMsg"
      class="esc-mask"
      role="dialog"
      aria-modal="true"
      @click.self="escalateMsg = ''"
    >
      <div ref="escBox" class="esc-dialog" tabindex="-1">
        <p class="esc-text">
          {{ escalateMsg }}建议立即【复制正文】或【下载 .md】作为备份。
        </p>
        <div class="esc-acts">
          <button class="esc-btn" type="button" @click="escalateMsg = ''">我知道了</button>
          <button class="esc-btn" type="button" @click="onEscalateCopy">复制正文</button>
          <button class="esc-btn" type="button" @click="onEscalateDownload">下载 .md</button>
        </div>
      </div>
    </div>

    <!--
      4.12 连接状态条是**在流内**的横幅，而各视图根节点是 height:100%。
      两者直接并列时总高 = 横幅 + 100%，超出视口——编辑器的状态栏（位于
      100% 高度的底部）被挤出可视区，表现为"黄条一出现，状态栏就空白了"。
      必须用 flex 列容器让视图区吃掉剩余高度。
    -->
    <div
      id="main-content"
      class="app-main"
      :class="{ 'has-tabbar': showTabBar }"
      tabindex="-1"
    >
      <router-view />
    </div>

    <!-- 4.10 搜索面板：覆盖全屏的模态框，不占栏（故挂在根级）。 -->
    <SearchPanel v-if="searchOpen" @close="searchOpen = false" />

    <!--
      5.13 命令面板（`Ctrl+P`）与快捷键参考（`Ctrl+/`）。
      二者与搜索面板同一形态：根级、覆盖全屏、不占栏。
    -->
    <CommandPalette :open="commandOpen" @close="commandOpen = false" />
    <ShortcutsDialog :open="shortcutsOpen" @close="shortcutsOpen = false" />

    <!--
      4.3.1 底部导航栏（M3.9 第 6 批）：根级挂载，与连接状态条同性质 ——
      它要在**一级页面**（列表 / 任务 / 各管理视图）都出现，挂在任何页面内
      都会让"切到别的页面导航栏就没了"。

      【第五十二轮】显隐改由 `showTabBar` 按路由判定（登录页 / 笔记详情页 /
      打印页不渲染、不占高度），断点仍由组件内 CSS 控制（< 600px）。
    -->
    <MobileTabBar :show="showTabBar" />

    <!--
      5.17.3 冲突弹窗的**根级兜底**：编辑器页有自己那一份（能重试 PUT），
      这里接的是"不在编辑器页时触发 flush"的那一路。payload 为 null 时组件
      不渲染，与 ConfirmDialog 同形态。
    -->
    <ConflictDialog :payload="conflict" @resolve="onConflictResolve" @close="onConflictDismiss" />

    <!-- 4.12 Toast：底部居中，最多 2 条堆叠，失败态带重试。 -->
    <div class="toasts" role="status" aria-live="polite">
      <div
        v-for="t in toasts"
        :key="t.id"
        class="toast"
        :class="{ 'toast-error': t.kind === 'error' }"
      >
        <span class="toast-text">{{ t.text }}</span>
        <!--
          4.12：可撤销动作（如左滑删除后的「撤销」）。
          放在「重试」之前：同一方向的两个按钮里，"反悔"比"再试一次"更常用，
          也更容易误点，给它更靠内的位置能少走一点距离。
        -->
        <button
          v-if="t.action"
          class="toast-btn toast-btn-action"
          type="button"
          @click="
            () => {
              const a = t.action
              dismissToast(t.id)
              if (a) a.run()
            }
          "
        >
          {{ t.action.label }}
        </button>
        <button
          v-if="t.retry"
          class="toast-btn"
          type="button"
          @click="
            () => {
              const f = t.retry
              dismissToast(t.id)
              if (f) f()
            }
          "
        >
          重试
        </button>
        <!--
          4.13「语义」：图标按钮必须有 `aria-label`，图标本身 `aria-hidden`。
          本按钮的唯一内容是"×"，读屏会念成"乘号"，用户无从知道它是关闭。
        -->
        <button
          class="toast-btn"
          type="button"
          aria-label="关闭提示"
          @click="dismissToast(t.id)"
        >
          <span aria-hidden="true">×</span>
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.app {
  height: 100%;
  display: flex;
  flex-direction: column;
}
.app-main {
  flex: 1 1 auto;
  min-height: 0;
  overflow: hidden;
}
/*
 * 【第五十二轮】为底部导航栏预留空间，**只在底栏真的存在时**。
 *
 * 旧写法是无条件 `padding-bottom: calc(100px + env(...))`，两个后果：
 *   ① 100px 里的 44px 是"浏览器工具栏"的估算值，Android 上白占（底栏实际
 *      101px 高，占 852px 屏幕的 12%）；
 *   ② 笔记页与登录页根本没有底栏，却仍然留出 100px —— 用户看到的
 *      "页面没有全屏"就是这块空白：底栏隐藏了，空位还在。
 *
 * 现在由 `has-tabbar` 精确控制（`showTabBar` 与组件渲染是同一个判定），
 * 数值与 MobileTabBar 的 `height: 56px` 同源，safe-area 也只算一次。
 * ≥ 600px 底栏不出现（4.2），归零。
 */
.app-main.has-tabbar {
  padding-bottom: calc(56px + env(safe-area-inset-bottom, 0px));
}
@media (min-width: 600px) {
  .app-main.has-tabbar {
    padding-bottom: 0;
  }
}
.esc-mask {
  position: fixed;
  inset: 0;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊 —— 见 .shell-mask 的推导。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  display: flex;
  align-items: center;
  justify-content: center;
  /* 4.6 z-index 分档：模态 1000。原写 300，会被任何抽屉 / 浮层盖住。 */
  z-index: var(--z-modal, 1000);
}
.esc-dialog {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  padding: 20px;
  width: min(520px, 92vw);
}
.esc-text {
  margin: 0 0 16px;
  font-size: var(--fs-14, 14px);
  color: var(--c-text);
}
.esc-acts {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.esc-btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  border-radius: var(--radius-xs);
  padding: 6px 12px;
  cursor: pointer;
  font-size: var(--fs-14);
}
.toasts {
  position: fixed;
  left: 50%;
  bottom: 24px;
  transform: translateX(-50%);
  display: flex;
  flex-direction: column;
  gap: 8px;
  /* 4.6 z-index 分档：Toast 1100（最上层）。原写 200，会被模态与右键菜单盖住。 */
  z-index: var(--z-toast, 1100);
}
.toast {
  display: flex;
  align-items: center;
  gap: 12px;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 8px 12px;
  font-size: var(--fs-14);
  max-width: 80vw;
}
.toast-error {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.toast-text {
  flex: 1 1 auto;
}
.toast-btn {
  border: 1px solid currentColor;
  background: transparent;
  color: inherit;
  border-radius: var(--radius-xs);
  padding: 1px 8px;
  cursor: pointer;
  font-size: var(--fs-12);
}
/*
 * 4.12：撤销动作要**看得出来是动作**，不是又一条灰文案。
 * 用 Toast 自身的文字色 + 加粗，而不是强调蓝 —— Toast 底色在深浅两套主题下
 * 各不相同，唯一的固定参照是它自己的前景色（继承色对底色恒有足够对比度）。
 */
.toast-btn-action {
  font-weight: 600;
}
</style>
