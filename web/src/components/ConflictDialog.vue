<script setup lang="ts">
// 3.1 冲突弹窗：**必须提供三个出口**。
//
// 为什么必须有"另存为副本"：本方案无 OT / CRDT，冲突只能靠用户二选一，而
// 二选一意味着必有一方的编辑成果消失——"放弃我的"这一侧从未成功 PUT 过，因此
// 不在版本历史里，一旦丢弃就是无任何痕迹的永久丢失。先保证两边都还在，再谈取舍。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { pushToast } from '../ui/toast'
import type { ConflictPayload } from '../sync/save'
import { createCopyFromConflict } from '../sync/conflictCopy'
import { diffRows, type DiffRow } from '../markdown/difflines'
import DiffTable from './DiffTable.vue'

const props = defineProps<{ payload: ConflictPayload | null }>()
const emit = defineEmits<{
  (e: 'resolve', action: 'mine' | 'copy' | 'theirs'): void
  (e: 'close'): void
}>()

const confirmingDrop = ref(false)

/** 确认态里的「取消」：切过去之后焦点必须落在这里（见下方 watch）。 */
const cancelBtn = ref<HTMLButtonElement | null>(null)

/*
 * 【第六十二轮】冲突比对 = **diff**，不是两段全文并排。
 *
 * 原来的弹窗把 `serverContent` 与 `localContent` 各塞进一个 `<pre>`：两栏几千字
 * 并排，谁改了哪一句全靠人眼逐行对齐；长文档时两栏各自滚到不同位置，比对直接
 * 失效。用户的原话是"版本冲突时的文本比对功能，要确保正确合理"。
 *
 * 行业口径（VS Code 的冲突编辑器、GitHub 的 merge conflict、Google Docs 的
 * 版本对比）一律是"行级定位 + 行内高亮 + 未改动行折叠"三层 —— 与本项目版本
 * 历史同一套（第五十轮已实现前两层，第六十二轮补第三层并抽成 `DiffTable`）。
 *
 * 方向：**左（旧）= 服务端最新，右（新）= 我的修改**。`diffRows(旧, 新)` 的
 * `add` 就是"我加的"，`del` 就是"服务端有而我没有的"——与弹窗上两个列头
 * 一一对应，不会出现"绿色其实是别人的改动"这种反向解读。
 */
const rows = ref<DiffRow[]>([])
const diffing = ref(false)

watch(
  () => props.payload,
  async (p) => {
    rows.value = []
    if (!p) return
    diffing.value = true
    try {
      rows.value = await diffRows(p.serverContent, p.localContent)
    } catch {
      /*
       * diff 包懒加载失败（离线切换 / 分包 404）时不能把弹窗变成空白：
       * 下面模板里 `rows` 为空会退回两段全文并排 —— 那种降级"难读"但不丢信息，
       * 而空白弹窗会让用户以为内容丢了。冲突是数据安全的最后一道门，
       * 任何失败都必须**仍然看得见两份原文**。
       */
      rows.value = []
    } finally {
      diffing.value = false
    }
  },
  { immediate: true },
)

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
    /*
     * D8：副本不再只有标题 + 正文。
     *
     * 顺序写死在 createCopyFromConflict：GET 原笔记 → POST 副本 → PUT metadata →
     * PUT tags。GET / POST 失败时副本尚未创建，必须保持弹窗打开（绝不能 emit，
     * 否则调用方会 settleConflict 清掉队列与草稿，内容三无）；副本建成后属性
     * 补齐失败只提示、不阻塞收口 —— 正文已经安全落库。
     */
    const r = await createCopyFromConflict(p)
    if (r.partial) {
      pushToast('副本已创建，但部分属性未复制（metadata / 标签）；正文已保存', 'info')
    }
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

/*
 * 【第六十二轮】"放弃我的修改"是二段式：先切到确认态，再点「仍要放弃」。
 *
 * 切过去时整个动作行被 `v-if` 拆掉，原来聚焦的按钮不复存在 —— 焦点会掉到
 * `body`，键盘用户按 Tab 从整页开头重新开始，读屏用户也听不到那句"修改将被
 * 丢弃"。4.12 明写破坏性确认的默认焦点落在「取消」，必须真的落过去。
 *
 * 此前的实现里模板写了 `ref="cancelBtn"` 却没有声明这个 ref（Vue 只当作
 * 未匹配的字符串 ref，静默忽略），所以这条要求从来没生效过。
 */
watch(confirmingDrop, async (on) => {
  if (!on) return
  await nextTick()
  cancelBtn.value?.focus()
})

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

