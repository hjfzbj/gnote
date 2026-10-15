// 5.4.3.1 搜索摘要高亮的回归测试。
//
// **这一组是 P0 安全防线的可执行形式**：方案书明文要求"服务端不返回任何由正文
// 拼出的 HTML，前端不得对搜索结果使用 `v-html`"。若有人把渲染改成"拼 `<mark>`
// 再 v-html"，这里的断言**不会红**（它们是纯函数测试）—— 真正拦住它的是
// scripts/verify/m35 里"SearchPanel.vue 不得出现 v-html"的源码判据。
//
// 这一组负责另一半：**按码点切段必须切对**。偏移算错的表现是"高亮整体右移一位"，
// 在纯英文语料上完全看不出来（英文都是 1 code unit = 1 码点），只有 emoji /
// 生僻字（surrogate pair）会暴露——所以这里专门有一条 emoji 用例。

import { describe, expect, it } from 'vitest'
import { splitHighlight } from '../src/search/highlight'

describe('高亮切段：基本形态', () => {
  it('无匹配时整段原样返回（不产生空片段）', () => {
    expect(splitHighlight('abcdef', [])).toEqual([{ text: 'abcdef', hit: false }])
  })

  it('matches 为 undefined 时不抛异常', () => {
    expect(splitHighlight('abcdef', undefined)).toEqual([{ text: 'abcdef', hit: false }])
  })

  it('单段命中：前中后三段', () => {
    expect(splitHighlight('abcdef', [{ start: 2, end: 4 }])).toEqual([
      { text: 'ab', hit: false },
      { text: 'cd', hit: true },
      { text: 'ef', hit: false },
    ])
  })

  it('从头命中时不产生空的前缀片段', () => {
    expect(splitHighlight('abcdef', [{ start: 0, end: 3 }])).toEqual([
      { text: 'abc', hit: true },
      { text: 'def', hit: false },
    ])
  })

  it('命中到末尾时不产生空的后缀片段', () => {
    expect(splitHighlight('abcdef', [{ start: 3, end: 6 }])).toEqual([
      { text: 'abc', hit: false },
      { text: 'def', hit: true },
    ])
  })

  it('多段命中按位置切出交替片段', () => {
    expect(
      splitHighlight('abcdefgh', [
        { start: 1, end: 2 },
        { start: 5, end: 6 },
      ]),
    ).toEqual([
      { text: 'a', hit: false },
      { text: 'b', hit: true },
      { text: 'cde', hit: false },
      { text: 'f', hit: true },
      { text: 'gh', hit: false },
    ])
  })
})

describe('高亮切段：码点基准（不是 UTF-16 code unit）', () => {
  it('emoji（surrogate pair）不导致高亮右移', () => {
    // '👍ab' 的码点是 ['👍','a','b']（长度 3），但 .length 是 4。
    // 若实现用 substring，start=1 会切到 '\uD83D' 的后半 → 高亮错位 + 乱码。
    expect(splitHighlight('👍ab', [{ start: 1, end: 2 }])).toEqual([
      { text: '👍', hit: false },
      { text: 'a', hit: true },
      { text: 'b', hit: false },
    ])
  })

  it('中文 + emoji 混排下的多段命中', () => {
    expect(splitHighlight('你好🎉世界', [{ start: 2, end: 3 }])).toEqual([
      { text: '你好', hit: false },
      { text: '🎉', hit: true },
      { text: '世界', hit: false },
    ])
  })

  it('空摘要返回空数组（不产生任何片段）', () => {
    expect(splitHighlight('', [{ start: 0, end: 1 }])).toEqual([])
  })
})

describe('高亮切段：异常与重叠的兜底', () => {
  it('乱序区间被排序，不产生负长度片段', () => {
    expect(
      splitHighlight('abcdef', [
        { start: 4, end: 5 },
        { start: 0, end: 1 },
      ]),
    ).toEqual([
      { text: 'a', hit: true },
      { text: 'bcd', hit: false },
      { text: 'e', hit: true },
      { text: 'f', hit: false },
    ])
  })

  it('越界区间被裁剪到摘要长度内', () => {
    expect(splitHighlight('abc', [{ start: 1, end: 99 }])).toEqual([
      { text: 'a', hit: false },
      { text: 'bc', hit: true },
    ])
  })

  it('end <= start 的区间被丢弃', () => {
    expect(splitHighlight('abc', [{ start: 2, end: 2 }])).toEqual([{ text: 'abc', hit: false }])
  })

  it('全部区间无效时退回整段未命中', () => {
    expect(splitHighlight('abc', [{ start: 9, end: 10 }])).toEqual([{ text: 'abc', hit: false }])
  })

  it('重叠区间不会把同一段文字渲染两遍', () => {
    expect(
      splitHighlight('abcdef', [
        { start: 0, end: 4 },
        { start: 2, end: 6 },
      ]),
    ).toEqual([
      { text: 'abcd', hit: true },
      { text: 'ef', hit: true },
    ])
  })

  it('NaN 区间被丢弃（服务端异常值不崩页面）', () => {
    expect(splitHighlight('abc', [{ start: Number.NaN, end: 2 }])).toEqual([
      { text: 'abc', hit: false },
    ])
  })
})

describe('高亮切段：XSS 语义（切段后的文本必须仍是原文）', () => {
  it('正文里的 HTML 片段只是**字符串**，不被切碎也不被转义', () => {
    const raw = '<img src=x onerror=alert(1)> 危险'
    const segs = splitHighlight(raw, [{ start: 0, end: 4 }])
    // 拼接回来必须**逐字等于原文** —— 这是"前端只做 slice、不做任何加工"的
    // 可执行定义。一旦有人在切段里转义或包裹标签，这条就会红。
    expect(segs.map((s) => s.text).join('')).toBe(raw)
    expect(segs[0]).toEqual({ text: '<img', hit: true })
  })
})
