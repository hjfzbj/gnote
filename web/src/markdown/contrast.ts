// 第 30 轮 · 代码高亮的**对比度校正**（WCAG 2.1 AA）。
//
// 为什么需要它：Shiki 的配色来自 github-light / github-dark，而这两个主题里
// 本来就有低于 4.5:1 的 token 颜色 —— 实测浅色族常量色 #e36209 在 #ffffff 上
// 只有 3.49:1，深色族注释色 #6a737d 在 #24292e 上只有 3.05:1。
//
// 这类颜色在源码里长得完全正常（就是个十六进制），静态检查扫不出来；只有把
// 页面渲染出来、量真实的前景/背景才会暴露 —— 属于典型的"主题死角"。
//
// 处理原则：
//   · **只动达标的边界，不动达标的颜色**（ratio ≥ 4.5 原样返回，视觉零变化）；
//   · 往"远离背景"的方向微调（浅底变暗、深底变亮），不换色相；
//   · 浅 / 深两套各自独立校正（Shiki 双主题一次生成，两个变量各算各的）；
//   · 这是纯函数，可单测，不依赖 DOM。

import type { ShikiTransformer } from 'shiki/core'

/** WCAG AA 正文阈值。代码与普通正文同属"小号文字"，用 4.5 而不是 3.0。 */
export const AA_TEXT = 4.5

type RGB = [number, number, number]

function parseHex(hex: string): RGB | null {
  const m = /^#([0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return null
  const v = parseInt(m[1], 16)
  return [(v >> 16) & 255, (v >> 8) & 255, v & 255]
}

function toHex(rgb: RGB): string {
  const c = (n: number) => Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, '0')
  return `#${c(rgb[0])}${c(rgb[1])}${c(rgb[2])}`
}

/** WCAG 相对亮度（sRGB → 线性化后加权）。 */
export function luminance(rgb: RGB): number {
  const f = (x: number) => {
    const s = x / 255
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * f(rgb[0]) + 0.7152 * f(rgb[1]) + 0.0722 * f(rgb[2])
}

/** 两色对比度（1–21）。 */
export function contrastRatio(a: RGB, b: RGB): number {
  const l1 = luminance(a)
  const l2 = luminance(b)
  const hi = Math.max(l1, l2)
  const lo = Math.min(l1, l2)
  return (hi + 0.05) / (lo + 0.05)
}

/**
 * 把前景色调整到与背景色达到 min 对比度。
 *
 * 达标直接返回原值（大小写保持原样），所以"全部颜色都达标"时本函数是恒等变换 ——
 * 这一点很重要：它保证校正不会在没人注意的时候悄悄改掉整套配色。
 *
 * 两个方向都试（变暗 / 变亮），取**第一个达标**的；都不达标时取对比度更高的
 * 极端值（纯黑 / 纯白）。步长 2%，保证视觉上是渐变而不是突变。
 */
export function ensureContrast(fg: string, bg: string, min = AA_TEXT): string {
  const f = parseHex(fg)
  const b = parseHex(bg)
  if (!f || !b) return fg
  if (contrastRatio(f, b) >= min) return fg

  const towards = (base: RGB, target: RGB, t: number): RGB => [
    base[0] + (target[0] - base[0]) * t,
    base[1] + (target[1] - base[1]) * t,
    base[2] + (target[2] - base[2]) * t,
  ]
  const black: RGB = [0, 0, 0]
  const white: RGB = [255, 255, 255]

  for (let step = 1; step <= 50; step += 1) {
    const t = step / 50
    for (const target of [black, white]) {
      const cand = towards(f, target, t)
      if (contrastRatio(cand, b) >= min) return toHex(cand)
    }
  }
  return contrastRatio(black, b) >= contrastRatio(white, b) ? '#000000' : '#ffffff'
}

/** 从 Shiki 主题对象里取背景色；取不到就用调用方给的兜底值。 */
function themeBgOf(hl: unknown, name: string, fallback: string): string {
  try {
    const h = hl as { getTheme?: (n: string) => { bg?: string; colors?: Record<string, string> } }
    const t = h.getTheme?.(name)
    const bg = t?.bg ?? t?.colors?.['editor.background']
    if (typeof bg === 'string' && /^#[0-9a-f]{6}$/i.test(bg)) return bg
  } catch {
    /* 主题对象形态随版本变动，取不到就走兜底 —— 校正仍然有效，只是基准色差一点 */
  }
  return fallback
}

/**
 * 生成对比度校正 transformer。
 *
 * 双主题（`defaultColor: false`）下每个 token 的 htmlStyle 里是
 * `--shiki-light` / `--shiki-dark` 两个变量，分别对各自的背景色校正。
 * 单主题模式（只有 `color`）同样处理，避免将来切回单主题时静默失效。
 */
export function transformerColorContrast(
  hl: unknown,
  themes: { light: string; dark: string },
  fallback: { light: string; dark: string } = { light: '#ffffff', dark: '#24292e' },
): ShikiTransformer {
  const lightBg = themeBgOf(hl, themes.light, fallback.light)
  const darkBg = themeBgOf(hl, themes.dark, fallback.dark)

  return {
    name: 'gnote:color-contrast',
    // ShikiTransformer.tokens 的入参是**按行的二维数组**（ThemedToken[][]），
    // 不是一维 token 列表 —— 写成 `for (const t of tokens)` 会拿到整行数组，
    // `t.htmlStyle` 恒 undefined，校正静默失效（不报错，只是颜色没变）。
    tokens(lines) {
      for (const line of lines) {
        for (const token of line) {
          const style = token.htmlStyle
          if (!style) continue
          const light = style['--shiki-light']
          if (light) style['--shiki-light'] = ensureContrast(light, lightBg)
          const dark = style['--shiki-dark']
          if (dark) style['--shiki-dark'] = ensureContrast(dark, darkBg)
          // 单主题形态：color 直接是最终色，按当前族背景校正（深色族用 darkBg）。
          const plain = (style as Record<string, string>).color
          if (plain) {
            const isDark = typeof document !== 'undefined' &&
              document.documentElement.classList.contains('dark')
            ;(style as Record<string, string>).color = ensureContrast(plain, isDark ? darkBg : lightBg)
          }
        }
      }
    },
  }
}
