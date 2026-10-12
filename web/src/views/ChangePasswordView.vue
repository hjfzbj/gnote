<script setup lang="ts">
// 4.11「修改密码」：设置页 → 安全。
//
// 5.1：校验旧密码 → 更新哈希 → `token_version += 1`（**所有设备全部下线**）。
// 4.11 要求提交成功后**提示"所有设备已下线，请重新登录"**并跳登录页 ——
// 这不是可选的文案，而是 token_version 递增的**必然结果**：本设备当前的 JWT
// 里 tv 已落后，下一个请求必是 401。不提示的话用户会以为是 bug。
//
// 4.11 归属说明：本页的完整入口是"设置页 → 安全"，而设置页属第 5 批（M3.8）。
// 本批先提供**独立路由** /change-password，使这条链路可独立验收，第 5 批
// 把设置页的入口指到它即可（不重复实现）。

import { computed, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import { ErrorCode } from '@shared/types'

const router = useRouter()

const oldPassword = ref('')
const newPassword = ref('')
const confirm = ref('')
const submitting = ref(false)
const errorText = ref('')
const done = ref(false)

const mismatch = computed(() => confirm.value !== '' && confirm.value !== newPassword.value)
const canSubmit = computed(
  () =>
    !submitting.value &&
    oldPassword.value !== '' &&
    newPassword.value.length >= 8 &&
    confirm.value === newPassword.value,
)

/** 成功卡片停留时长：够读完"所有设备已下线"这句话，又不至于让人干等。 */
const JUMP_DELAY_MS = 2000

/** 延时跳转的定时器句柄，卸载时清理（跳转前离开页面会打到已卸载组件）。 */
let jumpTimer: number | null = null

async function submit() {
  if (!canSubmit.value) return
  errorText.value = ''
  submitting.value = true
  try {
    await api.post('/api/auth/change-password', {
      oldPassword: oldPassword.value,
      newPassword: newPassword.value,
    })
    // token_version 已递增：本设备当前 JWT 立即失效，必须重新登录。
    done.value = true
    // 【审查修正 M3.1-R3】4.11 要求"提示……**并跳登录页**"。
    //
    // 原实现只弹成功卡片 + "去登录"按钮，不自动跳 —— 与方案书的"并跳登录页"不符。
    // 这里保留卡片（文案必须让用户读到），同时延时跳转：
    // 立即跳转会让"所有设备已下线"一闪而过，等于没提示；按钮作为立即离开的出口保留。
    jumpTimer = window.setTimeout(() => void goLogin(), JUMP_DELAY_MS)
  } catch (e) {
    if (e instanceof ApiRequestError) {
      errorText.value =
        e.code === ErrorCode.UNAUTHENTICATED || e.code === ErrorCode.TOKEN_VERSION_MISMATCH
          ? '旧密码不正确'
          : e.message || '修改失败'
    } else {
      errorText.value = '修改失败，请检查网络'
    }
  } finally {
    submitting.value = false
  }
}

onUnmounted(() => {
  if (jumpTimer !== null) window.clearTimeout(jumpTimer)
})

/** 提示后跳登录页（4.11：必须提示"所有设备已下线"）。 */
async function goLogin() {
  if (jumpTimer !== null) {
    window.clearTimeout(jumpTimer)
    jumpTimer = null
  }
  await router.replace({ path: '/login', query: { reason: 'password-changed' } })
}
</script>

<template>
  <main class="auth-page">
    <form v-if="!done" class="auth-card" @submit.prevent="submit">
      <h1 class="auth-title">修改密码</h1>

      <label class="field">
        <span class="field-label">旧密码</span>
        <input
          v-model="oldPassword"
          class="field-input"
          type="password"
          autocomplete="current-password"
          :disabled="submitting"
        />
      </label>

      <label class="field field-next">
        <span class="field-label">新密码（至少 8 位）</span>
        <input
          v-model="newPassword"
          class="field-input"
          type="password"
          autocomplete="new-password"
          :disabled="submitting"
        />
      </label>

      <label class="field field-next">
        <span class="field-label">确认新密码</span>
        <input
          v-model="confirm"
          class="field-input"
          type="password"
          autocomplete="new-password"
          :disabled="submitting"
        />
      </label>

      <p class="auth-error" role="status" aria-live="polite">
        {{ mismatch ? '两次输入的新密码不一致' : errorText }}
      </p>

      <button class="auth-submit" type="submit" :disabled="!canSubmit">
        {{ submitting ? '提交中…' : '确认修改' }}
      </button>
    </form>

    <!-- 4.11：成功态必须明说"所有设备已下线"，否则用户以为出了 bug -->
    <div v-else class="auth-card">
      <h1 class="auth-title">修改成功</h1>
      <p class="auth-lead">所有设备已下线，请重新登录。</p>
      <button class="auth-submit" type="button" @click="goLogin">去登录</button>
    </div>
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

.auth-lead {
  margin: 0 0 var(--sp-6);
  font-size: var(--fs-14);
  color: var(--c-muted);
  text-align: center;
}

.field {
  display: block;
}

.field-next {
  margin-top: var(--sp-4);
}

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
</style>
