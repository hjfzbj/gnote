<script setup lang="ts">
/**
 * 5.13「空状态与引导」+ 15.4「第 3 批补充」。
 *
 * 方案书 5652 明确要求本批以 WelcomeGuide.vue 收口空状态，理由是"否则会出现
 * M3.2 以为归 M3.3、M3.3 以为 M3.2 已做而两头落空"。因此这里不是可选增强，
 * 而是 M3.3 的验收项之一。
 *
 * 4.10 表格：笔记列表空状态为"首次使用 → 欢迎引导（5.13）"，而非占位文案。
 * 5.13 要求"不依赖后端新增字段"——判定"首次使用"只用列表总数，不加表不加列。
 *
 * 离线新建（5.17.3）：POST 失败且判定为网络层失败时，把内容写为 isNew=true
 * 的草稿，之后进入该 uid 会走 checkOrphanDraft → "检测到未保存的新笔记，
 * 是否创建？"。这是"绝不静默丢弃"（5.17.0 原则 3）在本入口的落点。
 */
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import * as outbox from '../sync/outbox'

const router = useRouter()
const busy = ref(false)
const errText = ref('')
const offlineHint = ref('')

/** 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。 */
function generateUid(): string {
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  let s = ''
  for (const x of b) s += String.fromCharCode(x)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

async function createFirst(): Promise<void> {
  if (busy.value) return
  busy.value = true
  errText.value = ''
  offlineHint.value = ''
  const uid = generateUid()
  const title = '第一篇笔记'
  const content = ''
  try {
    await api.post('/api/notes', { uid, title, content })
    await router.push(`/note/${uid}`)
    return
  } catch (e) {
    // 网络层失败（含离线）：写 isNew=true 的草稿，等恢复后由编辑器页收口。
    // 不发第二次请求——离线时重试只会多一次注定失败的往返。
    if (!(e instanceof ApiRequestError) || e.status === 0) {
      const ok = outbox.writeDraft({
        uid,
        title,
        content,
        baseVersion: 0,
        baseContent: '',
        baseTitle: '',
        isNew: true,
        updatedAt: Date.now(),
        clientId: outbox.CLIENT_ID,
      })
      if (ok) {
        offlineHint.value = '当前离线，已在本机保存为草稿。恢复连接后打开该笔记即可创建。'
        await router.push(`/note/${uid}`)
        return
      }
      errText.value = '本机存储写入失败，无法离线保存。'
      return
    }
    errText.value = e.code || String(e.status)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="welcome">
    <h2 class="welcome-title">欢迎使用笔记</h2>
    <p class="welcome-desc">还没有任何笔记。创建第一篇，开始记录。</p>
    <button class="welcome-btn" type="button" :disabled="busy" @click="createFirst">
      {{ busy ? '创建中…' : '创建第一篇笔记' }}
    </button>
    <p v-if="offlineHint" class="welcome-hint">{{ offlineHint }}</p>
    <p v-if="errText" class="welcome-err">创建失败：{{ errText }}</p>
  </div>
</template>

<style scoped>
.welcome {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) var(--sp-3);
  text-align: center;
}
.welcome-title {
  margin: 0;
  font-size: var(--fs-20);
  color: var(--c-text);
}
.welcome-desc {
  margin: 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.welcome-btn {
  padding: var(--sp-2) var(--sp-4);
  border: 1px solid var(--c-accent);
  border-radius: var(--radius-sm);
  background: var(--c-accent);
  color: var(--c-bg);
  font-size: var(--fs-14);
  cursor: pointer;
}
.welcome-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
.welcome-hint {
  margin: 0;
  color: var(--c-muted);
  font-size: var(--fs-12);
}
.welcome-err {
  margin: 0;
  color: var(--c-danger);
  font-size: var(--fs-12);
}
</style>
