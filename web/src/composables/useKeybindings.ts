// 4.7 / 5.13.1：**键位体系的唯一真源**。
//
// 为什么单独成文件：键位同时被四处消费 ——
//   ① 全局快捷键派发（App.vue 的 onKeydown）；
//   ② `Ctrl+/` 快捷键参考面板（列出全部键位 + 自定义）；
//   ③ 4.9 设置页的"快捷键"分类；
//   ④ 编辑器内的四个动作（findInNote / replaceInNote / focusMode / typewriter）
//      由 CM6 的 keymap 消费，但**显示**与**自定义**仍走这里。
// 键位串若各写一份，"改了设置页里的 Ctrl+K，实际生效的还是旧值"就是必然结果
// （5.13.1 明文要求"前端 `useKeybindings` 与后端校验共用同一套规则"）。
//
// 归属（5.16）：键位是**跨设备同步的偏好**，存服务端 `preferences.keybindings`，
// **只存与默认值不同的项**，缺失的键回落到本文件的 DEFAULT。
//
// 【为什么不引入按键库】需求只有"解析一串组合键 + 比对"，`tinykeys` /
// `hotkeys-js` 之类的库带来的是依赖与它们自己的匹配语义（对 `Alt+←`、
// `Ctrl+/` 这类写法支持不一），自己写 40 行就够，且与后端校验规则同源。

import { ref, watch } from 'vue'
import { api } from '../api/client'

/** 5.13.1 键位表的 14 个动作。 */
export type ActionId =
  | 'save'
  | 'search'
  | 'commandPalette'
  | 'newNote'
  | 'quickCapture'
  | 'findInNote'
  | 'replaceInNote'
  | 'focusMode'
  | 'togglePreview'
  | 'toggleSidebar'
  | 'navBack'
  | 'navForward'
  | 'showShortcuts'
  | 'typewriter'

/** 动作的中文名（参考面板与设置页共用，不各写一份标签）。 */
export const ACTION_LABELS: Record<ActionId, string> = {
  save: '保存',
  search: '搜索笔记',
  commandPalette: '命令面板',
  newNote: '新建笔记',
  quickCapture: '快速捕获',
  findInNote: '笔记内查找',
  replaceInNote: '笔记内替换',
  focusMode: '专注模式',
  togglePreview: '切换编辑 / 预览',
  toggleSidebar: '开关侧边栏',
  navBack: '导航后退',
  navForward: '导航前进',
  showShortcuts: '快捷键参考',
  typewriter: '打字机模式',
}

/** 5.13.1 默认键位表（**逐条照抄方案书**，改这里之前先改方案书）。 */
export const DEFAULT_BINDINGS: Record<ActionId, string> = {
  save: 'Ctrl+S',
  search: 'Ctrl+K',
  commandPalette: 'Ctrl+P',
  newNote: 'Alt+N',
  quickCapture: 'Alt+Q',
  findInNote: 'Ctrl+F',
  replaceInNote: 'Ctrl+H',
  focusMode: 'Alt+Z',
  togglePreview: 'Ctrl+Shift+M',
  toggleSidebar: 'Alt+S',
  navBack: 'Alt+Left',
  navForward: 'Alt+Right',
  showShortcuts: 'Ctrl+/',
  typewriter: 'Alt+Shift+Z',
}

/**
 * 5.13.1：浏览器保留、`preventDefault` 无效的键位。
 *
 * 它们**不可用作默认**，用户强行绑定时也要给出提示 —— 绑了之后按下去走的是
 * 浏览器行为，用户会以为"快捷键坏了"，而这种 bug 从代码上看毫无异常。
 *
 * 【第六十六轮 · 补齐】原来只有 7 条，漏掉的都是**浏览器/窗口管理器层面**处理的
 * 那批：用户把它们绑上之后按下去毫无反应，且没有任何报错。收录标准是"交给浏览器
 * 处理、页面拿不到可取消的 keydown"，不是"看起来像系统键"：
 *   · 窗口 / 标签页：Ctrl+N、Ctrl+T、Ctrl+W、Ctrl+Shift+N/T/W、Ctrl+Tab、
 *     Ctrl+Shift+Tab、Ctrl+1…9、Ctrl+0 —— 归浏览器窗口模型；
 *   · 地址栏 / 下载 / 开发者工具：Ctrl+L、Ctrl+J、Ctrl+Shift+I/J/C；
 *   · 退出与全屏：Ctrl+Shift+Q、Alt+F4、F11。
 *
 * 【刻意不收的两类】：
 *   · `Ctrl+K`（搜索笔记）、`Ctrl+P`（命令面板）、`Ctrl+E` 这类**地址栏搜索键** ——
 *     它们是否可拦取决于浏览器版本，而 Gmail / Google Docs 长期拦下 Ctrl+K，
 *     说明多数浏览器会把 keydown 交给页面；把它们列入禁止会无端砍掉用户的选择。
 *     默认表里 `Ctrl+K` 仍是"搜索"（Linear / Slack / GitHub 同一口径）。
 *   · `Ctrl+F` / `Ctrl+H` / `Ctrl+S`：浏览器在**页面内**的查找与保存可以被拦，
 *     且业界（Obsidian / VS Code / Word）就是这么用的。
 */
