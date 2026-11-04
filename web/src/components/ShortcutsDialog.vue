<script setup lang="ts">
// 5.13 `showShortcuts`（`Ctrl+/`）：快捷键参考面板 + 自定义（M3.10 第 6 批）。
//
// 4.9 把"快捷键参考"列为设置页的一个配置区域，本面板是它的**独立载体**：
// 参考面板要能被 `Ctrl+/` 从任何页面呼出，而设置页是一个模态框 ——
// 从设置页里再开一个模态框会叠两层遮罩，故二者分开、设置页只放一个入口按钮。
//
// 自定义的三条硬约束（5.13.1）：
//   ① **浏览器保留键必须禁用并标注**（`Ctrl+N` / `Ctrl+T` / `Ctrl+W` …）；
//   ② **键位冲突在保存时校验并拒绝**（两个动作绑到同一组合）；
//   ③ 只存**与默认值不同**的项，缺失的键回落默认。
// 三条都落在 `composables/useKeybindings.ts`，本组件只负责交互与反馈 ——
// 校验规则若写在组件里，设置页那一份就会漂移。

import { computed, onBeforeUnmount, ref, watch } from 'vue'

import { Keyboard, RotateCcw, X } from '@lucide/vue'
import {
  ACTION_IDS,
  ACTION_LABELS,
  DEFAULT_BINDINGS,
  RESERVED_COMBOS,
  bindingFor,
  checkBinding,
  eventToCombo,
  isReserved,
  prettyCombo,
  resetBinding,
  saveBinding,
  type ActionId,
} from '../composables/useKeybindings'
import { pushToast } from '../ui/toast'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

/** 正在录制的动作 id（null = 未在录制）。 */
const recording = ref<ActionId | null>(null)
/** 录制期间实时显示的键位串。 */
const captured = ref('')
const errorText = ref('')
const dialogEl = ref<HTMLElement | null>(null)

function startRecord(id: ActionId): void {
  recording.value = id
  captured.value = ''
  errorText.value = ''
  // 焦点移出输入框：录制要接管键盘，焦点留在别的控件上会触发它的默认行为。
  ;(document.activeElement as HTMLElement | null)?.blur()
}

function cancelRecord(): void {
  recording.value = null
  captured.value = ''
}

/**
 * 录制：只在 `keydown` 上取键位。
 *
 * 不在 `keyup` 上取：单独按下一个修饰键（如只按 Ctrl）就会触发一次完整的
 * keyup，录出"Ctrl"这种没有主键的键位。`keydown` 只在**主键**按下时收尾，
 * 修饰键自身的 keydown（`key === 'Control'` 等）直接跳过。
 */
function onRecordKey(e: KeyboardEvent): void {
  if (recording.value === null) return
  e.preventDefault()
  e.stopPropagation()
  if (e.key === 'Control' || e.key === 'Alt' || e.key === 'Shift' || e.key === 'Meta') return
  if (e.key === 'Escape') {
    cancelRecord()
    return
  }
  const combo = eventToCombo(e)
  captured.value = combo
  const id = recording.value
  recording.value = null
  void commit(id, combo)
}

async function commit(id: ActionId, combo: string): Promise<void> {
  const res = await saveBinding(id, combo)
  if (!res.ok) {
    errorText.value = res.reason
    pushToast(res.reason, 'error')
    return
  }
  errorText.value = ''
  pushToast(`「${ACTION_LABELS[id]}」已改为 ${prettyCombo(combo)}`, 'info')
}

async function onReset(id: ActionId): Promise<void> {
  await resetBinding(id)
  pushToast(`「${ACTION_LABELS[id]}」已恢复默认 ${prettyCombo(DEFAULT_BINDINGS[id])}`, 'info')
}

/** 该组合是否落在浏览器保留键上（列表里给出可见标注）。 */
function reservedOf(combo: string): boolean {
  return isReserved(combo)
}

/** 实时校验（录制框里的红字提示，与保存时的规则同一函数）。 */
const liveCheck = computed(() => {
  if (!captured.value) return ''
  const id = recording.value
  if (!id) return ''
  const r = checkBinding(id, captured.value)
  return r.ok ? '' : r.reason
})

let prevFocus: HTMLElement | null = null
let prevOverflow = ''

function onKeydown(e: KeyboardEvent): void {
  if (recording.value !== null) {
    onRecordKey(e)
    return
  }
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
    return
  }
  if (e.key === 'Tab' && dialogEl.value) {
    const items = dialogEl.value.querySelectorAll<HTMLElement>(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    )
    if (items.length === 0) return
    const first = items[0]
    const last = items[items.length - 1]
    if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    } else if (e.shiftKey && document.activeElement === first) {
      e.preventDefault()
      last.focus()
    }
  }
}

