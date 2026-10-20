<script setup lang="ts">
// 4.4.1 ④ / 4.6.1：**设置窗体**（全局唯一，第二十轮落地）。
//
// ── 布局口径（Salt Design System「Preferences Dialog」+ VS Code / Zed 设置）──
//
// 行业最佳实践的三件套，本窗体按此实现：
//   ① **左分类导航 + 右内容Pane**：设置是会持续增长的东西（本批只有"外观"，
//      第 5 批起编辑器 / 快捷键 / 备份等会陆续进来），导航与内容分离后新增
//      分类只是往 CATEGORIES 加一行，不动布局；
//   ② **即时生效，无保存按钮栏**：Salt 明文"改完即生效的偏好不需要按钮栏，
//      有保存栏反而多一步确认"。主题正是这类 —— 点击卡片立刻换肤，OS 深浅
//      变化立刻跟随，关闭窗体只是"看完就走"；
//   ③ **关闭按钮在右上角**（同上，即时生效时的标准做法），Esc / 点遮罩均可
//      关闭，焦点进入窗体、关闭后归还给打开它的按钮（4.12 / 4.13）。
//
// ── 主题选择（4.6.1，第二十轮 6 套体系）──
//
// 交互对齐 VS Code 的 Color Theme 选择器 + macOS 外观设置：
//   · **跟随系统**开关：开着时按 OS 深浅自动切换，并分别指定"浅色时用哪套 /
//     深色时用哪套"（VS Code preferredLight/DarkColorTheme 同款模型）；
//   · 关着时直接显式选一套；从"跟随系统"关下来时保留**当前正在呈现**的那套
//     （GitHub 同口径，不会发生一次视觉跳变）；
//   · 每套主题一张**缩略卡**（ThemeCard 组件）：静态 swatch 展示该套的画布 /
//     表面 / 文字 / 交互色，选中态用强调色描边 + 对勾。卡片而不是下拉框：
//     6 套配色的第一辨识维度是**颜色本身**，下拉框把它藏起来了
//     （macOS / Windows 个性化均用卡片）。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Palette, X } from '@lucide/vue'
import {
  DARK_THEME_IDS,
  LIGHT_THEME_IDS,
  THEMES,
  resolvedTheme,
  setTheme,
  setThemeDark,
  setThemeLight,
  systemDark,
  theme,
  themeDark,
  themeLight,
  type ThemeId,
} from '../theme'
import ThemeCard from './ThemeCard.vue'

const props = defineProps<{
  /** false 时不渲染（与 ConfirmDialog 同形态：由调用方持有开合状态）。 */
  open: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

/**
 * 分类导航。当前只有"外观"一项，但**结构先立住**：第 5 批起编辑器 / 快捷键 /
 * 备份等分类各自加一行即可，右侧内容按 active 分流，布局零改动。
 */
const CATEGORIES: { id: string; label: string }[] = [{ id: 'appearance', label: '外观' }]
const activeCategory = ref('appearance')

const dialogEl = ref<HTMLElement | null>(null)
const switchEl = ref<HTMLElement | null>(null)

// ── 模态通用行为（与 ConfirmDialog 同口径，4.12 / 4.13）───────────────────
let prevOverflow = ''
let prevFocus: HTMLElement | null = null

function lockScroll(): void {
  prevOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
}
function unlockScroll(): void {
  document.body.style.overflow = prevOverflow
}

function onOpen(): void {
  prevFocus = document.activeElement as HTMLElement | null
  lockScroll()
  document.addEventListener('keydown', onKeydown, true)
  // 默认焦点落在"跟随系统"开关：它是本窗体的主控件（4.12：默认焦点给最主要
  // 或最安全的动作；主题选择无破坏性，取主控件而非取消位）。等一帧：
  // 打开与挂载在同一拍时，按钮尚未进入 DOM。
  window.requestAnimationFrame(() => switchEl.value?.focus())
}

function onClose(): void {
  document.removeEventListener('keydown', onKeydown, true)
  unlockScroll()
  // 归还焦点：不归还的话读屏用户会被扔回文档开头。
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
}

watch(
  () => props.open,
  (v) => {
    if (v) onOpen()
    else onClose()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (props.open) onClose()
})

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
    return
  }
  // 焦点陷阱：Tab 只在框内循环（4.13：模态框焦点不逃逸）。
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

// ── 主题选择逻辑 ────────────────────────────────────────────────────────

const followSystem = computed(() => theme.value === 'system')