export const RESERVED_COMBOS: string[] = [
  // 窗口 / 标签页
  'Ctrl+N',
  'Ctrl+Shift+N',
  'Ctrl+T',
  'Ctrl+Shift+T',
  'Ctrl+W',
  'Ctrl+Shift+W',
  'Ctrl+Tab',
  'Ctrl+Shift+Tab',
  'Ctrl+0',
  'Ctrl+1',
  'Ctrl+2',
  'Ctrl+3',
  'Ctrl+4',
  'Ctrl+5',
  'Ctrl+6',
  'Ctrl+7',
  'Ctrl+8',
  'Ctrl+9',
  // 地址栏 / 下载 / 开发者工具 / 书签栏
  'Ctrl+L',
  'Ctrl+J',
  'Ctrl+Shift+I',
  'Ctrl+Shift+J',
  'Ctrl+Shift+C',
  'Ctrl+Shift+B',
  // 退出 / 全屏
  'Ctrl+Shift+Q',
  'Alt+F4',
  'F11',
]

export const ACTION_IDS = Object.keys(DEFAULT_BINDINGS) as ActionId[]

// ── 键位串 ↔ 事件 的互转（与后端校验共用同一套规则）─────────────────────

export interface Combo {
  ctrl: boolean
  alt: boolean
  shift: boolean
  meta: boolean
  /** 归一化后的键名：字母大写、`Arrow` 前缀去掉、`' '` → `Space`。 */
  key: string
}

/**
 * 把键盘事件归一化成键名。
 *
 * 三处必须归一，否则同一个按键在 Mac / Windows / 不同键盘布局下会得到不同的串：
 *   · 字母取大写（`e.key` 在按下 Shift 时是 `K`，不按是 `k`）；
 *   · `ArrowLeft` → `Left`（5.13.1 表里写的就是 `Alt+Left`）；
 *   · 空格 → `Space`（`' '` 放进键位串里既不可读也会被 trim 掉）。
 */
export function normalizeKey(e: KeyboardEvent): string {
  const k = e.key
  if (k === ' ') return 'Space'
  if (k.startsWith('Arrow')) return k.slice(5)
  if (k.length === 1) return k.toUpperCase()
  return k
}

/**
 * 5.13.1：修饰键顺序固定为 **Ctrl → Shift → Alt**（`Meta` 不在表内，排在最后）。
 *
 * 顺序不是排版偏好：键位串会被**存库**（`preferences.keybindings`）并拿去做
 * 冲突比对（前端 `conflictOf` 与后端 `keybindingsPref` 各比一次）。同一组合
 * 若两端拼出的顺序不同，"撞键"就永远判不出来 —— 而它恰恰是 5.13.1 明文要求
 * 拒绝的那一种输入。
 */
function modsOf(c: { ctrl: boolean; shift: boolean; alt: boolean; meta: boolean }): string[] {
  const parts: string[] = []
  if (c.ctrl) parts.push('Ctrl')
  if (c.shift) parts.push('Shift')
  if (c.alt) parts.push('Alt')
  if (c.meta) parts.push('Meta')
  return parts
}

/** 事件 → 键位串（录制用）。 */
export function eventToCombo(e: KeyboardEvent): string {
  return [
    ...modsOf({ ctrl: e.ctrlKey, shift: e.shiftKey, alt: e.altKey, meta: e.metaKey }),
    normalizeKey(e),
  ].join('+')
}

/**
 * 键位串 → 结构化。解析不了的串返回 null（不抛异常 —— 旧数据 / 手改的
 * preferences 里出现怪值是常态，抛异常会让整个键位体系不可用）。
 */
