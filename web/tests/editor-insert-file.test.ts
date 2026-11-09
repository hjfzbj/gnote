// 【第二十五轮】工具栏「插入图片 / 插入附件」的纯函数判据。
//
// 用户实测："点⋯里的图片，没弹出选择图片的对话框，而是插入了图片 markdown 语法"。
// 本轮把按钮接到 5.10.2 已有的上传链路，这里钉住三个不随 UI 形态变化的契约：
//   ① accept 与服务端 MIME 白名单逐项同源（不用 image/* 通配，SVG 会被拒）；
//   ② 图片入口兜底过滤非图片，附件入口交给服务端判定；
//   ③ 上传成功后正文写的是内置附件 URL，图片用图片语法、其余用链接语法。
import { describe, expect, it } from 'vitest'
import {
  FILE_ACCEPT,
  FILE_PLACEHOLDER,
  IMAGE_ACCEPT,
  filterPickedFiles,
  isImageFile,
  markupFor,
  placeholderFor,
} from '../src/composables/useImageUpload'

const att = (mimeType: string, filename: string) => ({
  uid: 'attUID0000000000001',
  noteUid: 'noteUID000000000001',
  filename,
  mimeType,
  size: 12,
})

describe('插入的文件写进正文的 markdown（5.10.2）', () => {
  it('图片 → GFM 图片语法，指向内置附件内容端点（不接第三方图床）', () => {
    expect(markupFor(att('image/png', 'p.png'), 'fallback.png')).toBe(
      '![p.png](/api/attachments/attUID0000000000001/content)',
    )
  })

  it('PDF / 纯文本 → 链接语法（不是图片语法）', () => {
    expect(markupFor(att('application/pdf', 'a.pdf'), 'fallback.pdf')).toBe(
      '[a.pdf](/api/attachments/attUID0000000000001/content)',
    )
    expect(markupFor(att('text/plain', 'n.txt'), 'fallback.txt')).toBe(
      '[n.txt](/api/attachments/attUID0000000000001/content)',
    )
  })

  it('服务端没给文件名时回退到用户选中的文件名', () => {
    expect(markupFor(att('text/plain', ''), 'note.txt')).toBe(
      '[note.txt](/api/attachments/attUID0000000000001/content)',
    )
  })
})

describe('文件选择器的 accept 与服务端白名单同源', () => {
  it('图片入口逐项列出 5 种 MIME，不用 image/* 通配（SVG 会被服务端拒）', () => {
    expect(IMAGE_ACCEPT).not.toContain('image/*')
    for (const m of ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif']) {
      expect(IMAGE_ACCEPT).toContain(m)
    }
  })

  it('附件入口在图片之外还包含 PDF 与纯文本', () => {
    expect(FILE_ACCEPT.startsWith(IMAGE_ACCEPT)).toBe(true)
    expect(FILE_ACCEPT).toContain('application/pdf')
    expect(FILE_ACCEPT).toContain('text/plain')
    expect(FILE_ACCEPT).toContain('.pdf')
  })
})

describe('图片入口的兜底过滤（accept 可被用户切成「所有文件」）', () => {
  const files = [
    { name: 'a.png', type: 'image/png' },
    { name: 'b.pdf', type: 'application/pdf' },
    { name: 'c.png', type: '' }, // 部分系统对本地图片不给 MIME，按扩展名认
    { name: 'd.svg', type: '' },
  ]

  it('image 模式只留图片，MIME 为空时按扩展名兜底', () => {
    expect(filterPickedFiles(files, 'image').map((f) => f.name)).toEqual(['a.png', 'c.png'])
  })

  it('file 模式原样放行，由服务端白名单给出准确错误', () => {
    expect(filterPickedFiles(files, 'file')).toBe(files)
  })
})

describe('上传中的占位文案与文件类型一致', () => {
  it('图片用图片占位，PDF / 文本用文件占位（不把 PDF 说成"图片上传中"）', () => {
    expect(placeholderFor({ name: 'a.png', type: 'image/png' })).toBe('![图片上传中…]()')
    expect(placeholderFor({ name: 'b.pdf', type: 'application/pdf' })).toBe(FILE_PLACEHOLDER)
    expect(FILE_PLACEHOLDER).toBe('[文件上传中…]()')
  })

  it('MIME 为空时占位判定同样按扩展名兜底', () => {
    expect(isImageFile({ name: 'c.png', type: '' })).toBe(true)
    expect(placeholderFor({ name: 'c.png', type: '' })).toBe('![图片上传中…]()')
    expect(placeholderFor({ name: 'd.txt', type: '' })).toBe(FILE_PLACEHOLDER)
  })
})
