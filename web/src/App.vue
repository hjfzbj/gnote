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
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import ConnectionBar from './components/ConnectionBar.vue'
import SearchPanel from './components/SearchPanel.vue'
import ConflictDialog from './components/ConflictDialog.vue'
import { type SyncStatus, subscribe, startNetworkSignals, setHandlers } from './sync/connection'
import { installLifecycle } from './sync/lifecycle'
import * as save from './sync/save'
import * as outbox from './sync/outbox'
import { type ConflictPayload } from './sync/save'
import { type ToastItem, subscribeToasts, dismissToast, pushToast } from './ui/toast'
import { copyContent, downloadMarkdown } from './sync/backup'

const router = useRouter()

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

let unsubStatus: (() => void) | null = null
let unLifecycle: (() => void) | null = null
let unsubToast: (() => void) | null = null

/**
 * 5.13.1：`search` 的默认键位是 `Ctrl+K`（`commandPalette` 才是 `Ctrl+P`）。
 *
 * `e.preventDefault()` 是必须的 —— 不拦的话 Chrome 会把 `Ctrl+K` 交给地址栏
 * 的搜索前缀（"在 google.com 搜索…"），面板压根不出现。
 */
function onShortcut(e: KeyboardEvent): void {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
    e.preventDefault()
    searchOpen.value = true
  }
}

onMounted(() => {
  unsubStatus = subscribe((s) => (status.value = s))
  unsubToast = subscribeToasts((items) => (toasts.value = items))
  startNetworkSignals()
  unLifecycle = installLifecycle()
  window.addEventListener('keydown', onShortcut)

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
    (t) => showToast(`《${t}》的本地草稿因空间不足被清除`, 'error'),
    () => showToast('本地草稿空间已满，改动只存在于内存中', 'error'),
  )
})

onBeforeUnmount(() => {
  unsubStatus?.()
  unLifecycle?.()
  unsubToast?.()
  window.removeEventListener('keydown', onShortcut)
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
    showToast('改动仍保存在本地，打开该笔记时会再次提示', 'info')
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
    <div class="app-main">
      <router-view />
    </div>

    <!-- 4.10 搜索面板：覆盖全屏的模态框，不占栏（故挂在根级）。 -->
    <SearchPanel v-if="searchOpen" @close="searchOpen = false" />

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
.esc-mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 4.6 z-index 分档：模态 1000。原写 300，会被任何抽屉 / 浮层盖住。 */
  z-index: var(--z-modal, 1000);
}
.esc-dialog {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: 8px;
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
  border-radius: 4px;
  padding: 6px 12px;
  cursor: pointer;
  font-size: 13px;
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
  border-radius: 6px;
  padding: 8px 12px;
  font-size: 13px;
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
  border-radius: 4px;
  padding: 1px 8px;
  cursor: pointer;
  font-size: 12px;
}
</style>
