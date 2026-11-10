<script setup lang="ts">
// 4.11 登录页。
//
// 两条硬性要求（4.11 表格"登录页"行 + 5.1）：
//   1. `401 UNAUTHENTICATED` → 输入框下方红字"密码错误"；
//   2. `429 RATE_LIMITED` → 禁用提交按钮 + "尝试过于频繁，请 N 秒后重试"，
//      倒计时由 `Retry-After` 驱动（不自己估一个数，服务端给多少就是多少）。
//
// 【预览版发布 · 信息泄露收敛】原 4.11 验收 C 要求底部常驻一行 CLI 重置密码
// 提示，原文会逐字暴露可执行文件名、目标平台与 CPU 架构、内部 CLI 子命令、
// "重启服务"这类部署形态。登录页是**唯一无需鉴权就能看到的页面**，把这些
// 运维细节摆在这里等于给每个访问者递一份服务器结构说明，不符合发布口径。
// 故该段整体删除；重置密码的操作说明移到 README「运维与故障排查」章节
// （面向部署者，位置正确），登录页只保留纯认证信息与必要的网络诊断。
// scripts/verify/m31 的 C2~C6 已同步反转为"不得出现内部结构字样"的反向判据。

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

/* 表单原语 .field-label / .field-input 已统一到全局 tokens.css：
 * 三处认证视图共用同一份，避免聚焦反馈这类改动只落在一处（第六轮 UI 问题 2）。 */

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
  color: var(--c-on-accent);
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

</style>