/**
 * 跟随系统开关。
 *
 * 关 → 开：设 system，按 OS 深浅取 theme_dark / theme_light 呈现；
 * 开 → 关：保留**当前正在呈现**的那套（GitHub 同口径）—— 用户此刻看到的
 * 是什么，关掉跟随后就固定成什么，不发生视觉跳变。
 */
function toggleFollowSystem(): void {
  setTheme(followSystem.value ? resolvedTheme.value : 'system')
}

/** 点浅色卡：跟随系统开着 → 改"浅色时用"；关着 → 直接切到该主题。 */
function pickLight(id: ThemeId): void {
  if (followSystem.value) setThemeLight(id)
  else setTheme(id)
}

/** 点深色卡：跟随系统开着 → 改"深色时用"；关着 → 直接切到该主题。 */
function pickDark(id: ThemeId): void {
  if (followSystem.value) setThemeDark(id)
  else setTheme(id)
}

function isActive(id: ThemeId): boolean {
  if (followSystem.value) {
    return LIGHT_THEME_IDS.includes(id) ? themeLight.value === id : themeDark.value === id
  }
  return resolvedTheme.value === id
}

/** 当前呈现的展示名（窗体头部副标题用）。 */
const currentLabel = computed(() => {
  const t = THEMES[resolvedTheme.value]
  return followSystem.value
    ? `${t.label}（跟随系统·当前${systemDark.value ? '深色' : '浅色'}）`
    : t.label
})
</script>

<template>
  <!--
    模态框必须 Teleport 到 body：`position: fixed` 的包含块会被**有 transform /
    filter / will-change 的祖先**篡夺（侧边栏在 ≤1080px 是抽屉，整壳有
    --rail-shift 平移）。Teleport 后 fixed 重新以视口为包含块。与
    ConfirmDialog / ConflictDialog 同一口径。
  -->
  <Teleport to="body">
    <div v-if="open" class="st-mask" @click="emit('close')">
      <div
        ref="dialogEl"
        class="st-box"
        role="dialog"
        aria-modal="true"
        aria-label="设置"
        @click.stop
      >
        <!-- 头部：标题 + 当前主题副标题 + 右上角关闭钮（即时生效 → 无保存栏） -->
        <header class="st-head">
          <div class="st-head-text">
            <h2 class="st-title">设置</h2>
            <p class="st-sub">当前主题：{{ currentLabel }}</p>
          </div>
          <button
            type="button"
            class="st-close"
            aria-label="关闭设置"
            title="关闭设置（Esc）"
            @click="emit('close')"
          >
            <X :size="16" />
          </button>
        </header>

        <div class="st-body">
          <!-- ① 左：分类导航（当前仅"外观"；结构为后续分类预留） -->
          <nav class="st-nav" aria-label="设置分类">
            <button
              v-for="c in CATEGORIES"
              :key="c.id"
              type="button"
              class="st-nav-item"
              :class="{ 'is-active': activeCategory === c.id }"
              :aria-current="activeCategory === c.id ? 'page' : undefined"
              @click="activeCategory = c.id"
            >
              <Palette :size="15" class="st-nav-ico" />
              <span>{{ c.label }}</span>
            </button>
          </nav>

          <!-- ② 右：内容Pane -->
          <section class="st-pane" aria-label="外观设置">
            <h3 class="st-h3">主题</h3>
            <p class="st-desc">
              选择界面配色。开启"跟随系统"后，按操作系统的浅色 / 深色自动切换，
              并可分别为两者指定主题。
            </p>

            <!-- 跟随系统开关（macOS / iOS 开关形态） -->
            <div class="st-row">
              <div class="st-row-text">
                <span class="st-row-label">跟随系统</span>
                <span class="st-row-hint">按操作系统外观自动切换浅色 / 深色</span>
              </div>
              <button
                ref="switchEl"
                type="button"
                class="st-switch"
                role="switch"
                :aria-checked="followSystem ? 'true' : 'false'"
                :aria-label="`跟随系统，当前${followSystem ? '已开启' : '已关闭'}`"
                @click="toggleFollowSystem"
              >
                <span class="st-switch-dot" />
              </button>
            </div>

            <!-- 跟随系统开启：浅色 / 深色各选一套 -->
            <template v-if="followSystem">
              <div class="st-group" role="group" aria-label="跟随系统·浅色时使用的主题">
                <h4 class="st-h4">浅色时使用</h4>
                <div class="st-cards">
                  <ThemeCard
                    v-for="id in LIGHT_THEME_IDS"
                    :key="id"
                    :id="id"
                    :active="isActive(id)"
                    label-prefix="浅色主题"
                    @pick="pickLight"
                  />
                </div>
              </div>
              <div class="st-group" role="group" aria-label="跟随系统·深色时使用的主题">
                <h4 class="st-h4">深色时使用</h4>
                <div class="st-cards">
                  <ThemeCard
                    v-for="id in DARK_THEME_IDS"
                    :key="id"
                    :id="id"
                    :active="isActive(id)"
                    label-prefix="深色主题"
                    @pick="pickDark"
                  />
                </div>
              </div>
            </template>

            <!-- 跟随系统关闭：显式六选一（浅色 / 深色分组展示） -->
            <template v-else>
              <div class="st-group" role="group" aria-label="浅色主题">
                <h4 class="st-h4">浅色</h4>
                <div class="st-cards">
                  <ThemeCard
                    v-for="id in LIGHT_THEME_IDS"
                    :key="id"
                    :id="id"
                    :active="isActive(id)"
                    label-prefix="浅色主题"
                    @pick="pickLight"
                  />
                </div>
              </div>
              <div class="st-group" role="group" aria-label="深色主题">
                <h4 class="st-h4">深色</h4>
                <div class="st-cards">
                  <ThemeCard
                    v-for="id in DARK_THEME_IDS"
                    :key="id"
                    :id="id"
                    :active="isActive(id)"
                    label-prefix="深色主题"
                    @pick="pickDark"
                  />
                </div>
              </div>
            </template>
          </section>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