export function parseCombo(text: string): Combo | null {
  const raw = (text ?? '').trim()
  if (!raw) return null
  const seg = raw.split('+').map((s) => s.trim()).filter(Boolean)
  if (seg.length === 0) return null
  const key = seg[seg.length - 1]
  const mods = new Set(seg.slice(0, -1).map((m) => m.toLowerCase()))
  const combo: Combo = {
    ctrl: mods.has('ctrl'),
    alt: mods.has('alt'),
    shift: mods.has('shift'),
    meta: mods.has('meta') || mods.has('cmd'),
    key: key.length === 1 ? key.toUpperCase() : key,
  }
  /*
   * **无修饰键的单独字母 / 数字不可绑定**：否则在输入框里打字就会触发命令
   * （业界称为"裸键劫持"，是自定义快捷键最常见的严重缺陷）。唯一例外是
   * 功能键与 `Space` 这类不产生字符的键 —— 但本方案 14 个动作无一使用裸键，
   * 故直接拒绝，规则简单且无歧义。
   */
  if (!combo.ctrl && !combo.alt && !combo.meta) return null
  return combo
}

/** 键位串的规范化输出（用于存库与比对，避免"ctrl+s" 与 "Ctrl+S" 两份写法）。 */
export function formatCombo(combo: Combo): string {
  return [...modsOf(combo), combo.key].join('+')
}

/** 事件是否命中该键位串。 */
export function matches(comboText: string, e: KeyboardEvent): boolean {
  const c = parseCombo(comboText)
  if (!c) return false
  if (c.ctrl !== e.ctrlKey) return false
  if (c.alt !== e.altKey) return false
  if (c.shift !== e.shiftKey) return false
  if (c.meta !== e.metaKey) return false
  /*
   * 字母比对**忽略大小写**：`Shift` 已在修饰键里单独比对过了，`e.key` 在按下
   * Shift+K 时返回 `'K'`，若再要求大小写一致，`Ctrl+Shift+K` 会永远匹配不上。
   */
  return c.key.toLowerCase() === normalizeKey(e).toLowerCase()
}

// ── 用户自定义（服务端 preferences，跨设备同步）───────────────────────

/** 只存**与默认值不同**的项（5.13.1）。 */
const custom = ref<Partial<Record<ActionId, string>>>({})
const loaded = ref(false)

export function keybindingsLoaded(): boolean {
  return loaded.value
}

/** 从服务端读取自定义键位。读失败一律回落默认值（键位不可用不能挡住应用）。 */
export async function loadKeybindings(): Promise<void> {
  try {
    const res = await api.get<{ keybindings?: Record<string, string> }>('/api/preferences')
    const src = res?.keybindings ?? {}
    const next: Partial<Record<ActionId, string>> = {}
    for (const id of ACTION_IDS) {
      const v = src[id]
      if (typeof v === 'string' && parseCombo(v)) next[id] = v
    }
    custom.value = next
  } catch {
    custom.value = {}
  }
  loaded.value = true
}

/** 当前生效的键位（自定义优先，缺失回落默认）。 */
export function bindingFor(action: ActionId): string {
  return custom.value[action] ?? DEFAULT_BINDINGS[action]
}

/**
 * 键位串 → **CodeMirror 6 的 key 格式**。
 *
 * 两套语法不同，必须显式转换，否则自定义键位在编辑器内不生效：
 *   · 修饰键：本项目用 `Ctrl`，CM6 用 `Mod`（`Mod` = Mac 上的 `Cmd`、其它平台的 `Ctrl`，
 *     正是"Ctrl 在 Mac 上对应 Cmd"的平台惯例，与浏览器默认一致）；
 *   · 分隔符：本项目 `+`，CM6 `-`；
 *   · 键名：**字母必须小写** —— CM6 匹配的是 `e.key` 原值，按 f 时是 `'f'`，
 *     写成 `Mod-F` 只在按下 Shift+F 时才命中。
 *
 * `parseCombo` 已经把 `ArrowLeft` 归一成 `Left`、`' '` 归一成 `Space`，
 * 与 CM6 的键名表一致，故这里不必再处理。
 *
 * 解析失败返回 null（调用方应回落默认键位，而不是绑一个空串 —— 空串会被
 * CM6 当成"匹配任意键"，后果比不绑严重得多）。
 */
export function comboToCM6(comboText: string): string | null {
  const c = parseCombo(comboText)
  if (!c) return null
  const parts: string[] = []
  // `Ctrl` → `Mod`；`Meta`（Cmd）保持 `Meta`；`Alt` / `Shift` 直转。
  if (c.ctrl) parts.push('Mod')
  if (c.meta) parts.push('Meta')
  if (c.alt) parts.push('Alt')
  if (c.shift) parts.push('Shift')
  const key = c.key.length === 1 ? c.key.toLowerCase() : c.key
  return [...parts, key].join('-')
}

