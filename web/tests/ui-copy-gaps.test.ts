// D1 / D2 / D3：能力边界的静态说明必须真实出现在 UI 模板里。
//
// 这三项都是"不改功能、只如实告知"的收敛项，断言对象就是模板文案与
// 它是否被错误地挂到条件块里（例如搜索语法说明不能只在有最近搜索时出现）。

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const read = (rel: string) =>
  readFileSync(fileURLToPath(new URL(`../src/components/${rel}`, import.meta.url)), 'utf8')

describe('能力边界说明', () => {
  it('D1 版本回滚只恢复正文与标题', () => {
    const src = read('VersionHistoryDialog.vue')
    expect(src).toContain('仅恢复正文与标题')
    expect(src).toContain('封面 / 别名 / 自定义属性 / 标签 / 文件夹 / 归档状态保持当前值')
  })

  it('D2 标签改名不级联时会提示子标签数量', () => {
    const src = read('SidebarNav.vue')
    expect(src).toContain("startsWith(oldName + '/')")
    expect(src).toContain('个子标签未跟随改名')
  })

  it('D3 搜索语法说明是独立静态元素，不受最近搜索是否为空影响', () => {
    const src = read('SearchPanel.vue')
    expect(src).toContain('支持空格分词与引号短语；不支持 AND / OR / NOT 等操作符')
    const line = src.split('\n').find(l => l.includes('class="sp-syntax-hint"'))
    expect(line, '未找到语法说明元素').toBeTruthy()
    expect(line).not.toContain('v-if')
  })
})
