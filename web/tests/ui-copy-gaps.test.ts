// D1 / D2 / D3：能力边界的静态说明必须真实出现在 UI 模板里。
//
// 这三项都是"不改功能、只如实告知"的收敛项，断言对象就是模板文案与
// 它是否被错误地挂到条件块里（例如搜索语法说明不能只在有最近搜索时出现）。

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { countChildTags } from '../src/tags/hierarchy'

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
    expect(src).toContain('countChildTags(tags.value, oldName)')
    expect(src).toContain('个子标签未跟随改名')

    // 计数判定本身是纯函数：只认 `旧名/` 前缀，不误伤 `工作台` 这类同前缀异名标签。
    const tags = [
      { name: '工作' },
      { name: '工作/会议' },
      { name: '工作/项目/周报' },
      { name: '工作台' },
      { name: '生活' },
    ]
    expect(countChildTags(tags, '工作')).toBe(2)
    expect(countChildTags(tags, '生活')).toBe(0)
    expect(countChildTags(tags, '')).toBe(0)
    expect(countChildTags([], '工作')).toBe(0)
  })

  it('D3 搜索语法说明是独立静态元素，不受最近搜索是否为空影响', () => {
    const src = read('SearchPanel.vue')
    expect(src).toContain('支持空格分词与引号短语；不支持 AND / OR / NOT 等操作符')
    const line = src.split('\n').find(l => l.includes('class="sp-syntax-hint"'))
    expect(line, '未找到语法说明元素').toBeTruthy()
    expect(line).not.toContain('v-if')
    // 语法说明与 1000 条上限提示必须能同时出现，而不是互相替代。
    expect(src).toContain('结果过多，仅显示前 1000 条')
  })
})
