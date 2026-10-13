// 5.3.2 自研 fence renderer 依赖的 Shiki core 单例。
//
// 2.2 明确**不使用 @shikijs/markdown-it**：该插件依赖异步初始化的 highlighter，
// 与 markdown-it 的同步 render() 及本方案的两阶段管线冲突。
// 因此这里只持有 highlighter 单例 + 缓存，由 fence renderer 在需要时取用。

// 类型从 shiki/core 取，而不是从 'shiki' 取 —— 后者是 bundled 全量入口，
// 一旦 import 它（哪怕只是 import type）就会让打包器把该入口纳入分析范围。
// import type 本身虽不进产物，但与下面的运行时导入保持同源更不易回退。
import type { HighlighterCore } from 'shiki/core'

/** 兼容旧名：本文件此前导出的是 `Highlighter`。 */
export type Highlighter = HighlighterCore
export type { HighlighterCore }

/**
 * 语言集合 —— **严格等于 5.3.2 的列举，不自行增删**。
 *
 * 【审查修正 M3.2-R5】此前是 25 种，注释称"2.5 的 Vite 烟囱要求 ≥ 20 种"。
 * 那是**误读**：2.5 第 349 行的"含 Shiki（≥ 20 种语言）+ Mermaid 动态 import 的
 * demo"是**烟囱测试的验证规模**（用它压测 Rolldown 的 chunk 切分），不是对生产
 * 语言集合的规范。5.3.2 才是权威：语言集合**固定为** go、js、ts、json、bash、
 * python、sql、html、css、markdown、yaml、diff、java、c、cpp、rust 共 16 种，
 * 外加 plaintext 兜底。
 *
 * 收敛后多出的语言（csharp / ini / kotlin / lua / php / swift / toml / tsx / xml）
 * 会走 plaintext 兜底 —— 这是 5.3.2 已声明的预期行为，不是退化。
 *
 * **改这里必须同步改下面 getHighlighter 里的字面量 import 列表**（打包器只能
 * 静态分析字面量 import，无法从本常量派生）。验证脚本的 B20 断言会比对两处，
 * 不同步时直接失败 —— 否则会出现"声明了却没打进产物"这类不报错的静默缺失。
 */
const LANGS = [
  // 方案书写 js / ts，shiki 的语言 id 是 javascript / typescript。
  'bash', 'c', 'cpp', 'css', 'diff', 'go', 'html', 'java',
  'javascript', 'json', 'markdown', 'python', 'rust', 'sql', 'typescript', 'yaml',
] as const

// 主题**刻意不写成常量数组**：打包器只能静态分析**字面量** import，无法从常量
// 派生（理由见下面 getHighlighter 内的注释）。留一个用不上的常量反而会误导后来
// 者以为可以 `for (const t of THEMES) import(`shiki/themes/${t}.mjs`)` —— 那正是
// 会静默失效的写法（表现为"高亮不生效，但不报错"）。故主题直接写在下面的字面量
// import 里，与语言列表保持同一形态。

/**
 * 【审查修正 M3.2-R12】5.3.2 原文：使用 `createHighlighterCore` + **按需加载
 * 语言与主题**（`shiki/wasm` 或 fine-grained bundle），**禁止 `shiki` 全量
 * bundle（数百个语言 JSON，体积不可接受）**。
 *
 * 修复前是 `import('shiki').then(m => m.createHighlighter(...))` —— 那正是被
 * 明令禁止的全量入口：`dist/index.mjs` 内含**全部**语言与主题的动态 import
 * 映射，打包器会为它们一一生成 chunk（即使运行时只取 16 种），chunk 数量与
 * 构建时间都被放大，且首屏的 modulepreload 清单会跟着膨胀。
 *
 * 改为 `shiki/core` + 逐语言 / 逐主题的动态 import：只有下面显式列出的
 * 16 + 2 个模块会进产物。已核对 shiki 4.4.3 的 package exports：
 *   · './core'    → dist/core.mjs            （re-export @shikijs/core）
 *   · './wasm'    → dist/wasm.mjs            （default = wasm inlined）
 *   · './*'       → dist/*                   （故 langs/<x>.mjs / themes/<x>.mjs 成立）
 * 且 @shikijs/core 确实导出 createHighlighterCore、@shikijs/engine-oniguruma
 * 确实导出 createOnigurumaEngine。
 */
let cached: Promise<HighlighterCore> | null = null

/** 懒加载 + 单例 + 缓存：重复渲染不重复创建 highlighter。 */
export function getHighlighter(): Promise<HighlighterCore> {
  cached ??= (async (): Promise<HighlighterCore> => {
    const [core, engineMod] = await Promise.all([
      import('shiki/core'),
      import('shiki/engine/oniguruma'),
    ])
    // 语言与主题一律**写成字面量**的动态 import，不用模板字符串拼路径：
    // Vite/Rolldown 只能静态分析字面量 import。用 `shiki/langs/${l}.mjs` 这类
    // 拼接写法，打包器无法预知要打哪些模块，轻则退化成运行时才解析的裸动态
    // import（浏览器按相对路径去取，取不到），重则整条链静默失效 —— 表现为
    // "高亮不生效，但不报任何错"。18 行字面量换可静态分析，值得。
    return core.createHighlighterCore({
      themes: [
        import('shiki/themes/github-light.mjs'),
        import('shiki/themes/github-dark.mjs'),
      ],
      langs: [
        import('shiki/langs/bash.mjs'),
        import('shiki/langs/c.mjs'),
        import('shiki/langs/cpp.mjs'),
        import('shiki/langs/css.mjs'),
        import('shiki/langs/diff.mjs'),
        import('shiki/langs/go.mjs'),
        import('shiki/langs/html.mjs'),
        import('shiki/langs/java.mjs'),
        import('shiki/langs/javascript.mjs'),
        import('shiki/langs/json.mjs'),
        import('shiki/langs/markdown.mjs'),
        import('shiki/langs/python.mjs'),
        import('shiki/langs/rust.mjs'),
        import('shiki/langs/sql.mjs'),
        import('shiki/langs/typescript.mjs'),
        import('shiki/langs/yaml.mjs'),
      ],
      // Oniguruma 引擎 + 内联 wasm：不额外拉 .wasm 网络请求（shiki/wasm 已内联）。
      engine: engineMod.createOnigurumaEngine(import('shiki/wasm')),
    })
  })()
  return cached
}

/**
 * 已声明的语言数量。
 *
 * 【审查修正 M3.2-R5】注释原写"2.5 的 Vite 烟囱要求 ≥ 20 种"，系误读：
 * 2.5 的 ≥ 20 种是烟囱测试 demo 的规模（压测 chunk 切分），不是生产语言集合要求。
 * 生产集合由 5.3.2 固定为 16 种，故此处恒为 16。
 */
export const langCount = LANGS.length
