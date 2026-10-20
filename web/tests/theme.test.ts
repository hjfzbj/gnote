// 4.6.1 主题体系（第二十轮：6 套 + 跟随系统三偏好模型）的回归测试。
//
// 覆盖三类真实后果：
//   · 注册表与 CSS 两处漂移 —— 前端 id 集合必须恰好 3 浅 + 3 深，每套元信息
//     完整（label / themeColor / dark / preview 五色），否则设置窗体渲染不出
//     卡片或 data-theme 落到没有变量块的 id 上（界面整体继承错值且不报错）；
//   · 跟随系统解析错边 —— system + OS 深色必须取 theme_dark、OS 浅色取
//     theme_light；取反的后果是"系统切深色、界面变浅色"；
//   · 显式主题被 OS 状态覆盖 —— 选了具体主题后它必须优先于 matchMedia，
//     否则"我明明选了深色，系统一换主题我的界面就变了"。
import { describe, expect, it } from 'vitest'
import { nextTick } from 'vue'
import {
  DARK_THEME_IDS,
  LIGHT_THEME_IDS,
  THEMES,
  type ThemeId,
  resolvedTheme,
  setTheme,
  setThemeDark,
  setThemeLight,
  systemDark,
} from '../src/theme'

describe('主题注册表', () => {
  it('恰好 6 套：3 浅 + 3 深，id 两数组不交且并集 = 注册表键', () => {
    const ids = Object.keys(THEMES) as ThemeId[]
    expect(ids.length).toBe(6)
    expect([...LIGHT_THEME_IDS].sort()).toEqual(['graphite', 'paper', 'sand'])
    expect([...DARK_THEME_IDS].sort()).toEqual(['espresso', 'graphite-dark', 'midnight'])
    expect(new Set([...LIGHT_THEME_IDS, ...DARK_THEME_IDS]).size).toBe(6)
    for (const id of ids) expect([...LIGHT_THEME_IDS, ...DARK_THEME_IDS]).toContain(id)
  })

  it('每套元信息完整：label / themeColor / dark / preview 五色', () => {
    for (const [id, t] of Object.entries(THEMES)) {
      expect(t.label, id).toBeTruthy()
      expect(t.themeColor, id).toMatch(/^#[0-9a-f]{6}$/)
      expect(typeof t.dark).toBe('boolean')
      expect(t.dark, id).toBe(DARK_THEME_IDS.includes(id as ThemeId))
      for (const k of ['bg', 'dim', 'surface', 'text', 'accent'] as const) {
        expect(t.preview[k], `${id}.${k}`).toMatch(/^#[0-9a-f]{6}$/)
      }
    }
  })

  it('深色三套的 theme-color 均为深色值、浅色三套均为浅色值（meta 语义）', () => {
    for (const id of DARK_THEME_IDS) expect(THEMES[id].themeColor).toBe(THEMES[id].preview.bg)
    for (const id of LIGHT_THEME_IDS) expect(THEMES[id].themeColor).toBe(THEMES[id].preview.bg)
  })
})

describe('主题解析', () => {
  it('system + OS 浅色 → theme_light', async () => {
    setTheme('system')
    setThemeLight('sand')
    setThemeDark('midnight')
    systemDark.value = false
    await nextTick()
    expect(resolvedTheme.value).toBe('sand')
  })

  it('system + OS 深色 → theme_dark', async () => {
    setTheme('system')
    setThemeLight('sand')
    setThemeDark('midnight')
    systemDark.value = true
    await nextTick()
    expect(resolvedTheme.value).toBe('midnight')
  })

  it('显式主题优先于 OS 状态', async () => {
    setTheme('espresso')
    systemDark.value = false
    await nextTick()
    expect(resolvedTheme.value).toBe('espresso')
    systemDark.value = true
    await nextTick()
    expect(resolvedTheme.value).toBe('espresso')
  })

  it('跟随系统开启时改 theme_light / theme_dark 立即改变解析结果', async () => {
    setTheme('system')
    systemDark.value = true
    setThemeDark('graphite-dark')
    await nextTick()
    expect(resolvedTheme.value).toBe('graphite-dark')
    setThemeDark('espresso')
    await nextTick()
    expect(resolvedTheme.value).toBe('espresso')
  })

  // 收尾：恢复默认设置，避免本文件的模块级单例状态影响同进程其它测试
  // （vitest 每个测试文件独立模块注册表，但同文件内顺序敏感，显式归位更稳）。
  it('归位：跟随系统 + 默认对', async () => {
    setTheme('system')
    setThemeLight('paper')
    setThemeDark('graphite-dark')
    systemDark.value = false
    await nextTick()
    expect(resolvedTheme.value).toBe('paper')
  })
})
