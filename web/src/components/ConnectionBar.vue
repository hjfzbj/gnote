<script setup lang="ts">
// 4.12 连接状态条：在**全部页面**显示（含列表、设置、图谱、搜索面板），
// 不随编辑器关闭而消失——4.4.2.4 的状态栏只在编辑器页存在，只有它承载提示
// 会在"离开编辑器后关页面"这条路径上漏掉。
//
// 判定与恢复完全按 5.17：navigator.onLine 只作加速信号，不得单独作为离线判据；
// "已恢复"由 GET /api/ping 探活确认后自动 flush。
import { computed, ref } from 'vue'
import { type SyncStatus, probeNow } from '../sync/connection'
import * as outbox from '../sync/outbox'
import { copyContent, downloadMarkdown } from '../sync/backup'
import { saveBlockedAsNew } from '../sync/save'
import { pushToast } from '../ui/toast'

const props = defineProps<{ status: SyncStatus }>()

const visible = computed(() => props.status.state === 'deferred' || props.status.state === 'error')

const REASON_TEXT: Record<string, string> = {
  offline: '离线',
  server_busy: '服务暂时不可用，正在重试',
  db_busy: '系统正在执行导入/备份，请稍候',
  maintenance: '正在建立全文索引，期间编辑暂缓保存',
  auth_expired: '登录已失效，草稿已保存，请重新登录',
  disk_full: '服务器磁盘已满，内容无法保存',
  quota: '本地草稿空间已满，改动只存在于内存中',
  request_rejected: '保存请求被服务端拒绝（请检查正文大小与格式），草稿已保留',
  orphan: '有改动存不回原处（笔记已在别处删除或移入回收站），内容已保留',
}

const text = computed(() => {
  const s = props.status
  if (s.state === 'error') return REASON_TEXT[s.reason ?? 'quota']
  const base = REASON_TEXT[s.reason ?? 'offline'] ?? '暂缓保存'
  if (s.pending > 0) return `${base} · ${s.pending} 项待保存`
  return base
})

const danger = computed(
  () =>
    props.status.state === 'error' ||
    props.status.reason === 'disk_full' ||
    props.status.reason === 'quota',
)

/** 认证失效时只能重新登录，给"重试"是误导。 */
const retryable = computed(() => props.status.reason !== 'auth_expired')

/**
 * 被"存不回原处"卡住的篇（第五十九轮）。它们的内容还在队列与草稿里，需要用户
 * 显式处置：另存为新笔记 / 复制正文 / 下载 .md。
 *
 * 依赖 `props.status.pending` 建立响应式（outbox 自身没有订阅机制）。
 */
const blockedItems = computed(() => {
  void props.status.pending
  return outbox.items().filter((it) => it.blocked === 'note_gone')
})

/** 正在另存的 uid（防连点重复建篇）。 */
const rescuing = ref<string | null>(null)

async function onRescue(uid: string): Promise<void> {
  if (rescuing.value) return
  rescuing.value = uid
  try {
    await saveBlockedAsNew(uid)
    /*
     * **不提示"已保存"**：新笔记是一个新 uid，原篇仍然是"没了"。
     * 说清楚发生了什么，用户才知道去哪里找（全部笔记 / 收件箱）。
     */
    pushToast('已把这段内容另存为一篇新笔记（在收件箱里），原笔记的改动未并入', 'info')
  } catch (e) {
    pushToast(`另存失败：${e instanceof Error ? e.message : '未知错误'}；内容仍在本地草稿里`, 'error')
  } finally {
    rescuing.value = null
  }
}

/**
 * 4.4.2.4：点击 deferred 展开"待保存 N 篇"列表（每篇一行 + 立即重试）。
 *
 * 不要把所有待保存项堆成一串文字 —— 用户真正需要知道的是"哪几篇还没落库"。
 */
const expanded = ref(false)
const pendingList = computed(() => {
  // 依赖 props.status.pending 建立响应式：outbox 自身没有订阅机制，
  // 而它的每次增删都会伴随一次状态广播。
  void props.status.pending
  return expanded.value ? outbox.items() : []
})

function toggleExpanded(): void {
  expanded.value = !expanded.value
}

function onRetry(): void {
  void probeNow()
}

async function onCopy(): Promise<void> {
  const ok = await copyContent()
  pushToast(ok ? '正文已复制到剪贴板' : '复制失败，请手动选中正文复制', ok ? 'info' : 'error')
}

