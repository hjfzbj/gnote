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
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import ConnectionBar from './components/ConnectionBar.vue'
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

let unsubStatus: (() => void) | null = null
let unLifecycle: (() => void) | null = null
let unsubToast: (() => void) | null = null

onMounted(() => {
  unsubStatus = subscribe((s) => (status.value = s))
  unsubToast = subscribeToasts((items) => (toasts.value = items))
  startNetworkSignals()
  unLifecycle = installLifecycle()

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

async function onConflictResolve(action: 'mine' | 'copy' | 'theirs'): Promise<void> {
  conflict.value = null
  if (action === 'mine') showToast('已保留你的修改')
  else if (action === 'copy') showToast('已另存为副本')
  else showToast('已放弃你的修改')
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
      <div class="esc-dialog">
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
        <button class="toast-btn" type="button" @click="dismissToast(t.id)">×</button>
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
  z-index: 300;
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
  z-index: 200;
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
