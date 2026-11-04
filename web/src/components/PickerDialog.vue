<script setup lang="ts">
// 4.4.3.1 右键菜单里"移动到…" / "合并至…"的目标选择。
//
// 这两个动作的共同点：菜单**不能直接完成**（要先选一个目标），而下拉子菜单
// 在右键菜单里会带来"移动鼠标跨过兄弟项即关闭"的经典问题。故走模态选择。
//
// 4.12：遮罩点击与 `Esc` 都要能关闭，且**必须有取消** —— 合并是不可逆动作，
// 没有出口的对话框等于把用户锁死在一次误操作里。
//
// 【第三十七轮 · 交互重做】原实现每行前面是一枚原生 `<input type="radio">`：
// 单选圆点在"选择列表"里是多余的视觉噪音（用户报"每个文件夹前面有个单选，
// 这个影响体验"），且原生圆点在各浏览器/缩放下的直径与对齐都不受控。
//
// 行业口径（Notion 的 Move to、Evernote 的 Move note to notebook、VS Code 的
// 选择对话框、macOS 的打开面板一致）：**行本身就是控件** —— 点整行即选中，
// 选中行的背景变深一档、行尾出现一枚对勾；底部主按钮负责提交。
// 选框（radio）只用于"一组独立的小选项"（如设置里的单选项），
// 不用于"从一列目标里挑一个"的列表。
//
// 另补两件与"多目标"直接相关的事：
//   · **搜索框**（选项超过 SEARCH_MIN 项时出现）：文件夹/笔记一多，滚动找一项
//     比滚动条本身更慢（Notion / Evernote 同款）；
//   · **每次打开清空选中**：原实现 `picked` 跨次保留，第二次打开"合并至…"时
//     上一次的目标仍处于选中态 —— 一路 Enter 就会把源笔记合进上次那个目标，
//     这类"默认值恰好是个破坏性动作"的默认值不该存在。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Check } from '@lucide/vue'

interface PickOption {
  key: string
  text: string
}

const props = defineProps<{
  open: boolean
  title: string
  options: PickOption[]
  confirmText?: string
}>()

const emit = defineEmits<{
  (e: 'pick', key: string): void
  (e: 'close'): void
}>()

const picked = ref<string | null>(null)
/** 搜索词（选项多时才渲染输入框，见 SEARCH_MIN）。 */
const keyword = ref('')

/**
 * 超过这个数量才给搜索框。
 *
 * 5~8 项时一屏就能看完，多一个输入框只是多一次"要不要先打字"的犹豫；
 * 超过一屏（本弹窗 max-height 70dvh，约 12 行）就必须能定位。
 */
const SEARCH_MIN = 8

const showSearch = computed(() => props.options.length > SEARCH_MIN)

const visibleOptions = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  if (k === '') return props.options
  return props.options.filter((o) => o.text.toLowerCase().includes(k))
})

function onKey(e: KeyboardEvent): void {
  if (!props.open) return
  if (e.key === 'Escape') {
    emit('close')
    return
  }
  // ↑↓ 在候选里移动：列表选择器的通用键盘模型（WAI-ARIA listbox）。
  // 只在**弹出层内**响应，避免抢走别处的方向键。
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    const list = visibleOptions.value
    if (list.length === 0) return
    e.preventDefault()
    const i = picked.value === null ? -1 : list.findIndex((o) => o.key === picked.value)
    const next = e.key === 'ArrowDown'
      ? (i + 1 >= list.length ? 0 : i + 1)
      : (i <= 0 ? list.length - 1 : i - 1)
    picked.value = list[next].key
    // 保证键盘选中项可见（长列表下否则会选出视野）。
    const el = boxEl.value?.querySelector<HTMLElement>('.pick-item.is-picked')
    el?.scrollIntoView({ block: 'nearest' })
  }
}

