// 标签层级是 name 里的 `/` 约定（方案书 5.15.2），`tags` 表没有 parent_id。
// 改名不级联：父标签改名后，子标签仍以旧名为前缀。这里集中给出"旧名下还有
// 多少个子标签"的判定，供侧栏改名后的提示使用，也便于单独做纯函数回归。

/** 统计仍以 oldName 为父级的标签数量（只认 `oldName/` 前缀）。 */
export function countChildTags(tags: ReadonlyArray<{ name: string }>, oldName: string): number {
  if (!oldName) return 0
  const prefix = oldName + '/'
  return tags.filter(t => t.name.startsWith(prefix)).length
}