/*
 * ── 【第六十二轮 · 修真实缺陷】焦点 / 锁滚动必须跟着 `payload` 走 ──────
 *
 * 此前两者都写在 `onMounted` 里。但本组件在 App.vue / NoteEditorView 里是**常驻
 * 挂载**的（`<ConflictDialog :payload="conflict" />`），内层用 `v-if="payload"`：
 * 组件首次挂载时 `payload` 是 `null`，`.btn.primary` 根本不存在 ——
 *
 *   · `focusIn()` 找不到按钮，焦点留在编辑器里（用户实测：弹窗开着，光标还在正文）；
 *   · `lockScroll()` 却在**弹窗没打开时**就锁了 `body.overflow`；
 *   · 之后载荷真的到来只是切了内层 `v-if`，不会再触发 `onMounted`，
 *     所以"打开时聚焦主出口"这条 4.13 要求**从来没生效过**。
 *
 * 改成 watch：打开时锁滚动 + 聚焦主出口，关闭时解锁 + 归还焦点。
 * 同时复位两步式的确认态与 `saving`，否则上一次的"确认放弃"会带到下一次冲突。
 */
watch(
  () => props.payload,
  (p) => {
    confirmingDrop.value = false
    saving.value = false
    if (p) {
      lockScroll()
      focusIn()
    } else {
      unlockScroll()
      restoreFocus()
    }
  },
)

onMounted(() => {
  window.addEventListener('keydown', onKeydown)
  // 挂载时就已有载荷（父组件先设值再挂载）：直接进入打开态。
  if (props.payload) {
    lockScroll()
    focusIn()
  }
})
onBeforeUnmount(() => {
  if (props.payload) unlockScroll()
  window.removeEventListener('keydown', onKeydown)
  restoreFocus()
})
</script>

<template>
  <!--
    【第六十二轮 · 修真实缺陷】必须 Teleport 到 body。

    与 `VersionHistoryDialog` 第五十轮踩的是同一个坑：`.shell-main` 上有
    `contain: layout paint`（性能优化），而 CSS Containment 规定 `paint` 会让该
    元素**成为 fixed 后代的包含块**并按它的 padding box 裁剪后代。于是
    `.mask { position: fixed; inset: 0 }` 并不铺满视口，而是以 `.shell-main`
    （被 `--rail-shift` 推到 x≈560）为原点，弹窗整体右移、右侧被裁掉一截 ——
    实测 1400 视口下弹窗左缘落在 645、右缘超出屏幕，用户看到的是"冲突弹窗
    偏到右边、右边看不全"。

    改 absolute / z-index 都没用，包含块与裁剪都是 containment 给的，只有
    Teleport 能跳出这棵子树。`ConfirmDialog` 本来就是这么做的。
  -->
  <Teleport to="body">
  <div v-if="payload" class="mask" role="dialog" aria-modal="true">
    <div ref="dialogEl" class="dialog" tabindex="-1">
      <h3 class="title">笔记已在其他设备被修改</h3>
      <p class="hint">服务端版本 v{{ payload.serverVersion }}，你的修改尚未保存。</p>

      <!--
        比对区：左（−）= 服务端最新，右（+）= 我的修改。
        `rows` 为空（diff 包没加载出来）时退回两段全文并排 —— 见 script 里的说明。
      -->
      <div class="cols">
        <div class="cols-head">
          <span class="cols-tag del">− 服务端最新</span>
          <span class="cols-arrow" aria-hidden="true">→</span>
          <span class="cols-tag add">+ 我的修改</span>
          <span class="cols-hint">红 = 仅服务端有 · 绿 = 仅我有</span>
        </div>
        <p v-if="diffing" class="cols-loading">计算差异中…</p>
        <DiffTable
          v-else-if="rows.length > 0"
          :rows="rows"
          label="冲突内容对比"
          left-label="服务端最新"
          right-label="我的修改"
        />
        <div v-else class="fallback">
          <div class="col">
            <div class="col-head">服务端最新</div>
            <pre class="body">{{ payload.serverContent }}</pre>
          </div>
          <div class="col">
            <div class="col-head">我的修改</div>
            <pre class="body">{{ payload.localContent }}</pre>
          </div>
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
  </Teleport>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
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
  /* 纵向 flex：比对区吃剩余高度、内部自己滚，动作行永远钉在底部可见。 */
  display: flex;
  flex-direction: column;
  overflow: hidden;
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
/*
 * 比对区：默认是 `DiffTable`（撑满、内部滚动）；只有 diff 包加载失败时才退回
 * 两段全文并排（`.fallback`），那条路径同样要能滚。
 */
.cols {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 auto;
  min-height: 0;
}
.cols-head {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.cols-tag {
  color: var(--c-text);
}
/* 列头直接用 diff 的两色：不必再让用户记"绿色到底是谁的"。 */
.cols-tag.del {
  color: var(--c-danger);
}
.cols-tag.add {
  color: var(--c-success);
}
.cols-arrow {
  color: var(--c-accent);
}
/*
 * 方向说明：diff 的颜色含义不是所有人都默认知道，一句话成本极低。
 *
 * `flex: 0 0 auto` 是必须的 —— 默认 `flex-shrink: 1` 会让这句在窄弹窗里被压到
 * 几个字一行的竖条（实测 880px 弹窗里直接看不见）。宁可它把整行挤到换行，
 * 也不能压没。
 */
.cols-hint {
  margin-left: auto;
  flex: 0 0 auto;
}
.cols-loading {
  margin: 8px 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.fallback {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  min-height: 0;
  overflow: auto;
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
