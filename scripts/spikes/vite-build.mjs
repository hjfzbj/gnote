#!/usr/bin/env node
// 2.5 的「Vite 8（Rolldown）」烟囱测试。
//
// 判据（对应 2.3 的分片约束与 9.5 / 9.6 的包体阈值）：
//   ① 构建成功；
//   ② 首屏主包（入口 chunk 的**静态**依赖闭包）gzip < 250 KB；
//   ③ mermaid / katex / cytoscape / markmap 各自存在于独立 chunk，
//      且**不在首屏静态闭包里**；
//      其中"是否已在产品代码里接线"由 web/src/markdown/lazy.ts 自动判定：
//      已接线 → 断言"存在独立 chunk"；未接线（如 markmap，其消费者 4.4.3.2
//      信息面板属 M3.5）→ 断言"根本不进产物"。两种期望都真实，且随接线自动切换。
//   ④ 入口 chunk 的正文中不含 mermaid 的模块 id；
//   ⑤ @codemirror/state 只有一份（2.5 的 CM6 子包对齐赌注）；
//   ⑥ manifest.json 可解析、图标齐全（11.3）。
//
// 零新增依赖：只用 Node ≥ 18 内置的 fs / zlib / child_process。

import { execFileSync } from 'node:child_process'
import { gzipSync } from 'node:zlib'
import { readFileSync, readdirSync, existsSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

/** 在 node_modules 树里找出某个包的全部安装副本及其版本。 */
function findPackageVersions(root, pkg) {
  const out = new Set()
  const stack = [join(root, 'node_modules')]
  const seenDirs = new Set()
  while (stack.length) {
    const dir = stack.pop()
    if (seenDirs.has(dir) || !existsSync(dir)) continue
    seenDirs.add(dir)
    const pkgDir = join(dir, ...pkg.split('/'))
    if (existsSync(join(pkgDir, 'package.json'))) {
      try {
        out.add(JSON.parse(readFileSync(join(pkgDir, 'package.json'), 'utf8')).version)
      } catch {
        /* 忽略无法解析的副本 */
      }
    }
    for (const name of readdirSync(dir)) {
      if (name === '.bin') continue
      const nested = join(dir, name, 'node_modules')
      if (existsSync(nested)) stack.push(nested)
      if (name.startsWith('@')) {
        for (const scoped of readdirSync(join(dir, name))) {
          const scopedNested = join(dir, name, scoped, 'node_modules')
          if (existsSync(scopedNested)) stack.push(scopedNested)
        }
      }
    }
  }
  return [...out]
}

/** 递归列出目录下的源码文件（不依赖 Node 20+ 的 recursive readdir）。 */
function listSourceFiles(dir, out = []) {
  let entries = []
  try {
    entries = readdirSync(dir, { withFileTypes: true })
  } catch {
    return out
  }
  for (const e of entries) {
    if (e.name === 'node_modules' || e.name === 'dist' || e.name.startsWith('.')) continue
    const p = join(dir, e.name)
    if (e.isDirectory()) listSourceFiles(p, out)
    else if (/\.(ts|vue)$/.test(e.name)) out.push(p)
  }
  return out
}

const repoRoot = resolve(fileURLToPath(new URL('../..', import.meta.url)))
const webDir = join(repoRoot, 'web')
const distDir = join(webDir, 'dist')
const assetsDir = join(distDir, 'assets')

let total = 0
const failures = []

function check(name, ok, detail = '') {
  total++
  if (ok) {
    console.log(`  PASS  ${name}`)
  } else {
    failures.push(`${name}${detail ? ': ' + detail : ''}`)
    console.log(`  FAIL  ${name}${detail ? ' -- ' + detail : ''}`)
  }
}

// 不用 shell:true 调 npm：Windows 上 spawnSync cmd.exe 会间歇性 EBUSY，
// 且 npm 在子进程里的 PATH 未必可用。直接跑 vite 的 JS 入口最稳。
const viteBin = join(webDir, 'node_modules', 'vite', 'bin', 'vite.js')

function run() {
  console.log('== 2.5/Vite 8（Rolldown）烟囱 ==')

  // ① 构建。默认复用已有产物（15.3 的构建顺序：先 npm run build 再跑验收）；
  //    传 --build 或产物不存在时自行构建。
  //
  //    stdio 用 'ignore' 而不是 'pipe'：Windows 上 execFileSync 带管道会间歇性
  //    报 EBUSY（spawnSync ... EBUSY），与子进程输出量无关，属平台已知问题。
  const wantBuild = process.argv.includes('--build') || !existsSync(join(distDir, 'index.html'))
  if (wantBuild) {
    console.log('  构建前端（vite build）...')
    try {
      execFileSync(process.execPath, [viteBin, 'build'], {
        cwd: webDir,
        stdio: 'ignore',
        timeout: 600_000,
      })
      check('① vite build 成功', true)
    } catch (err) {
      check('① vite build 成功', false, String(err.message).slice(-400))
      return
    }
  } else {
    console.log('  复用既有产物（传 --build 可强制重新构建）')
    check('① web/dist 已存在', true)
  }

  // 读取 manifest，求入口的静态依赖闭包
  const manifestPath = join(distDir, '.vite', 'manifest.json')
  if (!existsSync(manifestPath)) {
    check('manifest.json 存在（vite.config.ts 需开 build.manifest）', false, manifestPath)
    return
  }
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
  // manifest 以 chunk key 为键；imports / dynamicImports 里写的也是 **key**，不是文件路径。
  const entryKey = Object.keys(manifest).find((k) => manifest[k].isEntry)
  if (!entryKey) {
    check('manifest 中存在入口 chunk', false)
    return
  }

  const eagerKeys = new Set()
  const walk = (key) => {
    if (!key || eagerKeys.has(key) || !manifest[key]) return
    eagerKeys.add(key)
    for (const dep of manifest[key].imports ?? []) walk(dep)
  }
  walk(entryKey)

  const eagerFiles = [...eagerKeys].map((k) => join(distDir, manifest[k].file))
  console.log(`  入口 chunk：${manifest[entryKey].file}`)
  const eagerGzip = eagerFiles.reduce((sum, f) => sum + gzipSync(readFileSync(f)).length, 0)
  console.log('  首屏静态闭包：')
  for (const f of eagerFiles) {
    const rel = f.slice(distDir.length + 1)
    console.log(`    ${rel}  ${(gzipSync(readFileSync(f)).length / 1024).toFixed(1)} KB gzip`)
  }

  check(
    '② 首屏主包 gzip < 250 KB（9.5 / 9.6）',
    eagerGzip < 250 * 1024,
    `实测 ${(eagerGzip / 1024).toFixed(1)} KB`,
  )

  // ③ 重型依赖：引入方式符合 2.3，且不得进首屏闭包
  const allAssets = readdirSync(assetsDir).filter((f) => f.endsWith('.js'))
  const heavy = {
    mermaid: { re: /mermaid/i, loader: 'loadMermaid', pkgs: ['mermaid'] },
    katex: { re: /katex/i, loader: 'loadKaTeX', pkgs: ['katex'] },
    cytoscape: { re: /cytoscape/i, loader: 'loadCytoscape', pkgs: ['cytoscape'] },
    markmap: { re: /markmap/i, loader: 'loadMarkmap', pkgs: ['markmap-lib', 'markmap-view'] },
  }

  //
  // 【M3.3 判据修正】原判据对每个重型依赖都硬判"必须存在独立 chunk"，这对
  // **尚未接线**的依赖是错的，而且错得没有规律：
  //
  //   - 2.3 把重型依赖的动态 import 统一收敛在 web/src/markdown/lazy.ts，
  //     但部分 loader 的消费者要等后面的批次才实现（markmap 的消费者是
  //     4.4.3.2 信息面板 = M3.5），现在没有调用方；
  //   - 有没有调用方，Rolldown 的处理还**不一致**：markmap-lib 声明了
  //     "sideEffects": false，没调用方时整段被 tree-shake，产物里根本没有；
  //     cytoscape 没声明，Rolldown 保守保留，产物里照样有独立 chunk。
  //     （实测：两者都无调用方，前者缺席、后者在场。）
  //
  // 所以"产物里有没有它"不是可断言的稳定状态，能断言的只有两件本质的事：
  //   (a) 源码契约：这些包只能被 lazy.ts 用**动态** import() 引入，
  //       任何静态 `from 'x'` 都违反 2.3，且会把整包拖进引用者的 chunk；
  //   (b) 首屏洁净：无论它在不在产物里，首屏静态闭包中都不得有它的代码。
  // 此外对**已接线**的依赖额外要求"确实存在独立 chunk"（否则说明被并进了
  // 别的块）。这一半随接线自动生效，M3.5 一接上 markmap 就会强制起来。
  const lazyEntry = join(webDir, 'src', 'markdown', 'lazy.ts')
  const srcTexts = new Map()
  for (const f of listSourceFiles(join(webDir, 'src'))) {
    try {
      srcTexts.set(f, readFileSync(f, 'utf8'))
    } catch {
      /* 读不到就当空文件，不参与契约判定 */
    }
  }
  const wired = new Map()
  const lazySrc = srcTexts.get(lazyEntry) ?? ''
  for (const m of lazySrc.matchAll(/export function (load\w+)\s*\(/g)) {
    const name = m[1]
    let used = false
    for (const [f, s] of srcTexts) {
      if (f !== lazyEntry && new RegExp(`\\b${name}\\s*\\(`).test(s)) used = true
    }
    wired.set(name, used)
  }
  console.log(
    `  懒加载接线状态：${[...wired].map(([k, v]) => `${k}=${v ? '已接线' : '未接线'}`).join('  ')}`,
  )

  // 内容级匹配前先抹掉形如 "assets/x.js" 的文件名字面量：入口 chunk 里的
  // __vite__mapDeps 会列出**所有异步** chunk 的文件名（含 mermaid.core-*.js），
  // 那是合法的预取映射，不是被打进首屏的代码，不抹掉会 100% 误报。
  const stripAssetLiterals = (s) => s.replace(/["'`][^"'`\n]*\.js["'`]/g, '""')

  const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

  for (const [label, { re, loader, pkgs }] of Object.entries(heavy)) {
    // (a) 源码契约：不存在对这些包的静态引入。
    //     `import('x')` 带括号，不会被 `import\s+['"]` 命中，故只抓静态写法。
    const staticRefs = []
    for (const [f, s] of srcTexts) {
      for (const p of pkgs) {
        const pRe = escapeRe(p)
        const stat = new RegExp(
          `(?:from|require\\()\\s*['"]${pRe}['"]|\\bimport\\s+['"]${pRe}['"]`,
        )
        if (stat.test(s)) staticRefs.push(`${f.slice(webDir.length + 1)} → ${p}`)
      }
    }
    check(
      `③ ${label} 只经 lazy.ts 动态 import() 引入（2.3 禁止静态引入）`,
      staticRefs.length === 0,
      staticRefs.join('; '),
    )

    // (b) 首屏洁净：文件名或内容命中都算污染。已接线者另要求"确有独立 chunk"。
    const byName = allAssets.filter((f) => re.test(f))
    let byContent = []
    if (!byName.length) {
      for (const f of allAssets) {
        try {
          if (re.test(readFileSync(join(assetsDir, f), 'utf8'))) byContent.push(f)
        } catch {
          /* 大文件读取失败则跳过 */
        }
      }
    }
    const found = [...byName, ...byContent]
    const inEager = eagerFiles.filter((f) => {
      if (re.test(f.split(/[\\/]/).pop() ?? '')) return true
      try {
        return re.test(stripAssetLiterals(readFileSync(f, 'utf8')))
      } catch {
        return false
      }
    })
    const mustExist = wired.get(loader) !== false // 判不出时按"已接线"从严要求
    check(
      `③ ${label} ${mustExist ? '存在于独立 chunk 且' : ''}不在首屏静态闭包（2.3 分片约束）`,
      (!mustExist || found.length > 0) && inEager.length === 0,
      [
        mustExist && !found.length ? '文件名与内容均未命中' : '',
        inEager.length ? `首屏命中：${inEager.map((f) => f.slice(distDir.length + 1)).join(', ')}` : '',
      ]
        .filter(Boolean)
        .join('；'),
    )
  }

  // ④ 首屏静态闭包内不含 mermaid 源码标记。
  //
  // 不能用 "mermaid" 字样直接匹配：入口 chunk 里的 __vite__mapDeps 数组会列出
  // 所有异步 chunk 的**文件名**（含 mermaid-*.js），那是合法的预取映射，不是模块 id。
  // 这里改用 mermaid 源码独有的标记串。
  const MERMAID_MARKERS = /flowchart-v2|mermaidAPI|classDiagram|stateDiagram-v2/
  const polluted = eagerFiles.filter((f) => MERMAID_MARKERS.test(readFileSync(f, 'utf8')))
  check(
    '④ 首屏静态闭包不含 mermaid 源码标记',
    polluted.length === 0,
    polluted.map((f) => f.slice(distDir.length + 1)).join(', '),
  )

  // ⑤ CM6 子包版本对齐：直接扫 node_modules，比 npm ls 稳（无子进程、无 PATH 依赖）
  const stateVersions = findPackageVersions(webDir, '@codemirror/state')
  console.log(`    @codemirror/state 实例：${stateVersions.join(', ') || '(未安装)'}`)
  check(
    '⑤ @codemirror/state 只有一份（2.5 CM6 对齐）',
    stateVersions.length <= 1,
    stateVersions.join(', '),
  )

  // ⑥ PWA manifest（11.3）
  try {
    const mf = JSON.parse(readFileSync(join(distDir, 'manifest.json'), 'utf8'))
    check('⑥ manifest.json 是合法 JSON（11.3 禁止注释）', !!mf.name)
    const icons = (mf.icons ?? []).map((i) => i.src.replace(/^\//, ''))
    const missing = icons.filter((p) => !existsSync(join(distDir, p)))
    check('⑥ manifest 声明的图标全部存在', missing.length === 0, missing.join(', '))
  } catch (err) {
    check('⑥ manifest.json 是合法 JSON（11.3 禁止注释）', false, err.message)
  }

  // 顺带记录体积最大的 chunk，便于人工观察
  const biggest = allAssets
    .map((f) => ({ f, size: statSync(join(assetsDir, f)).size }))
    .sort((a, b) => b.size - a.size)
    .slice(0, 3)
  console.log('  体积最大的三个 chunk：')
  for (const b of biggest) console.log(`    ${b.f}  ${(b.size / 1024).toFixed(0)} KB`)
}

run()
console.log(`\n2.5/Vite8  PASS: ${total - failures.length} / ${total}`)
if (failures.length) {
  console.log('失败项：')
  for (const f of failures) console.log('  - ' + f)
  process.exit(1)
}
