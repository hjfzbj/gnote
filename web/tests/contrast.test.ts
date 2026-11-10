import { describe, expect, it } from 'vitest'
import { AA_TEXT, contrastRatio, ensureContrast, luminance, transformerColorContrast } from '../src/markdown/contrast'

const rgb = (hex: string): [number, number, number] => {
  const m = /^#([0-9a-f]{6})$/i.exec(hex)
  if (!m) throw new Error(`bad hex ${hex}`)
  const v = parseInt(m[1], 16)
  return [(v >> 16) & 255, (v >> 8) & 255, v & 255]
}

describe('contrast helpers', () => {
  it('黑白对比度为 21:1，同色为 1:1', () => {
    expect(contrastRatio(rgb('#000000'), rgb('#ffffff'))).toBeCloseTo(21, 1)
    expect(contrastRatio(rgb('#123456'), rgb('#123456'))).toBeCloseTo(1, 5)
  })

  it('相对亮度对白色为 1、对黑色为 0', () => {
    expect(luminance(rgb('#ffffff'))).toBeCloseTo(1, 5)
    expect(luminance(rgb('#000000'))).toBeCloseTo(0, 5)
  })
})

describe('ensureContrast', () => {
  it('已经达标的颜色原样返回（校正必须是恒等变换）', () => {
    expect(ensureContrast('#1c1b19', '#ffffff')).toBe('#1c1b19')
    expect(ensureContrast('#e6edf3', '#24292e')).toBe('#e6edf3')
  })

  it('修掉实测暴露的两个真实 token 色', () => {
    // github-light 的常量色：在 #ffffff 上只有 3.49:1
    expect(contrastRatio(rgb('#e36209'), rgb('#ffffff'))).toBeLessThan(AA_TEXT)
    const light = ensureContrast('#e36209', '#ffffff')
    expect(contrastRatio(rgb(light), rgb('#ffffff'))).toBeGreaterThanOrEqual(AA_TEXT)

    // github-dark 的注释色：在 #24292e 上只有 3.05:1
    expect(contrastRatio(rgb('#6a737d'), rgb('#24292e'))).toBeLessThan(AA_TEXT)
    const dark = ensureContrast('#6a737d', '#24292e')
    expect(contrastRatio(rgb(dark), rgb('#24292e'))).toBeGreaterThanOrEqual(AA_TEXT)
  })

  it('浅底变暗、深底变亮（不换方向）', () => {
    const lightFixed = ensureContrast('#e36209', '#ffffff')
    const darkFixed = ensureContrast('#6a737d', '#24292e')
    expect(luminance(rgb(lightFixed))).toBeLessThan(luminance(rgb('#e36209')))
    expect(luminance(rgb(darkFixed))).toBeGreaterThan(luminance(rgb('#6a737d')))
  })

  it('非法输入不抛异常，原样返回', () => {
    expect(ensureContrast('not-a-color', '#ffffff')).toBe('not-a-color')
    expect(ensureContrast('#fff', '#ffffff')).toBe('#fff')
  })
})

describe('transformerColorContrast', () => {
  it('同时改写 --shiki-light 与 --shiki-dark，且不动达标项', () => {
    const tr = transformerColorContrast(
      { getTheme: (n: string) => ({ bg: n === 'github-light' ? '#ffffff' : '#24292e' }) },
      { light: 'github-light', dark: 'github-dark' },
    )
    // ShikiTransformer.tokens 的入参是**按行的二维数组**。
    const lines = [[
      { htmlStyle: { '--shiki-light': '#e36209', '--shiki-dark': '#6a737d' } as Record<string, string> },
      { htmlStyle: { '--shiki-light': '#1c1b19', '--shiki-dark': '#e6edf3' } as Record<string, string> },
    ]]
    // ShikiTransformer.tokens 的 this 是上下文对象，本实现不使用它。
    ;(tr.tokens as unknown as (t: unknown) => void).call({}, lines)

    const bad = lines[0][0].htmlStyle
    const good = lines[0][1].htmlStyle
    expect(contrastRatio(rgb(bad['--shiki-light']), rgb('#ffffff'))).toBeGreaterThanOrEqual(AA_TEXT)
    expect(contrastRatio(rgb(bad['--shiki-dark']), rgb('#24292e'))).toBeGreaterThanOrEqual(AA_TEXT)
    expect(good['--shiki-light']).toBe('#1c1b19')
    expect(good['--shiki-dark']).toBe('#e6edf3')
  })

  it('主题对象取不到背景色时走兜底值，仍然完成校正', () => {
    const tr = transformerColorContrast({}, { light: 'github-light', dark: 'github-dark' })
    const lines = [[{ htmlStyle: { '--shiki-light': '#e36209' } as Record<string, string> }]]
    ;(tr.tokens as unknown as (x: unknown) => void).call({}, lines)
    expect(contrastRatio(rgb(lines[0][0].htmlStyle['--shiki-light']), rgb('#ffffff'))).toBeGreaterThanOrEqual(AA_TEXT)
  })
})