/**
 * 订阅键位变更。**编辑器内键位必须靠它才能随设置页的改动即时生效** ——
 * CM6 的 keymap 是在 `EditorState.create` 时静态装配的，不 reconfigure 的话
 * 用户改完键位要重开笔记才生效，表现为"改了没反应"。
 *
 * 返回一个取消订阅函数，由调用方在卸载时调用。
 */
export function onBindingsChange(fn: () => void): () => void {
  const stop = watch(custom, fn, { deep: true })
  return stop
}

export function isCustomized(action: ActionId): boolean {
  return custom.value[action] !== undefined
}

/** 该组合是否落在浏览器保留键上。 */
export function isReserved(combo: Combo | string): boolean {
  const c = typeof combo === 'string' ? parseCombo(combo) : combo
  if (!c) return false
  return RESERVED_COMBOS.includes(formatCombo(c))
}

/** 与其它动作撞键（返回撞上的动作 id；无冲突返回 null）。 */
export function conflictOf(action: ActionId, comboText: string): ActionId | null {
  const c = parseCombo(comboText)
  if (!c) return null
  const target = formatCombo(c)
  for (const id of ACTION_IDS) {
    if (id === action) continue
    if (formatCombo(parseCombo(bindingFor(id))!) === target) return id
  }
  return null
}

export interface BindingCheck {
  ok: boolean
  /** 失败原因（可直接展示给用户）。 */
  reason: string
}

/** 保存前的校验：解析 / 保留键 / 冲突 三条（5.13.1 要求"保存时校验并拒绝"）。 */
export function checkBinding(action: ActionId, comboText: string): BindingCheck {
  const c = parseCombo(comboText)
  if (!c) return { ok: false, reason: '键位无效：至少需要一个 Ctrl / Alt / Meta 修饰键' }
  if (isReserved(c)) {
    return { ok: false, reason: `${formatCombo(c)} 是浏览器保留键，浏览器不会把它交给网页` }
  }
  const hit = conflictOf(action, formatCombo(c))
  if (hit) {
    return { ok: false, reason: `与「${ACTION_LABELS[hit]}」冲突，请先改掉另一个` }
  }
  return { ok: true, reason: '' }
}

/**
 * 写入自定义键位（整表一起写：`keybindings` 是一个 JSON 对象，
 * 单键 PATCH 语义后端不提供）。
 */
export async function saveBinding(action: ActionId, comboText: string): Promise<BindingCheck> {
  const check = checkBinding(action, comboText)
  if (!check.ok) return check
  const c = parseCombo(comboText)!
  const next: Partial<Record<ActionId, string>> = { ...custom.value, [action]: formatCombo(c) }
  try {
    await api.put('/api/preferences', { keybindings: next })
    custom.value = next
  } catch (e) {
    return { ok: false, reason: e instanceof Error ? e.message : '保存失败' }
  }
  return { ok: true, reason: '' }
}

/** 恢复某一项为默认（从自定义表里移除，而不是写入默认串）。 */
export async function resetBinding(action: ActionId): Promise<void> {
  const next: Partial<Record<ActionId, string>> = { ...custom.value }
  delete next[action]
  try {
    await api.put('/api/preferences', { keybindings: next })
    custom.value = next
  } catch {
    /* 写失败保留内存里的旧值：键位不会因此变成"显示已重置、实际没重置" */
  }
}

/** 参考面板 / 设置页要列全表，给一个快照函数避免各处自己拼。 */
export function bindingRows(): { id: ActionId; label: string; combo: string; custom: boolean }[] {
  return ACTION_IDS.map((id) => ({
    id,
    label: ACTION_LABELS[id],
    combo: bindingFor(id),
    custom: isCustomized(id),
  }))
}

/**
 * 展示用的键位串（跨平台可读）。
 *
 * macOS 上 `Ctrl` 应显示为 `⌃`、`Meta` 为 `⌘` —— 但本项目的默认键位全部用
 * `Ctrl` / `Alt`（5.13.1 表），而 macOS 的 `Ctrl` 键在物理位置上就是 PC 的
 * `Ctrl`，直接显示 `Ctrl` 不会误导。故这里只做一件事：把 `Meta` 显示成 `Cmd`，
 * 避免用户看到"Meta"不知道是哪个键。
 */
export function prettyCombo(comboText: string): string {
  return comboText.replace(/\bMeta\b/g, 'Cmd').replace(/\bLeft\b/g, '←').replace(/\bRight\b/g, '→')
}
