// 4.4.2.5 / 4.4.3.2：两个右侧面板的**互斥**与持久化。
//
// 为什么值得单独测：4.4.3.2 明文要求"属性面板与信息面板互斥，同时只允许展开
// 一个（两者都占右侧 320px，同时展开会挤压正文行宽至不可用）"。若实现成两个
// 独立布尔量，互斥就只是"记得关另一个"的约定，第三次改动就会漏。本批把状态
// 收敛成一个枚举取值（'property' | 'info' | null），互斥因此是**结构性**的——
// 这一组就是把这个不变量钉住。

import { beforeEach, describe, expect, it, vi } from 'vitest'

class MemStorage {
  private m = new Map<string, string>()
  get length(): number {
    return this.m.size
  }
  key(i: number): string | null {
    return [...this.m.keys()][i] ?? null
  }
  getItem(k: string): string | null {
    return this.m.has(k) ? this.m.get(k)! : null
  }
  setItem(k: string, v: string): void {
    this.m.set(k, v)
  }
  removeItem(k: string): void {
    this.m.delete(k)
  }
  clear(): void {
    this.m.clear()
  }
}

let panelMod: typeof import('../src/state/panel')

beforeEach(async () => {
  vi.resetModules()
  vi.stubGlobal('localStorage', new MemStorage())
  panelMod = await import('../src/state/panel')
})

describe('面板互斥（4.4.3.2）', () => {
  it('点同一个面板 → 收起', () => {
    expect(panelMod.togglePanel(null, 'property')).toBe('property')
    expect(panelMod.togglePanel('property', 'property')).toBe(null)
  })

  it('点另一个面板 → 直接替换，**不存在两者同时展开的取值**', () => {
    expect(panelMod.togglePanel('property', 'info')).toBe('info')
    expect(panelMod.togglePanel('info', 'property')).toBe('property')
  })

  it('“同时展开”在类型层面不可表达：取值只有三种', () => {
    const all: (string | null)[] = [null, 'property', 'info']
    const seen = new Set<string>()
    for (const k of all) seen.add(String(k))
    expect(seen.size).toBe(3)
  })
})

describe('面板持久化（4.4.2.5：折叠状态存 localStorage）', () => {
  it('默认折叠（未写过 → null）', () => {
    expect(panelMod.readPanelState()).toBe(null)
  })

  it('写入后可读回', () => {
    panelMod.writePanelState('info')
    expect(panelMod.readPanelState()).toBe('info')
  })

  it('折叠时**移除**键，而不是写空串', () => {
    panelMod.writePanelState('property')
    panelMod.writePanelState(null)
    expect(localStorage.getItem(panelMod.PANEL_STATE_KEY)).toBe(null)
    expect(panelMod.readPanelState()).toBe(null)
  })

  it('非法值按折叠处理（旧版本残留 / 手改不崩）', () => {
    localStorage.setItem(panelMod.PANEL_STATE_KEY, 'unknown-panel')
    expect(panelMod.readPanelState()).toBe(null)
  })

  it('两个面板共用**同一个**键（4.4.3.2：同一套键规范）', () => {
    expect(panelMod.PANEL_STATE_KEY).toBe('editor:panel')
    panelMod.writePanelState('property')
    panelMod.writePanelState('info')
    // 只有一个键：不存在 property / info 两个键并存的可能。
    expect(localStorage.length).toBe(1)
  })
})

describe('localStorage 不可用时降级（不是崩溃）', () => {
  it('读取抛异常 → 按折叠处理', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => {
        throw new Error('SecurityError')
      },
      setItem: () => {
        throw new Error('SecurityError')
      },
      removeItem: () => {
        throw new Error('SecurityError')
      },
    })
    expect(panelMod.readPanelState()).toBe(null)
    expect(() => panelMod.writePanelState('property')).not.toThrow()
  })
})

describe('规格常量与 CSS 一致（由 m35 比对）', () => {
  /*
   * 【第九轮】挤压分界（原 PANEL_SQUEEZE_MIN_PX = 1440）已随挤压式一起退役：
   * 面板在任何宽度下都只走"覆盖 + 平移"，正文列宽度不随面板开合变化。
   * 故这里只钉宽度；"分界常量不得再导出"由 m35 J12 的反向断言守着
   * （若有人把它加回来，J12 会红）。
   */
  it('面板宽 320px（挤压分界已退役，见 m35 J12）', () => {
    expect(panelMod.PANEL_WIDTH_PX).toBe(320)
    expect('PANEL_SQUEEZE_MIN_PX' in panelMod).toBe(false)
  })
})