function onDownload(): void {
  const ok = downloadMarkdown()
  pushToast(ok ? '已下载 .md 文件' : '下载失败，请手动复制正文', ok ? 'info' : 'error')
}
</script>

<template>
  <div
    v-if="visible"
    class="conn-bar"
    :class="danger ? 'is-danger' : 'is-warning'"
    role="status"
    aria-live="polite"
  >
    <div class="conn-row">
      <button class="conn-text" type="button" @click="toggleExpanded">
        {{ text }}
        <span class="conn-caret" aria-hidden="true">{{ expanded ? '▴' : '▾' }}</span>
      </button>
      <button v-if="retryable && !danger" class="conn-btn" type="button" @click="onRetry">
        立即重试
      </button>
      <!--
        5.17.4 / 4.12：兜底失效时必须给出**两个备份出口**。
        此时重试毫无意义（写不进去就是写不进去），唯一能救回内容的是
        "复制走 / 下载走"。
      -->
      <template v-if="danger">
        <button class="conn-btn" type="button" @click="onCopy">复制正文</button>
        <button class="conn-btn" type="button" @click="onDownload">下载 .md</button>
      </template>
    </div>

    <!--
      【第五十九轮】"存不回原处"的专属出口：内容还在草稿里，把它落到一篇新笔记
      去。逐篇列出而不是一个批量按钮 —— 每篇的处置（另存/放弃）都是用户的决定，
      且标题必须可见（否则用户不知道该救哪一篇）。
    -->
    <ul v-if="blockedItems.length > 0" class="conn-list">
      <li v-for="it in blockedItems" :key="it.uid" class="conn-item">
        <span class="conn-item-title">{{ it.title || '（无标题）' }}</span>
        <button
          class="conn-btn"
          type="button"
          :disabled="rescuing !== null"
          @click="onRescue(it.uid)"
        >
          {{ rescuing === it.uid ? '另存中…' : '另存为新笔记' }}
        </button>
      </li>
    </ul>

    <ul v-if="expanded && pendingList.length > 0" class="conn-list">
      <li v-for="it in pendingList" :key="it.uid" class="conn-item">
        <span class="conn-item-title">{{ it.title || '（无标题）' }}</span>
        <button class="conn-btn" type="button" @click="onRetry">立即重试</button>
      </li>
    </ul>
    <p v-else-if="expanded" class="conn-empty">当前没有待保存项</p>
  </div>
</template>

<style scoped>
.conn-bar {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 6px 16px;
  font-size: var(--fs-14);
  /* deferred / error 一律常驻不淡出（4.4.2.4） */
}
.conn-row {
  display: flex;
  align-items: center;
  gap: 12px;
}
.is-warning {
  background: var(--c-warning);
  /* 【第三十六轮】与 `.draft-bar` 同一处修正：写死 #1a1a1a 在 paper 的深橙
     warning 上仅约 3.1:1；改用 on-* 配对令牌后六套主题全部达标。 */
  color: var(--c-on-warning);
}
.is-danger {
  background: var(--c-danger);
  color: var(--c-on-danger);
}
.conn-text {
  border: none;
  background: transparent;
  color: inherit;
  font-size: var(--fs-14);
  padding: 0;
  cursor: pointer;
  text-align: left;
}
.conn-caret {
  margin-left: 4px;
  opacity: 0.7;
}
.conn-btn {
  border: 1px solid currentColor;
  background: transparent;
  color: inherit;
  border-radius: var(--radius-xs);
  /*
   * 状态条里的紧凑动作（重试 / 重连）。状态条本身只有 6px 纵向内边距，
   * 套 --tap-min（36/48）会把整条撑成一屏高的横幅，因此钉在
   * WCAG 2.2 AA 2.5.8 的 24×24 下限——与 `.shell-rail` 的 24px 例外同口径。
   */
  min-height: 24px;
  min-width: 24px;
  padding: 2px var(--sp-2);
  cursor: pointer;
  font-size: var(--fs-12);
}
.conn-btn:hover {
  background: var(--c-hover);
}
.conn-list {
  list-style: none;
  margin: 0;
  padding: 0 0 0 4px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.conn-item {
  display: flex;
  align-items: center;
  gap: 12px;
}
.conn-item-title {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.conn-empty {
  margin: 0;
  padding-left: 4px;
  font-size: var(--fs-12);
  opacity: 0.85;
}
</style>
