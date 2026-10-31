// 4.4.2.5 封面口径（`metadata.cover`）的回归测试。
//
// 这一条是本轮"上传了封面但列表不显示"的根因：属性面板存的是**整条路径**
// `/api/attachments/<uid>/content`，而卡片按"cover 就是 uid"拼 URL ⇒
// `/api/attachments//api/attachments/<uid>/content/content`，必然 404，
// `<img>` 静默空白、控制台无红字。所以判据不是"看起来像"，而是**拼出来的
// URL 必须只有一个 `/api/attachments/` 前缀**。

import { describe, expect, it } from 'vitest'
import { coverUid, coverUrl } from '../src/metadata/cover'

describe('coverUid', () => {
  it('新写法（纯 uid）原样返回', () => {
    expect(coverUid('AbCdEf0123456789')).toBe('AbCdEf0123456789')
  })

  it('历史写法（整条路径）取出 uid', () => {
    expect(coverUid('/api/attachments/AbCdEf0123456789/content')).toBe('AbCdEf0123456789')
  })

  it('带查询串或绝对地址也能取出 uid', () => {
    expect(coverUid('https://example.com/api/attachments/AbC123/content?v=2')).toBe('AbC123')
  })

  it('外链 / 空值 / 非字符串 → 空（不许猜）', () => {
    expect(coverUid('https://example.com/a.png')).toBe('')
    expect(coverUid('')).toBe('')
    expect(coverUid('   ')).toBe('')
    expect(coverUid(null)).toBe('')
    expect(coverUid(undefined)).toBe('')
  })
})

describe('coverUrl', () => {
  it('纯 uid 拼成唯一一条内容地址', () => {
    expect(coverUrl('AbC123')).toBe('/api/attachments/AbC123/content')
  })

  it('历史整条路径不再被二次拼接', () => {
    const url = coverUrl('/api/attachments/AbC123/content')
    expect(url).toBe('/api/attachments/AbC123/content')
    // 双前缀就是本轮的 bug 形态：拼出来必然 404。
    expect(url.indexOf('/api/attachments/')).toBe(url.lastIndexOf('/api/attachments/'))
    expect(url).not.toContain('/content/content')
  })

  it('外链与站内绝对路径原样返回', () => {
    expect(coverUrl('https://cdn.example.com/a.png')).toBe('https://cdn.example.com/a.png')
    expect(coverUrl('/static/a.png')).toBe('/static/a.png')
  })

  it('空值 → 空串（模板里据此不渲染 <img>）', () => {
    expect(coverUrl('')).toBe('')
    expect(coverUrl(null)).toBe('')
    expect(coverUrl(undefined)).toBe('')
  })
})
