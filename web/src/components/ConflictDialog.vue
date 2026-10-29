<script setup lang="ts">
// 3.1 冲突弹窗：**必须提供三个出口**。
//
// 为什么必须有"另存为副本"：本方案无 OT / CRDT，冲突只能靠用户二选一，而
// 二选一意味着必有一方的编辑成果消失——"放弃我的"这一侧从未成功 PUT 过，因此
// 不在版本历史里，一旦丢弃就是无任何痕迹的永久丢失。先保证两边都还在，再谈取舍。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api/client'
import { pushToast } from '../ui/toast'
import type { ConflictPayload } from '../sync/save'

const props = defineProps<{ payload: ConflictPayload | null }>()
const emit = defineEmits<{
  (e: 'resolve', action: 'mine' | 'copy' | 'theirs'): void
  (e: 'close'): void
}>()

const confirmingDrop = ref(false)

function keepMine(): void {
  emit('resolve', 'mine')
}

const saving = ref(false)

/**
 * 【第六十轮】副本**必须先真的建出来**，才能算"这一步走完了"。
 *
 * 原实现 async await 后无条件 `emit('resolve','copy')`：POST 一旦失败（离线、
 * 500、磁盘满），异常直接抛进点击处理器变成一个未捕获的 Promise rejection，
 * 界面表现为"按钮按了没反应"。真正的伤害在下游 —— 调用方收到 copy 才会
 * `settleConflict`（清队列快照 + 删草稿），所以只要这里改成失败也 emit，
 * 用户的修改就会在**没有副本、也没有队列、也没有草稿**的三无状态下消失。
 * 故失败时：显式提示 + 保持弹窗打开（内容与 SPD 一条不少），由用户重选。
 */
async function saveAsCopy(): Promise<void> {
  const p = props.payload
  if (!p || saving.value) return
  saving.value = true
  try {
    // 零后端改动：复用已有的 POST /api/notes。
    await api.post('/api/notes', {
      title: `${p.localTitle || p.title}（冲突副本）`,
      content: p.localContent,
    })
    emit('resolve', 'copy')
  } catch (e) {
    pushToast(
      `副本创建失败：${e instanceof Error ? e.message : String(e)}；你的内容仍在左侧，请重试或改选「保留我的修改」`,
      'error',
    )
  } finally {
    saving.value = false
  }
}

function dropMine(): void {
  emit('resolve', 'theirs')
}

// 4.12：模态框 `Esc` 关闭。
//
// 关闭**不等于裁决**：冲突不会因为关掉弹窗而消失。调用方收到 close 后会把载荷
// 还回 pending，状态栏的"版本冲突 · 点击解决"继续可点 —— 否则用户关一次就再也
// 打不开这个弹窗，冲突永远无法解决。
function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  }
}

// ── 4.12 + 4.13：焦点进入模态框并在关闭后归还 ──────────────────────────
//
// 【第四轮代码审查补录】此前本弹窗只有 `Esc` 关闭，**没有做焦点管理**：
// 打开后焦点仍留在被遮住的背景上，键盘用户要 Tab 遍整个页面才能摸到按钮；
// 关闭后焦点不归还，读屏用户被扔回文档开头。4.13 明写"模态框焦点不逃逸
// （`Esc` 关闭并归还焦点）"。
//
// 焦点默认落在"保留我的修改"（3.1 的主出口）：它是唯一不丢数据的一项，
// 与 4.12「默认焦点落在取消」**不同** —— 那条针对的是**破坏性操作**的确认框
// （彻底删除 / 回滚），本弹窗的主出口才是安全项，照搬会诱导用户误点危险项。
const dialogEl = ref<HTMLElement | null>(null)
let prevFocus: HTMLElement | null = null

function focusIn(): void {
  prevFocus = document.activeElement as HTMLElement | null
  requestAnimationFrame(() => {
    const first = dialogEl.value?.querySelector<HTMLElement>('.btn.primary')
    ;(first ?? dialogEl.value)?.focus()
  })
}

