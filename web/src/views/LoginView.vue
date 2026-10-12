<script setup lang="ts">
// 4.11 登录页。
//
// 三条硬性要求（4.11 表格"登录页"行 + 5.1）：
//   1. `401 UNAUTHENTICATED` → 输入框下方红字"密码错误"；
//   2. `429 RATE_LIMITED` → 禁用提交按钮 + "尝试过于频繁，请 N 秒后重试"，
//      倒计时由 `Retry-After` 驱动（不自己估一个数，服务端给多少就是多少）；
//   3. 底部**常驻一行小字**告知 CLI 重置密码方式 —— 不提供"忘记密码"入口，
//      不写这行用户会以为数据永久锁死，而 reset-password 子命令一直可用。
//
// 第 3 条是 4.11 的验收 C 项（"登录页底部常驻一行 CLI 重置密码提示"），
// 由 scripts/verify/m31 直接断言源码含该文案 —— 这是纯文案但**不可省**：
// 它决定了用户忘记密码时能否自救。

import { computed, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import { ErrorCode } from '@shared/types'

const route = useRoute()
const router = useRouter()

const password = ref('')
const submitting = ref(false)
/** 表单级错误提示（4.11：输入框下方红字）。 */
const errorText = ref('')
/** 429 倒计时剩余秒数；> 0 时禁用提交。 */
const cooldown = ref(0)

let timer: number | null = null

const canSubmit = computed(
  () => !submitting.value && cooldown.value === 0 && password.value !== '',
)

const submitLabel = computed(() => {
  if (cooldown.value > 0) return `请 ${cooldown.value} 秒后重试`
  return submitting.value ? '登录中…' : '登录'
})

// 【审查修正 M3.1-R2】4.11 要求 429 时显示**完整**文案"尝试过于频繁，请 N 秒后重试"。
//
// 原实现只在按钮上写"请 N 秒后重试"，缺"尝试过于频繁"这半句：用户看到的是
// 一个不明原因的倒计时，不知道自己被限流了，只当是网络慢，于是继续猛点。
// 文案与倒计时都由 Retry-After 驱动，不自己估秒数。
const rateLimitText = computed(() =>
  cooldown.value > 0 ? `尝试过于频繁，请 ${cooldown.value} 秒后重试` : '',
)

function startCooldown(seconds: number) {
  // Retry-After 缺失时退化为 60 秒。不给 0 —— 那等于"禁用后永不恢复"。
  cooldown.value = seconds > 0 ? seconds : 60
  if (timer !== null) window.clearInterval(timer)
  timer = window.setInterval(() => {
    cooldown.value -= 1
    if (cooldown.value <= 0) {
      cooldown.value = 0
      if (timer !== null) window.clearInterval(timer)
      timer = null
    }
  }, 1000)
}

onUnmounted(() => {
  if (timer !== null) window.clearInterval(timer)
})

async function submit() {
  if (!canSubmit.value) return
  errorText.value = ''
  submitting.value = true
  try {
    await api.post('/api/auth/login', { password: password.value })
    password.value = ''
    const redirect = route.query.redirect
    const target = typeof redirect === 'string' && redirect.startsWith('/') ? redirect : '/'
    // replace 而不是 push：登录成功后按返回键不应退回登录页（那里已无意义）。
    await router.replace(target)
  } catch (e) {
    if (!(e instanceof ApiRequestError)) {
      errorText.value = '登录失败，请检查网络或服务是否已启动'
      return
    }
    if (e.code === ErrorCode.RATE_LIMITED) {
      // 倒计时期间由 rateLimitText 接管错误区，不清 errorText 也轮不到它显示。
      startCooldown(e.retryAfter ?? 0)
      return
    }
    // 401 已被 api/client.ts 的 onUnauthorized 处理（跳登录），
    // 这里只补文案：本就在登录页，故直接显示"密码错误"。
    errorText.value = e.code === ErrorCode.UNAUTHENTICATED ? '密码错误' : e.message || '登录失败'
  } finally {
    submitting.value = false
  }
}

/** 状态查询失败（服务未起）时的额外说明。 */
const statusFailed = computed(() => route.query.err === 'status')

// CLI 重置密码命令。用插值而不是模板里的字面文本：`<平台>` 这种尖括号包裹的
// 中文在 Vue 模板里会被解析器当成标签，只能写成 &lt; 实体，而实体形式会让
// "grep 源码断言文案存在"这类检查读到转义后的字符串。放常量里两全。
const cliResetCmd = './notes-server-<平台> reset-password <新密码>'
const cliSampleLinux = 'notes-server-linux-amd64'
const cliSampleWindows = 'notes-server-windows-amd64.exe'
</script>

<template>
  <main class="auth-page">
    <form class="auth-card" @submit.prevent="submit">
      <h1 class="auth-title">Notes</h1>

      <label class="field">
        <span class="field-label">密码</span>
        <input
          v-model="password"
          class="field-input"
          type="password"
          autocomplete="current-password"
          :disabled="submitting || cooldown > 0"
          aria-describedby="login-error"
        />
      </label>

      <!-- 4.13 动态反馈：错误与倒计时用 aria-live 播报，否则读屏用户无感知 -->
      <p id="login-error" class="auth-error" role="status" aria-live="polite">
        {{ rateLimitText || errorText }}
      </p>

      <button class="auth-submit" type="submit" :disabled="!canSubmit">
        {{ submitLabel }}
      </button>

      <p v-if="statusFailed" class="auth-note">无法连接服务，请确认服务已启动后重试。</p>

      <!--
        4.11 验收 C 项：底部常驻 CLI 重置密码提示。
        纯文案、不改任何功能；不写这行，用户忘记密码时会误以为数据永久锁死。
      -->
      <p class="auth-cli-hint">
        忘记密码？在可执行文件所在目录运行
        <code>{{ cliResetCmd }}</code>
        （如 <code>{{ cliSampleLinux }}</code>；Windows 为
        <code>{{ cliSampleWindows }}</code>），然后重启服务。
      </p>
    </form>
  </main>
</template>

<style scoped>
.auth-page {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100%;
  padding: var(--sp-4);
}

.auth-card {
  width: 100%;
  max-width: 360px;
  padding: var(--sp-8);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-2);
}

