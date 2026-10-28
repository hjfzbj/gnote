/**
 * 字符串形态的图标出口 —— **全站唯一一处**。
 *
 * ── 为什么需要这个文件 ───────────────────────────────────────────────
 *
 * 全站 UI 图标的唯一来源是 `@lucide/vue`（Lucide，一个持续维护、1500+ 图标的
 * 矢量图标库，是 shadcn/ui、Vercel、Linear 等现代前端在用的同一套）。它输出的是
 * **内联 SVG 组件**（`<component :is="Copy" />`），随 `currentColor` 变色、
 * 按需 tree-shake、没有任何图片请求 —— 这是"字体图标"的现代替代品：
 *
 *   · 字体图标需要额外加载一个字体文件（首屏多一个请求，CSP 要开 `font-src`），
 *     且缺字时会渲染成一个方框；
 *   · 内联 SVG 与文字同源、同色、同分辨率，打印与高 DPI 都不糊。
 *
 * **唯一的例外**是代码块右上角的「复制」按钮：它的产物是 markdown-it 渲染出的
 * **HTML 字符串**（经 `v-html` 注入，Vue 组件到不了那里），只能拼字符串。
 * 为了不让"手写 SVG"散落到各处，所有字符串形态的图标都从这里出：
 * 路径数据逐字取自 `@lucide/vue@1.56.0` 的 `dist/esm/icons/{copy,check}.mjs`，
 * 升级图标库时**只改这一个文件**。
 *
 * 判据（check_p P195）：`web/src` 下除本文件外不得出现 `<svg`。
 */

/** 仅用于统一属性：24×24 视框、线宽 2、圆头圆角、随文字色描边、对读屏隐藏。 */
function wrap(body: string, size: number): string {
  return (
    `<svg class="code-copy-ico" viewBox="0 0 24 24" width="${size}" height="${size}" ` +
    'fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" ' +
    'stroke-linejoin="round" aria-hidden="true">' +
    body +
    '</svg>'
  )
}

/** lucide `copy`：默认态。 */
export const COPY_ICON = wrap(
  '<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/>' +
    '<path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
  16,
)

/** lucide `check`：复制成功态。 */
export const CHECK_ICON = wrap('<path d="M20 6 9 17l-5-5"/>', 16)