// ── 4.12 + 4.13：焦点进入并在关闭后归还 ────────────────────────────────
//
// 【第四轮代码审查补录】此前只有 `Esc`，没有焦点管理。4.13 明写"模态框焦点
// 不逃逸（`Esc` 关闭并归还焦点）"。
//
// 焦点默认落在**取消**（4.12：破坏性操作的主按钮为危险色、默认焦点在取消）。
// 本组件的两个用途（合并至… / 移动到… / 改色）中，合并不可逆（5.2：源笔记
// 进回收站），误触发的代价不对称，故默认停在取消。
const boxEl = ref<HTMLElement | null>(null)
const searchEl = ref<HTMLInputElement | null>(null)
let prevFocus: HTMLElement | null = null

function focusIn(): void {
  prevFocus = document.activeElement as HTMLElement | null
  // 有搜索框时焦点进搜索框（用户的多目标场景第一诉求是"找到它"），
  // 否则落在取消（破坏性操作的默认出口）。
  const target = searchEl.value ?? boxEl.value?.querySelector<HTMLElement>('.pick-cancel')
  ;(target ?? boxEl.value)?.focus()
}

function restoreFocus(): void {
  prevFocus?.focus?.()
  prevFocus = null
}

// 本组件是**常驻挂载**的（遮罩层用 v-if 控制显隐），故焦点管理挂在
// `open` 的变化上，而不是 onMounted —— 后者只在组件创建时跑一次。
// 4.12：模态框打开时**锁滚动**。挂在 `open` 上（本组件是常驻挂载的，
// 挂 onMounted 等于没做 —— 第 4 轮处理焦点管理时已踩过一次）。
let prevBodyOverflow = ''

watch(
  () => props.open,
  (v) => {
    if (v) {
      // 【第三十七轮】每次打开都从"未选"开始（理由见文件头）。
      picked.value = null
      keyword.value = ''
      prevBodyOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
      requestAnimationFrame(focusIn)
    } else {
      document.body.style.overflow = prevBodyOverflow
      restoreFocus()
    }
  },
)

// 搜索词缩小了候选后，已选中项可能不在候选里 —— 清掉，避免"看不见的选中项"
// 被主按钮提交（用户以为没选，实际移动到了上一次点的那一项）。
watch(keyword, () => {
  if (picked.value === null) return
  if (!visibleOptions.value.some((o) => o.key === picked.value)) picked.value = null
})

onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  // 带遮罩关闭时兜底解锁：否则组件被卸载而 body 还留着 overflow: hidden。
  if (props.open) document.body.style.overflow = prevBodyOverflow
  restoreFocus()
})

function confirm(): void {
  if (!picked.value) return
  emit('pick', picked.value)
  emit('close')
}

/** 双击行 = 选中并提交（桌面文件选择面板的通用约定）。 */
function pickAndConfirm(key: string): void {
  picked.value = key
  confirm()
}
</script>

