<script setup lang="ts">
// M3.1 的首页占位。
//
// 本批的实现范围是「脚手架 + 鉴权页」（15.4 的 M3.1：4.11 的登录页与改密两行、
// 5.1 路由守卫、12 章、13 章、11.1）。业务页面（列表 / 编辑器 / 搜索 …）分属
// 第 2–5 批，**不在本批实现**。
//
// 这里刻意做成"骨架页"而不是空白页：空白页与"前端打包失败"在观感上无法区分，
// 排查时只能打开控制台看有没有报错。骨架页至少证明路由、设计令牌与鉴权链路
// 都已跑通。
//
// 提供两个入口是为了让本批的鉴权链路**可独立验收**：改密（4.11）与登出（5.1）。

import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'

const router = useRouter()
const busy = ref(false)
const errorText = ref('')

async function logout() {
  busy.value = true
  errorText.value = ''
  try {
    await api.post('/api/auth/logout')
    await router.replace('/login')
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message || '登出失败' : '登出失败'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="home">
    <header class="home-bar">
      <h1 class="home-title">Notes</h1>
      <nav class="home-actions">
        <router-link class="home-link" to="/change-password">修改密码</router-link>
        <button class="home-btn" type="button" :disabled="busy" @click="logout">
          {{ busy ? '处理中…' : '登出' }}
        </button>
      </nav>
    </header>

    <section class="home-body">
      <p class="home-lead">脚手架已就绪，业务页面随后续批次落地。</p>
      <p v-if="errorText" class="home-error" role="status" aria-live="polite">{{ errorText }}</p>
    </section>
  </main>
</template>

<style scoped>
.home {
  max-width: var(--content-max-width);
  min-height: 100%;
  margin: 0 auto;
  padding: var(--sp-6) var(--sp-4);
}

.home-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-4);
  padding-bottom: var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}

.home-title {
  margin: 0;
  font-size: var(--fs-20);
  line-height: var(--lh-heading);
}

.home-actions {
  display: flex;
  gap: var(--sp-3);
  align-items: center;
}

.home-link {
  font-size: var(--fs-14);
  color: var(--c-accent);
}

.home-btn {
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.home-btn:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.home-body {
  padding-top: var(--sp-6);
}

.home-lead {
  margin: 0;
  color: var(--c-muted);
}

.home-error {
  margin: var(--sp-4) 0 0;
  font-size: var(--fs-14);
  color: var(--c-danger);
}
</style>
