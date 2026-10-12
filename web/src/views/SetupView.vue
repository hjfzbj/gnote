<script setup lang="ts">
// 4.11 / 5.1 首次设置页（/setup）。
//
// 5.1：库中无 password_hash 时进入首次设置模式，访问任意页面重定向到 /setup，
// 设置成功后该端点**永久关闭**（再次调用被拒）。11.4.3 的 ADMIN_INITIAL_PASSWORD
// 环境变量走的是服务端路径，与本页互斥（有该变量时首次启动即已设好密码）。
//
// **不提供"忘记密码"**：本页只在"还没有密码"时出现，与登录页底部那条 CLI 提示
// 是两条不同的路径（后者针对"已有密码但忘了"）。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'

const router = useRouter()

const password = ref('')
const confirm = ref('')
const submitting = ref(false)
const errorText = ref('')

const mismatch = computed(() => confirm.value !== '' && confirm.value !== password.value)
const canSubmit = computed(
  () =>
    !submitting.value &&
    password.value.length >= 8 &&
    confirm.value !== '' &&
    confirm.value === password.value,
)

async function submit() {
  if (!canSubmit.value) return
  errorText.value = ''
  submitting.value = true
  try {
    await api.post('/api/auth/setup', { password: password.value })
    // 【审查修正 M3.1-R1】设置成功**不签发 token**，因此跳 /login 而不是 '/'。
    //
    // 后端 Setup 只返回 201 `{"initialized": true}`，**不 Set-Cookie**
    //（见 internal/handlers/authHandler.go）。原实现注释写"设置成功即已持有 Cookie"
    // 与事实不符，且跳 '/' —— 只是因为守卫随后把未认证请求弹到 /login 才"看着对"，
    // 属偶然正确。方案书 11.4.2 明写"写入 password_hash 后**跳转登录**"，直接跳。
    await router.replace('/login')
  } catch (e) {
    errorText.value =
      e instanceof ApiRequestError ? e.message || '设置失败' : '设置失败，请检查网络'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <main class="auth-page">
    <form class="auth-card" @submit.prevent="submit">
      <h1 class="auth-title">设置密码</h1>
      <p class="auth-lead">首次使用，请设置一个管理员密码。</p>

      <label class="field">
        <span class="field-label">新密码（至少 8 位）</span>
        <input
          v-model="password"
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
        {{ mismatch ? '两次输入的密码不一致' : errorText }}
      </p>

      <button class="auth-submit" type="submit" :disabled="!canSubmit">
        {{ submitting ? '设置中…' : '设置并进入' }}
      </button>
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
  margin: 0 0 var(--sp-2);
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