watch(
  () => props.open,
  (v) => {
    if (v) {
      prevFocus = document.activeElement as HTMLElement | null
      prevOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
      document.addEventListener('keydown', onKeydown, true)
    } else {
      document.removeEventListener('keydown', onKeydown, true)
      document.body.style.overflow = prevOverflow
      cancelRecord()
      if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
      prevFocus = null
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown, true)
  if (props.open) document.body.style.overflow = prevOverflow
})

const actionIds = ACTION_IDS
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="sc-mask" @click="emit('close')">
      <div
        ref="dialogEl"
        class="sc-box"
        role="dialog"
        aria-modal="true"
        aria-label="快捷键参考"
        @click.stop
      >
        <header class="sc-head">
          <div>
            <h2 class="sc-title">快捷键</h2>
            <p class="sc-sub">
              点击某一行的键位可重新录制。带 <span class="sc-warn">浏览器保留</span> 标记的组合
              浏览器不会交给网页，无法使用。
            </p>
          </div>
          <button type="button" class="sc-close" aria-label="关闭快捷键参考" title="关闭（Esc）" @click="emit('close')">
            <X :size="16" />
          </button>
        </header>

        <div class="sc-body">
          <div v-if="recording !== null" class="sc-rec" role="status" aria-live="polite">
            <Keyboard :size="16" aria-hidden="true" />
            <span>按下新的组合键…（Esc 取消）</span>
            <span v-if="captured" class="sc-rec-combo">{{ prettyCombo(captured) }}</span>
          </div>
          <p v-if="liveCheck || errorText" class="sc-err" role="alert">{{ liveCheck || errorText }}</p>

          <ul class="sc-list">
            <li v-for="id in actionIds" :key="id" class="sc-row">
              <span class="sc-label">{{ ACTION_LABELS[id] }}</span>
              <button
                type="button"
                class="sc-key"
                :class="{ 'is-rec': recording === id, 'is-reserved': reservedOf(bindingFor(id)) }"
                :aria-label="`修改「${ACTION_LABELS[id]}」的键位，当前 ${prettyCombo(bindingFor(id))}`"
                @click="startRecord(id)"
              >
                {{ prettyCombo(bindingFor(id)) }}
              </button>
              <span v-if="reservedOf(bindingFor(id))" class="sc-tag">浏览器保留</span>
              <button
                v-if="bindingFor(id) !== DEFAULT_BINDINGS[id]"
                type="button"
                class="sc-reset"
                :aria-label="`恢复「${ACTION_LABELS[id]}」的默认键位`"
                title="恢复默认"
                @click="onReset(id)"
              >
                <RotateCcw :size="14" />
              </button>
              <span v-else class="sc-reset-ph" aria-hidden="true" />
            </li>
          </ul>

          <p class="sc-note">
            浏览器保留键：{{ RESERVED_COMBOS.join('、') }}。它们由浏览器直接处理，
            网页无法拦截，故不可作为快捷键。
          </p>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.sc-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  padding: 16px;
}
.sc-box {
  display: flex;
  flex-direction: column;
  width: min(620px, 100%);
  max-height: calc(100dvh - 32px);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.28);
  overflow: hidden;
}
.sc-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 18px 20px 12px;
  border-bottom: 1px solid var(--c-border);
}
.sc-title {
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
}
.sc-sub {
  margin: 4px 0 0;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-muted);
}
.sc-warn {
  color: var(--c-warning);
}
.sc-close {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  padding: 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.sc-close:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.sc-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 12px 20px 20px;
}
.sc-rec {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  margin-bottom: 10px;
  border: 1px dashed var(--c-accent);
  border-radius: var(--radius-sm);
  font-size: var(--fs-14);
  color: var(--c-text);
}
.sc-rec-combo {
  font-weight: 600;
}
.sc-err {
  margin: 0 0 10px;
  font-size: var(--fs-12);
  color: var(--c-danger);
}
.sc-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.sc-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 0;
  border-bottom: 1px solid var(--c-border);
}
.sc-label {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-14);
  color: var(--c-text);
}
.sc-key {
  flex: 0 0 auto;
  min-width: 96px;
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-text);
  border-radius: var(--radius-sm);
  padding: 5px 10px;
  font-size: var(--fs-12);
  cursor: pointer;
}
.sc-key:hover {
  background: var(--c-hover);
}
.sc-key.is-rec {
  border-color: var(--c-accent);
  border-style: dashed;
}
.sc-key.is-reserved {
  color: var(--c-warning);
}
.sc-tag {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-warning);
}
.sc-reset,
.sc-reset-ph {
  flex: 0 0 auto;
  /* 4.5：重置按钮是图标按钮，取令牌尺寸；占位块同尺寸，否则该列宽度会随
   * "有没有被改过"在两档之间跳。 */
  width: var(--tap-min);
  height: var(--tap-min);
  display: flex;
  align-items: center;
  justify-content: center;
}
.sc-reset {
  border: 0;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.sc-reset:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.sc-note {
  margin: 14px 0 0;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-muted);
}
</style>
