#!/usr/bin/env node
// 9.6「基准测试与门禁」的总入口（M1.3）。
//
// 用法（Windows PowerShell 与 Linux bash 完全相同）：
//
//	node scripts/bench/run.mjs              # 跑全部可测项
//	node scripts/bench/run.mjs --strict     # 跳过项也视为失败（M4.1 全量准出用）
//	node scripts/bench/run.mjs --docs=5000  # 透传给 Go 基准（语料篇数）
//
// 退出码：
//
//	0  没有 fail 项（skipped 项会单独列出，并提示准出未达成）
//	1  有 fail 项，或 --strict 下存在 skipped 项，或基准本身跑挂了
//
// 关于「不得虚假 pass」：本脚本**不会**把 skipped 计入通过。每一项只有三种状态
// pass / fail / skipped，skipped 必须写明原因与归属阶段。最终报告写到
// tmp/bench/report.json（tmp/ 已被 .gitignore 忽略）。

import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const repoRoot = fileURLToPath(new URL('../..', import.meta.url))
const goBin = process.env.GO_BIN || 'go'

const outDir = join(repoRoot, 'tmp', 'bench')
mkdirSync(outDir, { recursive: true })
const dbJson = join(outDir, 'db.json')
const reportPath = join(outDir, 'report.json')

const argv = process.argv.slice(2)
const strict = argv.includes('--strict')
const passThrough = argv.filter((a) => a !== '--strict')

// ── 1. 跑 Go 侧可测项 ────────────────────────────────────────────────
let dbReport
try {
  execFileSync(goBin, ['run', './scripts/bench/db', `--out=${dbJson}`, ...passThrough], {
    cwd: repoRoot,
    stdio: 'inherit',
  })
  dbReport = JSON.parse(readFileSync(dbJson, 'utf8'))
} catch (err) {
  console.error('\nGo 基准执行失败：', err && err.message ? err.message : err)
  console.error('若已排除环境问题，请把上面的输出发回。')
  process.exit(1)
}

// ── 2. 补上 Go 侧测不了的三项 ────────────────────────────────────────
// 这三项**一律标 skipped**，不给任何"默认通过"的分支。
const extraItems = [
  {
    id: 'web_lcp',
    title: '前端首屏（本地网络）LCP < 2 s',
    section: '9.6',
    threshold: '< 2000 ms',
    status: 'skipped',
    // 【阶段复核】前端产物已由 M3.1 产出（web/dist 且过首屏闸门），旧的"要 M3.1 才成型"
    // 已过期；真实缺口只剩**浏览器测量环境**。
    reason: 'LCP 必须在真实浏览器里度量；当前仓库无 playwright / lighthouse 依赖（前端产物已由 M3.1 产出，缺口仅在浏览器测量环境）',
    stage: 'M4.1（全量基准，需引入浏览器测量）',
  },
  {
    id: 'https_download',
    title: '目标机 HTTPS 下载（P0-1）',
    section: '9.6',
    threshold: '在实际部署机器上下载一个 https:// 资源成功',
    status: 'skipped',
    reason: '必须在**实际部署的机器**上执行，开发机完成不算准出（2.5 / 15.4）',
    stage: '手工项（部署机器）',
  },
  {
    id: 'offline_save',
    title: '离线保存可靠性（5.17 验收 B 的 6 项）',
    section: '9.6',
    threshold: '全部通过，无静默丢失',
    status: 'skipped',
    // 【阶段复核】M3.3 已落地并由 scripts/verify/m33 做源码 / 接口级覆盖，旧的"按 15.4
    // 排在 M3.3"已过期；真实缺口是 5.17 验收 B 的 6 项必须在**浏览器**里跑断网 / 恢复场景，
    // 本基准无浏览器环境，不能在脚本里重复计为 pass。
    reason: '连接状态机 / 探活退避 / 待落库队列 / 草稿落盘属 5.17；M3.3 已落地并由 scripts/verify/m33 做源码 / 接口级覆盖，但 5.17 验收 B 的 6 项必须在浏览器里跑断网 / 恢复场景，本基准无浏览器环境，不重复计为 pass',
    stage: 'M4.1（全量基准）+ 手工项（浏览器断网验收）',
  },
]

const items = [...(dbReport.items || []), ...extraItems]

// ── 3. 汇总 ──────────────────────────────────────────────────────────
const report = {
  generatedAt: new Date().toISOString(),
  go: dbReport.generatedAt,
  env: { ...dbReport.env, node: process.version, strict },
  counts: {
    pass: items.filter((i) => i.status === 'pass').length,
    fail: items.filter((i) => i.status === 'fail').length,
    skipped: items.filter((i) => i.status === 'skipped').length,
  },
  items,
}
writeFileSync(reportPath, JSON.stringify(report, null, 2) + '\n')

const mark = (s) => (s === 'pass' ? 'PASS' : s === 'fail' ? 'FAIL' : 'SKIP')

console.log('\n================ 9.6 基准汇总 ================')
for (const it of items) {
  const v = it.value === undefined ? '' : `  ${it.value}${it.unit ? ' ' + it.unit : ''}`
  console.log(`${mark(it.status)}  ${it.id}${v}   ${it.title}`)
  if (it.status === 'fail' && it.detail) console.log(`        ${it.detail}`)
  if (it.status === 'skipped') {
    console.log(`        跳过原因：${it.reason || '（未写明）'}`)
    if (it.stage) console.log(`        归属阶段：${it.stage}`)
    if (it.observed) console.log(`        参考实测：${it.observed.value} ${it.observed.unit}（${it.observed.scope}）`)
  }
}

console.log('----------------------------------------------')
console.log(`达标 ${report.counts.pass}  失败 ${report.counts.fail}  跳过 ${report.counts.skipped}`)

if (report.counts.fail > 0) {
  console.log('\n结论：存在未达标项 —— 按 9.6「不通过的处理」处置，本阶段不得准出。')
  console.log(`JSON 报告：${reportPath}`)
  process.exit(1)
}

if (report.counts.skipped > 0) {
  if (strict) {
    console.log('\n结论：--strict 下跳过项视为失败 —— 本阶段不得准出。')
    console.log(`JSON 报告：${reportPath}`)
    process.exit(1)
  }
  console.log('\n结论：可测项全部达标；但**跳过项未测**，')
  console.log('      按 15.5 第 4 条「任何一项未通过，本阶段不得准出」，')
  console.log('      M1 严格准出尚未达成 —— 跳过项需在其归属阶段补测。')
} else {
  console.log('\n结论：9.6 阈值表全部达标。')
}
console.log(`JSON 报告：${reportPath}`)
process.exit(0)
