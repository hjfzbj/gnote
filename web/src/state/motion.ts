import { ref } from 'vue'

/*
 * 【第十一轮 · 动效偏好】把「是否减动效」从纯媒体查询变成**可覆盖的应用偏好**。
 *
 * 为什么必须有这一层（用户连续两轮反馈「感觉不到任何动画」的真因）：
 *   Windows「调整为最佳性能」会关闭客户端区域动画（本机实测
 *   VisualFXSetting=2、MinAnimate=0、TaskbarAnimations=0），Chromium 因此
 *   上报 `prefers-reduced-motion: reduce`。而项目原先的 reduced-motion 规则
 *   用 `!important` 把 `transition-property` 限定到不含 transform / clip-path，
 *   并把 `transition-duration` 压成 0.01ms —— 等于**把全部动画从根上抹掉**。
 *   于是无论动画参数怎么调、位移怎么加，用户看到的都是瞬时跳变；
 *   而我们的 CDP 判据一律用 `Emulation.setEmulatedMedia` 强制 no-preference
 *   采样，所以「全绿」是**判据假设了前置条件**造成的假绿。
 *
 * 行业口径（macOS「减少动态效果」、Notion / Linear / VS Code 的动效开关）：
 *   系统偏好是**默认值**，不是不可更改的判决；应用应允许用户覆盖。
 *
 * 本模块只做三件事：
 *   ① 读一个纯本地偏好（system / full / reduced）；
 *   ② 把**解析结果**写到 `<html data-motion="full|reduce">`，作为 CSS 唯一判据；
 *   ③ 监听系统偏好变化，实时重算。
 *
 * 不进服务端 preferences：动效是「这台设备/这个浏览器」的呈现偏好，
 * 跨设备同步反而会把书房里关掉动效的选择强加给笔记本（与主题不同）。
 *
 * ── 【第十二轮】默认值从 `system` 改成 `full` ──────────────────────────
 *
 * 用户的第三/第四轮反馈是同一条："面板弹出收起、侧栏折叠没有动画，跟改之前
 * 一模一样"。前一轮把根因定位对了（本机 reduce 把过渡压成 0.01ms），但给出
 * 的治疗是"去设置页选完整动画"—— **默认值仍是 system**，所以用户什么都不做
 * 的时候，看到的还是零动画。等于把 bug 从"全站无动画"改成"默认无动画，需
 * 要你自己去翻设置"。
 *
 * 为什么默认不再是「跟随系统」：
 *   · Windows「调整为最佳性能」只关了**窗口**最小化/淡出动画（本机实测
 *     VisualFXSetting=2、MinAnimate=0），Chromium 却把它映射成
 *     `prefers-reduced-motion: reduce`。用户想关的是任务栏动画，不是应用内
 *     的 28px 面板位移 —— 这条系统信号在 Windows 上噪声极大；
 *   · 本项目的动效是组件级小位移（28px / 240ms）与淡入，不存在视差、缩放、
 *     大幅运动这类真正会引发前庭不适的形态（见 styles/motion.css 的口径）；
 *   · 行业内桌面笔记应用（Obsidian、Bear、Craft）默认就播过渡，不读系统
 *     的 reduced-motion —— 那是浏览器 Web 内容的规范，不是桌面应用习惯。
 *
 * 「跟随系统」与「减少动画」都保留为显式选项：真正需要减少动效的用户在
 * 设置 → 外观 里一键切过去，且选择会持久化（`system` 也写入 localStorage，
 * 否则删键后回落到 full，这个档位就成了"选完刷新即失效"的假开关）。
 */
export type MotionMode = 'system' | 'full' | 'reduced'

const STORAGE_KEY = 'ui:motion'
const ALLOWED: readonly MotionMode[] = ['system', 'full', 'reduced']

/** 无本地偏好时的生效档位。见上方注释：位移动画是默认体验。 */
const DEFAULT_MODE: MotionMode = 'full'

const mq: MediaQueryList | null =
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-reduced-motion: reduce)')
    : null

/** 系统当前是否要求减少动效（设置页要把它显示给用户，否则用户无从判断）。 */
export const systemPrefersReduced = ref<boolean>(mq?.matches === true)

function readMode(): MotionMode {
  try {
    const v = localStorage.getItem(STORAGE_KEY) as MotionMode | null
    return v && ALLOWED.includes(v) ? v : DEFAULT_MODE
  } catch {
    // 隐私模式下 localStorage 可能抛异常；动效不是关键功能，退回默认档。
    return DEFAULT_MODE
  }
}

/** 当前用户选择。设置页直接绑它，不需要再维护第二份状态。 */
export const motionMode = ref<MotionMode>(readMode())

/** 解析后的生效值：`data-motion` 只会出现这两个值。 */
export function effectiveMotion(): 'full' | 'reduce' {
  const reduced =
    motionMode.value === 'reduced' ||
    (motionMode.value === 'system' && systemPrefersReduced.value)
  return reduced ? 'reduce' : 'full'
}

function apply(): void {
  if (typeof document === 'undefined') return
  document.documentElement.setAttribute('data-motion', effectiveMotion())
}

export function setMotionMode(m: MotionMode): void {
  if (!ALLOWED.includes(m)) return
  motionMode.value = m
  try {
    /*
     * 三档一律写入。旧写法对 `system` 走 `removeItem`，看起来"清掉覆盖"，
     * 但在默认值改为 `full` 之后，删键等于**回落到 full** —— 用户选了
     * 「跟随系统」，刷新后变成「完整动画」，开关假了。写字符串才是持久化。
     */
    localStorage.setItem(STORAGE_KEY, m)
  } catch {
    /* 同上：写不进去也要让本次会话生效。 */
  }
  apply()
}

let installed = false

/**
 * 在 `createApp(...).mount()` **之前**同步调用：首屏第一帧就要有正确的
 * `data-motion`，否则 reduced-motion 兜底块会先按系统值渲染、JS 到位后再
 * 翻转一次，用户会看到一次无意义的动效闪变。
 */
export function installMotionPreference(): void {
  if (installed) return
  installed = true
  apply()
  if (!mq) return
  const onChange = (e: MediaQueryListEvent): void => {
    systemPrefersReduced.value = e.matches
    apply()
  }
  // Safari < 14 只有已废弃的 addListener；两条都留，避免整段监听失效。
  if (typeof mq.addEventListener === 'function') mq.addEventListener('change', onChange)
  else if (typeof mq.addListener === 'function') mq.addListener(onChange)
}