/* z-index 走 4.6 的模态档令牌（1000），不写死 —— 与 Toast（1100）分层。 */
.st-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
  padding: 16px;
}

.st-box {
  display: flex;
  flex-direction: column;
  width: min(760px, 100%);
  max-height: calc(100dvh - 32px);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.28);
  overflow: hidden;
}

/* ── 头部 ── */
.st-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 18px 20px 14px;
  border-bottom: 1px solid var(--c-border);
}
.st-head-text {
  min-width: 0;
}
.st-title {
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
}
.st-sub {
  margin: 2px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.st-close {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
  transition: background var(--transition), color var(--transition);
}
.st-close:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

/* ── 主体：左导航 + 右内容 ── */
.st-body {
  display: flex;
  min-height: 0;
  flex: 1 1 auto;
}

.st-nav {
  flex: 0 0 148px;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 14px 10px;
  border-right: 1px solid var(--c-border);
  background: var(--c-surface-2);
}
.st-nav-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
  transition: background var(--transition), color var(--transition);
}
.st-nav-item:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.st-nav-item.is-active {
  background: var(--c-selected-soft);
  color: var(--c-text);
  font-weight: 500;
}
.st-nav-ico {
  flex: 0 0 auto;
}

.st-pane {
  flex: 1 1 auto;
  min-width: 0;
  padding: 18px 22px 24px;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.st-h3 {
  margin: 0;
  font-size: var(--fs-16);
  font-weight: 600;
  color: var(--c-text);
}
.st-desc {
  margin: 4px 0 16px;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-muted);
}

/* ── 跟随系统开关行 ── */
.st-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
}
.st-row-text {
  min-width: 0;
}
.st-row-label {
  display: block;
  font-size: var(--fs-14);
  font-weight: 500;
  color: var(--c-text);
}
.st-row-hint {
  display: block;
  margin-top: 2px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

/* 开关：macOS / iOS 形态（44×26 轨道 + 20 圆点，开态滑右） */
.st-switch {
  flex: 0 0 auto;
  position: relative;
  width: 44px;
  height: 26px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: var(--c-border);
  cursor: pointer;
  transition: background var(--transition);
}
.st-switch[aria-checked='true'] {
  background: var(--c-accent);
}
.st-switch-dot {
  position: absolute;
  top: 3px;
  left: 3px;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: #ffffff;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.2);
  transition: transform var(--transition);
}
.st-switch[aria-checked='true'] .st-switch-dot {
  transform: translateX(18px);
}

/* ── 主题分组与卡片网格（卡片本体在 ThemeCard.vue）── */
.st-group {
  margin-top: 18px;
}
.st-h4 {
  margin: 0 0 10px;
  font-size: var(--fs-12);
  font-weight: 600;
  color: var(--c-muted);
  letter-spacing: 0.02em;
}
.st-cards {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 12px;
}

/* ── 响应式：窄屏收起左导航（当前只有一项分类，收起后内容全宽）──
 * 与 ConfirmDialog 同口径：<= 560px 视为窄 Dialog 档（模态自身宽度决定的
 * 断点，与 4.2 的页面断点是两回事，故这里用 px 直判）。 */
@media (max-width: 560px) {
  .st-nav {
    display: none;
  }
  .st-cards {
    grid-template-columns: repeat(2, 1fr);
  }
}
</style>
