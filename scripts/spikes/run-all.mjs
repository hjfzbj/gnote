#!/usr/bin/env node
// M0 烟囱测试总入口：依次跑 2.5 的全部赌注，任一失败即整体失败（2.5 无"部分通过"）。
//
// 用法：node scripts/spikes/run-all.mjs [--build]
//
// 顺序：Go 侧先跑（快、且成瘾于真实的驱动行为），再跑前端侧。
// 版本核验脚本不在此列——它只取数供人工回填，没有通过/失败（scripts/spikes/verify-versions.mjs）。

import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const repoRoot = fileURLToPath(new URL('../..', import.meta.url))
const goBin = process.env.GO_BIN || 'go'
const nodeBin = process.execPath

// Windows 上 execFileSync 带 stdio 管道会间歇性 EBUSY，统一用 inherit / ignore。
function run(cmd, args, opts = {}) {
  execFileSync(cmd, args, { cwd: repoRoot, stdio: 'inherit', ...opts })
}

const goSpikes = [
  ['2.5/DSN 与 PRAGMA（8.1.1）', goBin, ['run', './scripts/spikes/pragma']],
  ['2.5/SQLite JSON 函数（5.7.1）', goBin, ['run', './scripts/spikes/json-func']],
  ['2.5/FTS5 自定义 tokenizer（8.3，P0）', goBin, ['run', './scripts/spikes/tokenizer']],
  ['2.5/WASM SQLite 跨池并发（8.1，P0）', goBin, ['run', './scripts/spikes/concurrency']],
  ['2.5/WASM FTS 性能（9.6）', goBin, ['run', './scripts/spikes/fts-perf']],
  ['2.5/中文短语检索召回（5.4.4）', goBin, ['run', './scripts/spikes/cjk-recall']],
]

const results = []

for (const [label, cmd, args] of goSpikes) {
  console.log(`\n=== ${label} ===`)
  let code = 0
  try {
    run(cmd, args)
  } catch (err) {
    code = err.status ?? 1
  }
  results.push([label, code])
}

const extraArgs = process.argv.slice(2)
for (const [label, script, args] of [
  ['2.5/Vite 8（Rolldown）', join(repoRoot, 'scripts/spikes/vite-build.mjs'), extraArgs],
]) {
  console.log(`\n=== ${label} ===`)
  let code = 0
  try {
    run(nodeBin, [script, ...args])
  } catch (err) {
    code = err.status ?? 1
  }
  results.push([label, code])
}

console.log('\n================ M0 烟囱汇总 ================')
for (const [label, code] of results) {
  console.log(`${code === 0 ? 'PASS' : 'FAIL'}  ${label}`)
}
const failed = results.filter(([, c]) => c !== 0)
console.log(`\nM0  PASS: ${results.length - failed.length} / ${results.length}`)
console.log('注：markdown-it 插件渲染（2.5 #4/#5/#6）走 npm test --prefix web（web/tests/）。')
console.log('    目标机 HTTPS 下载（2.5 P0-1）为手工项，须在**实际部署机器**上验证。')
if (failed.length) process.exit(1)