.auth-title {
  margin: 0 0 var(--sp-6);
  font-size: var(--fs-24);
  line-height: var(--lh-heading);
  text-align: center;
}

.field {
  display: block;
}

/* 4.13 表单：必须有可见 label（不是只有 placeholder） */
.field-label {
  display: block;
  margin-bottom: var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-muted);
}

.field-input {
  display: block;
  width: 100%;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-16);
  color: var(--c-text);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

/* 错误区高度固定，避免报错时按钮跳动（跳动会让用户误触） */
.auth-error {
  min-height: 20px;
  margin: var(--sp-2) 0 0;
  font-size: var(--fs-14);
  color: var(--c-danger);
}

.auth-submit {
  width: 100%;
  margin-top: var(--sp-4);
  padding: var(--sp-3);
  color: #fff;
  background: var(--c-accent);
  border: none;
  border-radius: var(--radius-sm);
  transition: background var(--transition);
}

.auth-submit:hover:not(:disabled) {
  background: var(--c-accent-hover);
}

.auth-submit:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.auth-note {
  margin: var(--sp-3) 0 0;
  font-size: var(--fs-12);
  color: var(--c-warning);
}

/* 常驻提示：小字、弱化，但**不得隐藏**（4.11 验收 C） */
.auth-cli-hint {
  margin: var(--sp-6) 0 0;
  font-size: var(--fs-12);
  line-height: var(--lh-body);
  color: var(--c-muted);
}

.auth-cli-hint code {
  font-family: var(--font-mono);
  font-size: var(--fs-12);
  word-break: break-all;
}
</style>
