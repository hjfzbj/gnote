// 4.4.2.5 自定义属性（metadata 的 additionalProperties: true）的回归测试。
//
// 三条真实的错误后果：
//   · 保留键（icon / cover / aliases / imageSizes）被当作"自定义属性"列出来
//     → 用户改个图标，面板上同时多出一行叫 icon 的怪属性；
//   · 合并时把保留键删掉 → "改个自定义属性，封面没了"，且没有任何提示；
//   · 空 key 被写进去 → 看板的 `meta:<属性名>` 分组引用不到它，输入框看起来
//     是"一行没有名字的属性"。

import { describe, expect, it } from 'vitest'
import {
  aliasesOf,
  customPropsOf,
  mergeCustomProps,
  metaString,
  normalizeMetadata,
  withAliases,
} from '../src/metadata/custom'

describe('metadata 规范化', () => {
  it('null / 非对象 → 空对象', () => {
    expect(normalizeMetadata(null)).toEqual({})
    expect(normalizeMetadata(undefined)).toEqual({})
    expect(normalizeMetadata('x')).toEqual({})
    expect(normalizeMetadata([1, 2])).toEqual({})
  })

  it('对象原样返回副本（不共享引用）', () => {
    const src = { a: 1 }
    const out = normalizeMetadata(src)
    expect(out).toEqual({ a: 1 })
    expect(out).not.toBe(src)
  })
})

describe('自定义属性：取出', () => {
  it('排除四个保留键', () => {
    const m = {
      icon: '📝',
      cover: '/api/attachments/x/content',
      aliases: ['周报'],
      imageSizes: { a: 'small' },
      status: '进行中',
    }
    expect(customPropsOf(m)).toEqual([{ key: 'status', value: '进行中' }])
  })

  it('按 key 升序输出（顺序稳定才好找）', () => {
    expect(customPropsOf({ b: '2', a: '1', c: '3' })).toEqual([
      { key: 'a', value: '1' },
      { key: 'b', value: '2' },
      { key: 'c', value: '3' },
    ])
  })

  it('数字与布尔转成字符串；嵌套对象与 null 跳过（面板只做扁平 kv）', () => {
    // 升序：'n' < 'ok'（不是按下标的插入顺序）
    expect(customPropsOf({ n: 42, ok: true, nested: { x: 1 }, empty: null })).toEqual([
      { key: 'n', value: '42' },
      { key: 'ok', value: 'true' },
    ])
  })
})

describe('自定义属性：合并回 metadata', () => {
  it('保留键原样带回（改属性不会弄丢封面）', () => {
    const m = { icon: '📝', cover: '/x', status: '旧值' }
    const out = mergeCustomProps(m, [{ key: 'status', value: '新值' }])
    expect(out).toEqual({ icon: '📝', cover: '/x', status: '新值' })
  })

  it('空 key 被丢弃', () => {
    expect(mergeCustomProps({}, [{ key: '   ', value: 'v' }])).toEqual({})
  })

  it('key 前后空格被 trim', () => {
    expect(mergeCustomProps({}, [{ key: '  优先级 ', value: '高' }])).toEqual({ 优先级: '高' })
  })

  it('列表里删掉的键不再出现在结果里', () => {
    const m = { a: '1', b: '2' }
    expect(mergeCustomProps(m, [{ key: 'a', value: '1' }])).toEqual({ a: '1' })
  })

  it('原 metadata 是 null 也能合并', () => {
    expect(mergeCustomProps(null, [{ key: 'a', value: '1' }])).toEqual({ a: '1' })
  })

  it('不可见键（嵌套对象 / 数组 / null）**不被静默丢弃**', () => {
    // 踩过的坑：旧实现按"白名单只留保留键"合并，customPropsOf 不展示的键会被
    // 一并删掉 —— 用户改个自定义属性，别的功能写在 metadata 里的配置就没了，
    // 且没有任何提示。面板看不到 ≠ 可以删。
    const m = { icon: '📝', cfg: { a: 1 }, list: [1, 2], nothing: null, status: '旧' }
    const out = mergeCustomProps(m, [{ key: 'status', value: '新' }])
    expect(out).toEqual({
      icon: '📝',
      cfg: { a: 1 },
      list: [1, 2],
      nothing: null,
      status: '新',
    })
  })

  it('不变量：merge(m, customPropsOf(m)) 在可编辑键上等于 m（无增量删改）', () => {
    const m = { icon: '📝', cover: '/x', aliases: ['周报'], a: '1', b: 2, ok: true, cfg: { z: 9 } }
    const out = mergeCustomProps(m, customPropsOf(m))
    expect(out).toEqual(m)
  })

  it('没改过的值保留原始类型（数字 1 不会因编辑别的属性变成 "1"）', () => {
    const m = { n: 1, ok: true }
    // 用户只把 n 改成 10，ok 原样带回 —— 若不过滤类型，ok 会从 true 变 "true"。
    const out = mergeCustomProps(m, [
      { key: 'n', value: '10' },
      { key: 'ok', value: 'true' },
    ])
    expect(out).toEqual({ n: '10', ok: true })
  })

  it('取值：非字符串返回空串（不返回 "undefined" 字面量）', () => {
    expect(metaString({ icon: '📝' }, 'icon')).toBe('📝')
    expect(metaString({ icon: 1 }, 'icon')).toBe('')
    expect(metaString(null, 'icon')).toBe('')
  })
})

describe('别名：一行一个', () => {
  it('字符串数组形态原样取', () => {
    expect(aliasesOf({ aliases: ['周报', 'weekly'] })).toEqual(['周报', 'weekly'])
  })

  it('换行字符串形态按行拆', () => {
    expect(aliasesOf({ aliases: '周报\nweekly\n' })).toEqual(['周报', 'weekly'])
  })

  it('空行与空白项被剔除', () => {
    expect(aliasesOf({ aliases: ['  ', '周报', '\n'] })).toEqual(['周报'])
  })

  it('缺失时返回空数组（不是 undefined）', () => {
    expect(aliasesOf(null)).toEqual([])
    expect(aliasesOf({})).toEqual([])
  })

  it('写回时保留其它键；空列表则**删除该键**而不是写入空数组', () => {
    expect(withAliases({ icon: '📝' }, ['周报'])).toEqual({ icon: '📝', aliases: ['周报'] })
    expect(withAliases({ aliases: ['周报'], icon: '📝' }, [])).toEqual({ icon: '📝' })
  })
})
