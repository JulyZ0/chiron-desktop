<script setup lang="ts">
import { computed, ref, onErrorCaptured } from 'vue'
import { Button, message } from 'ant-design-vue'
import { ExclamationCircleOutlined, CopyOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'

const error = ref<Error | null>(null)
const route = useRoute()
const { t } = useI18n()
// 桌面应用没有 devtools，生产构建把 message 藏起来等于让用户无法反馈任何信息。
// 这里始终显示摘要（截断），完整堆栈仍只在开发态展开；另有"复制详情"按钮，
// 用户粘给维护者即可定位。isProduction 只决定要不要展开 <pre> 堆栈。
const isProduction = typeof window !== 'undefined' && window.location.hostname !== 'localhost' && !window.location.hostname.startsWith('127.')

// 摘要：一行、限长。用户截图/复制都能直接看出是哪个属性/函数炸的。
const summary = computed(() => {
  const text = error.value?.message || ''
  const firstLine = text.split('\n')[0]
  return firstLine.length > 240 ? `${firstLine.slice(0, 240)}…` : firstLine
})

// 复制内容带路由与堆栈：定位问题需要知道是哪个页面。
const detail = computed(() => {
  if (!error.value) return ''
  const parts = [
    `route: ${route?.fullPath ?? '(unknown)'}`,
    `message: ${error.value.message}`,
  ]
  if (error.value.stack) parts.push(`stack:\n${error.value.stack}`)
  return parts.join('\n')
})

onErrorCaptured((err) => {
  const normalized = err instanceof Error ? err : new Error(String(err))
  error.value = normalized
  // 同时打到 console：dev 模式下浏览器 devtools 能直接看到完整堆栈。
  console.error('[ErrorBoundary]', route?.fullPath, normalized)
  return false
})

function retry() {
  error.value = null
}

function reload() {
  window.location.reload()
}

async function copyDetail() {
  try {
    await navigator.clipboard.writeText(detail.value)
    message.success(t('errors.copied'))
  } catch {
    // 剪贴板不可用（权限/非安全上下文）时退化成选中文本让用户手动复制
    message.warning(t('errors.copy_failed'))
  }
}
</script>

<template>
  <template v-if="error">
    <div
      class="error-boundary"
      role="alert"
    >
      <div class="error-icon">
        <ExclamationCircleOutlined />
      </div>
      <div class="error-title">
        {{ $t('errors.page_render_error') }}
      </div>
      <div
        class="error-message"
        data-test="error-summary"
      >
        {{ summary }}
      </div>
      <pre
        v-if="!isProduction && error.stack"
        class="error-stack"
      >{{ error.stack }}</pre>
      <div class="error-actions">
        <Button
          type="primary"
          size="small"
          @click="retry"
        >
          <template #icon>
            <ReloadOutlined />
          </template>
          {{ $t('common.retry') }}
        </Button>
        <Button
          size="small"
          @click="reload"
        >
          {{ $t('common.refresh_page') }}
        </Button>
        <Button
          size="small"
          data-test="error-copy"
          @click="copyDetail"
        >
          <template #icon>
            <CopyOutlined />
          </template>
          {{ $t('errors.copy_detail') }}
        </Button>
      </div>
    </div>
  </template>
  <slot v-else />
</template>

<style scoped>
.error-boundary {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  min-height: 320px;
  padding: 40px 24px;
  text-align: center;
}
.error-icon {
  font-size: 40px;
  color: var(--colorError, var(--error));
}
.error-title {
  font-size: var(--fs-lg);
  font-weight: var(--fw-semibold);
  color: var(--text-primary, #0f1115);
}
.error-message {
  font-size: var(--fs-sm);
  color: var(--text-tertiary, #81858c);
  max-width: 420px;
  word-break: break-word;
  font-family: var(--font-mono, monospace);
}
.error-stack {
  max-width: 760px;
  max-height: 260px;
  margin: 0;
  overflow: auto;
  padding: 10px 12px;
  font-family: var(--font-mono, monospace);
  font-size: var(--fs-sm);
  line-height: 1.55;
  color: var(--text-secondary, #4b5563);
  text-align: start;
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--bg-secondary, #f3f4f6);
  border-radius: var(--radius-lg);
}
.error-actions {
  display: flex;
  gap: 8px;
  margin-top: 8px;
}
</style>