function restoreFocus(): void {
  prevFocus?.focus?.()
  prevFocus = null
}

// 4.12：模态框打开时**锁滚动**。
//
// 【第十轮】此前本弹窗做了焦点管理但没有锁滚动 —— 4.12 的模态框通用要求里
// "打开时锁滚动"是四条之一。冲突弹窗弹出时背景仍可滚动，用户滚走后弹窗与
// 背景错位，还可能在不知情的情况下把正文滚出视野。
let prevBodyOverflow = ''

function lockScroll(): void {
  prevBodyOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
}

function unlockScroll(): void {
  document.body.style.overflow = prevBodyOverflow
}

onMounted(() => {
  lockScroll()
  window.addEventListener('keydown', onKeydown)
  focusIn()
})
onBeforeUnmount(() => {
  unlockScroll()
  window.removeEventListener('keydown', onKeydown)
  restoreFocus()
})
</script>

<template>
  <div v-if="payload" class="mask" role="dialog" aria-modal="true">
    <div ref="dialogEl" class="dialog" tabindex="-1">
      <h3 class="title">笔记已在其他设备被修改</h3>
      <p class="hint">服务端版本 v{{ payload.serverVersion }}，你的修改尚未保存。</p>

      <div class="cols">
        <div class="col">
          <div class="col-head">服务端最新</div>
          <pre class="body">{{ payload.serverContent }}</pre>
        </div>
        <div class="col">
          <div class="col-head">我的修改</div>
          <pre class="body">{{ payload.localContent }}</pre>
        </div>
      </div>

      <div v-if="!confirmingDrop" class="acts">
        <button class="btn primary" type="button" @click="keepMine">保留我的修改</button>
        <button class="btn" type="button" :disabled="saving" @click="saveAsCopy">
          {{ saving ? '创建中…' : '另存为副本' }}
        </button>
        <button class="btn danger" type="button" :disabled="saving" @click="confirmingDrop = true">
          放弃我的修改
        </button>
      </div>

      <div v-else class="confirm">
        <p class="warn">你的修改将被丢弃且无法恢复，是否先另存为副本？</p>
        <div class="acts">
          <!-- 默认焦点在"取消" -->
          <button ref="cancelBtn" class="btn" type="button" @click="confirmingDrop = false">
            取消
          </button>
          <button class="btn" type="button" :disabled="saving" @click="saveAsCopy">
            {{ saving ? '创建中…' : '另存为副本' }}
          </button>
          <button class="btn danger" type="button" :disabled="saving" @click="dropMine">
            仍要放弃
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 4.6：模态 1000。原写 100，与抽屉同档，胜负取决于 DOM 顺序。 */
  z-index: var(--z-modal, 1000);
}
.dialog {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  padding: var(--sp-6);
  width: min(880px, 92vw);
  max-height: 84vh;
  overflow: auto;
}
.title {
  margin: 0 0 4px;
  font-size: var(--fs-16);
}
.hint {
  margin: 0 0 12px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.cols {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
.col-head {
  font-size: var(--fs-12);
  color: var(--c-muted);
  margin-bottom: 4px;
}
.body {
  margin: 0;
  max-height: 320px;
  overflow: auto;
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 8px;
  font-size: var(--fs-12);
  white-space: pre-wrap;
}
.acts {
  display: flex;
  gap: 8px;
  margin-top: 16px;
  flex-wrap: wrap;
}
.btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  /* 动作按钮：形状/高度/字号一律走令牌（4.6 + --tap-min 唯一来源） */
  min-height: var(--tap-min);
  padding: 0 var(--sp-4);
  border-radius: var(--radius-sm);
  cursor: pointer;
  font-size: var(--fs-14);
}
.btn:hover {
  background: var(--c-hover);
}
.btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.btn.danger {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.warn {
  margin: 12px 0 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
</style>
