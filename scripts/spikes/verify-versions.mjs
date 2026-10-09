#!/usr/bin/env node
// 2.4「版本核验回填」：开工当日执行 npm view + go list，把 2.1 / 2.2 表中
// “待复核”项的实际值取回，供人工回填。
//
// 零新增依赖：只用 Node ≥ 18 内置的 fetch 与 node:child_process。
// 用法：node scripts/spikes/verify-versions.mjs
//
// 说明：本脚本只“取数并打印”，不自动改写方案书——版本锁定是设计决策，
// 取到新版本不等于应当升级（2.4：升级必须伴随 2.5 的烟囱测试）。

// 只用 Node ≥ 18 内置的 fetch 直接查 registry，不 shell 出去调 npm / go：
// 跨平台行为一致（Windows 上 npm 是 npm.cmd、go 未必在子进程 PATH 里），
// 也符合 15.3「零新增依赖」的自律要求。
const NPM_REGISTRY = process.env.NPM_REGISTRY || 'https://registry.npmmirror.com';
const GO_PROXY = process.env.GO_PROXY || 'https://goproxy.cn';

// 2.2 前端依赖：方案书锁定版本 | npm 包名
const FRONTEND = [
  ['3.5.42', 'vue'],
  ['8.x', 'vite'],
  ['^4.x', 'vue-router'],
  ['—', '@vitejs/plugin-vue'],
  ['—', 'typescript'],
  ['各子包独立发版', '@codemirror/state'],
  ['各子包独立发版', '@codemirror/view'],
  ['各子包独立发版', '@codemirror/language'],
  ['各子包独立发版', '@codemirror/commands'],
  ['6.5.2', '@codemirror/lang-markdown'],
  ['6.7.0', '@codemirror/search'],
  ['6.20.3', '@codemirror/autocomplete'],
  ['15.0.1', 'markdown-it'],
  ['4.0.0', 'markdown-it-footnote'],
  ['3.1.0', 'markdown-it-emoji'],
  ['4.0.0', 'markdown-it-mark'],
  ['1.0.1', 'markdown-it-github-alerts'],
  ['^0.22.3', '@mdit/plugin-tasklist'],
  ['^9.2.1', 'markdown-it-anchor'],
  ['^1.1.2', '@vscode/markdown-it-katex'],
  ['4.4.3', 'shiki'],
  ['4.4.3', '@shikijs/transformers'],
  ['^11.17.2', 'mermaid'],
  ['^0.18.4', 'katex'],
  ['^3.34.1', 'cytoscape'],
  ['0.18.12', 'markmap-lib'],
  ['0.18.12', 'markmap-view'],
  ['^9.0.0', 'diff'],
  ['^0.5x', 'lucide-vue-next'],
  ['—', 'vitest'],
  ['—', '@vue/test-utils'],
];

// 2.1 后端依赖：方案书锁定版本 | Go 模块路径
const BACKEND = [
  ['1.27.1', 'toolchain'],
  ['v1.12.0', 'github.com/gin-gonic/gin'],
  ['v0.35.4', 'github.com/ncruces/go-sqlite3'],
  ['v5.3.1', 'github.com/golang-jwt/jwt/v5'],
  ['v0.57.0', 'golang.org/x/crypto'],
  ['v10.30.4', 'github.com/go-playground/validator/v10'],
  ['v1.1.3', 'github.com/gin-contrib/secure'],
  ['v0.14.0', 'golang.org/x/time'],
];

// npm registry 的包名含 scope 时 URL 里的 / 需要保留（@vue/test-utils 可直接拼）。
async function npmLatest(pkg) {
  try {
    const res = await fetch(`${NPM_REGISTRY}/${pkg}/latest`, {
      headers: { accept: 'application/json' },
    });
    if (!res.ok) return `<HTTP ${res.status}>`;
    const body = await res.json();
    return body.version ?? '<无 version 字段>';
  } catch (err) {
    return `<查询失败: ${err.message}>`;
  }
}

// Go module proxy 的 @v/list 返回全部版本，取最后一个即最新。
async function goLatest(mod) {
  if (mod === 'toolchain') return '<见 go version>';
  try {
    const res = await fetch(`${GO_PROXY}/${mod}/@v/list`);
    if (!res.ok) return `<HTTP ${res.status}>`;
    const list = (await res.text()).trim().split('\n').filter(Boolean);
    return list.length ? list[list.length - 1] : '<空列表>';
  } catch (err) {
    return `<查询失败: ${err.message}>`;
  }
}

async function main() {
  console.log('=== 2.2 前端（registry latest）===');
  console.log('方案书锁定'.padEnd(18) + '最新可用'.padEnd(16) + '包');
  for (const [pinned, pkg] of FRONTEND) {
    console.log(pinned.padEnd(18) + String(await npmLatest(pkg)).padEnd(16) + pkg);
  }

  console.log('\n=== 2.1 后端（module proxy @v/list）===');
  console.log('方案书锁定'.padEnd(18) + '最新可用'.padEnd(16) + '模块');
  for (const [pinned, mod] of BACKEND) {
    console.log(pinned.padEnd(18) + String(await goLatest(mod)).padEnd(16) + mod);
  }

  console.log('\n提示：把“最新可用”列的实际值回填 2.1 / 2.2 的“核验状态”列，');
  console.log('并在提交信息中记录核验日期（2.4 第 3 条）。');
  console.log('升级不等于应当升级——主版本升级必须伴随 2.5 的烟囱测试。');
}

await main();