<template>
  <!--
    Teleport 到 body：本组件挂在 SidebarNav 里，而侧边栏在 ≤1080px 是
    `transform: translateX(-100%)` 的抽屉 —— 变换后的祖先会篡夺 `position: fixed`
    的包含块，让整个遮罩层被定位到屏幕外（与 ConfirmDialog 同源，见那里的说明）。
  -->
  <Teleport to="body">
    <div v-if="open" class="pick-mask" @click.self="emit('close')">
      <div ref="boxEl" class="pick" role="dialog" aria-modal="true" :aria-label="title" tabindex="-1">
        <p class="pick-title">{{ title }}</p>

        <div v-if="showSearch" class="pick-search">
          <input
            ref="searchEl"
            v-model="keyword"
            type="search"
            class="pick-search-input field-input"
            placeholder="搜索…"
            aria-label="搜索目标"
          />
        </div>

        <ul class="pick-list" role="listbox" :aria-label="title">
          <li v-for="o in visibleOptions" :key="o.key" role="none">
            <button
              class="pick-item"
              :class="{ 'is-picked': picked === o.key }"
              type="button"
              role="option"
              :aria-selected="picked === o.key"
              @click="picked = o.key"
              @dblclick="pickAndConfirm(o.key)"
            >
              <span class="pick-text">{{ o.text }}</span>
              <!-- 行尾对勾只是"已选中"的可视标记，读屏靠 aria-selected。 -->
              <Check v-if="picked === o.key" class="pick-check" :size="16" aria-hidden="true" />
            </button>
          </li>
        </ul>
        <div v-if="visibleOptions.length === 0" class="pick-empty">
          {{ options.length === 0 ? '暂无可选目标' : '没有匹配的目标' }}
        </div>

        <div class="pick-acts">
          <button class="pick-btn pick-cancel" type="button" @click="emit('close')">取消</button>
          <button
            class="pick-btn pick-primary"
            type="button"
            :disabled="!picked"
            @click="confirm"
          >
            {{ confirmText ?? '确定' }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.pick-mask {
  position: fixed;
  inset: 0;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  display: flex;
  align-items: center;
  justify-content: center;
  /* 4.6：模态 1000。 */
  z-index: var(--z-modal, 1000);
}
.pick {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  width: min(440px, 92vw);
  /*
   * 【第五轮】`70dvh`：移动端地址栏 / 软键盘会改变可视高度，`vh` 按大视口取值，
   * 抽屉会伸到可视区之外。先写 vh 作旧浏览器回退。
   */
  max-height: 70vh;
  max-height: 70dvh;
  display: flex;
  flex-direction: column;
  padding: var(--sp-4);
  /* 阴影与圆角一起表达"浮起"（与设置面板同层级）。 */
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
}
.pick-title {
  margin: 0 0 var(--sp-2);
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
.pick-search {
  margin-bottom: var(--sp-2);
}
/* `.field-input` 给基础外观（内凹底色 + 焦点环），这里只补尺寸。 */
.pick-search-input {
  width: 100%;
  min-height: var(--tap-min);
  padding: 0 var(--sp-3);
  font-size: var(--fs-14);
}
.pick-list {
  list-style: none;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  flex: 1 1 auto;
  min-height: 0;
  /* 列表与弹窗边框之间留一点气，避免首行贴着标题。 */
  margin-block: 2px;
}
.pick-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 36px;
  padding: 0 var(--sp-2);
  /* 行本身是按钮：清掉浏览器默认外观，视觉交给下面的状态色。 */
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font: inherit;
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--transition);
}
.pick-item:hover {
  background: var(--c-hover);
}
/*
 * 选中态用 `--c-active` 而不是 accent 描边：这是**列表里的当前位置**，
 * 与侧栏当前项同一语义、同一档色（第 36 轮把这个槽位补进了主题）。
 */
.pick-item.is-picked {
  background: var(--c-active);
  font-weight: 500;
}
.pick-text {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pick-check {
  flex: 0 0 auto;
  color: var(--c-accent);
}
.pick-empty {
  color: var(--c-muted);
  font-size: var(--fs-14);
  padding: 8px 6px;
}
.pick-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 12px;
}
.pick-btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  border-radius: var(--radius-xs);
  padding: 0 14px;
  min-height: var(--tap-min);
  font-size: var(--fs-14);
  cursor: pointer;
  transition:
    background-color var(--transition),
    border-color var(--transition),
    color var(--transition),
    opacity var(--transition);
}
.pick-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.pick-btn:active:not(:disabled) {
  background: var(--c-active);
}
/*
 * 主按钮原先与次按钮**完全同色**（`.pick-primary` 只有 disabled 规则），
 * 于是"确定"看起来和"取消"一样，用户得读文字才能分辨哪个是主操作 ——
 * 4.12 要求的"主按钮实心"在这里没落地。
 */
.pick-primary {
  background: var(--c-accent);
  border-color: var(--c-accent);
  color: var(--c-on-accent, #fff);
  font-weight: 500;
}
.pick-primary:hover:not(:disabled) {
  background: var(--c-accent-hover, var(--c-accent));
  border-color: var(--c-accent-hover, var(--c-accent));
}
.pick-primary:active:not(:disabled) {
  background: var(--c-accent-hover, var(--c-accent));
}
.pick-primary:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
</style>
