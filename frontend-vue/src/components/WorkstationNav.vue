<template>
  <div class="workstation-nav" />
</template>

<!-- 普通 script 块：导出 executeQuickCommand 供全局停靠坞（AppLayout）复用同一套
     快速命令执行逻辑：创建 uni 会话 → /v1/quick-execute → 跳转 /chat?task= -->
<script lang="ts">
import { api } from '../api'
import router from '../router'

export interface QuickCommandRunResult {
  sessionId: string
  title: string
}

export interface QuickCommandModel {
  model: string
  provider?: string
}

let quickModelCache: QuickCommandModel | null | undefined
let quickModelInFlight: Promise<QuickCommandModel | null> | null = null

async function resolveQuickModel(provided?: QuickCommandModel | null): Promise<QuickCommandModel | null> {
  if (provided?.model) return provided
  if (quickModelCache !== undefined) return quickModelCache
  if (!quickModelInFlight) {
    quickModelInFlight = (async () => {
      try {
        const { data } = await api.get('/v1/models')
        const list = Array.isArray(data?.data?.models) ? (data.data.models as Array<Record<string, unknown>>) : []
        const first = list.find(m => typeof m?.name === 'string' && m.name)
        return first
          ? { model: String(first.name), provider: typeof first.provider === 'string' ? first.provider : '' }
          : null
      } catch {
        return null
      } finally {
        quickModelInFlight = null
      }
    })()
  }
  quickModelCache = await quickModelInFlight
  return quickModelCache
}

const QUICK_EXECUTE_TIMEOUT_MS = 120_000

interface QuickTaskStatus {
  status?: unknown
}

interface QuickExecutePayload {
  success?: boolean
  error?: string
  output?: unknown
  metadata?: { subtasks?: QuickTaskStatus[] }
}

function jobFailure(payload: QuickExecutePayload | undefined): string {
  if (!payload) return 'invalid response'
  if (payload.success === false) return payload.error || 'execution failed'

  let output = payload.output
  if (typeof output === 'string') {
    try {
      output = JSON.parse(output)
    } catch {
    }
  }
  let firstError = ''
  if (output && typeof output === 'object') {
    const outputs = (output as { outputs?: unknown }).outputs
    if (Array.isArray(outputs)) {
      for (const item of outputs) {
        const err = item && typeof item === 'object' ? (item as { error?: unknown }).error : ''
        if (typeof err === 'string' && err) {
          firstError = err
          break
        }
      }
    }
  }

  const subtasks = Array.isArray(payload.metadata?.subtasks) ? payload.metadata.subtasks : []
  const failed = subtasks.filter(t => t && t.status === 'failed').length
  const completed = subtasks.filter(t => t && t.status === 'completed').length
  if (failed > 0 && completed === 0) return firstError || 'execution failed'
  return ''
}

export async function executeQuickCommand(
  command: string,
  model?: QuickCommandModel | null,
): Promise<QuickCommandRunResult> {
  const sessionId = `uni_${Date.now()}_${Math.random().toString(36).slice(2, 8)}`
  const title = command.substring(0, 50)
  const resolved = await resolveQuickModel(model)
  const llmConfig = resolved?.model
    ? { model: resolved.model, ...(resolved.provider ? { provider: resolved.provider } : {}) }
    : undefined
  let response
  try {
    response = await api.post(
      '/v1/quick-execute',
      {
        user_input: command,
        mode: 'auto',
        session_id: sessionId,
        ...(llmConfig ? { llm_config: llmConfig } : {}),
      },
      { timeout: QUICK_EXECUTE_TIMEOUT_MS },
    )
  } catch (error) {
    await router.push({ path: '/chat', query: { task: '', error: 'request failed' } })
    throw error instanceof Error ? error : new Error('request failed')
  }
  const payload = response.data?.data as QuickExecutePayload | undefined
  const failure = jobFailure(payload)
  if (failure) {
    await router.push({ path: '/chat', query: { task: sessionId, error: failure } })
    throw new Error(failure)
  }
  await router.push({ path: '/chat', query: { task: sessionId } })
  return { sessionId, title }
}

// 这个组件只有模板锚点 + 命名导出（executeQuickCommand 供 AppLayout 复用），
// 原本靠一个只含注释的 <script setup> 产生 default export。注释被清理后那个块变成空的，
// rolldown 要求组件必须有 default export，这里显式给一个。
export default { name: 'WorkstationNav' }
</script>

