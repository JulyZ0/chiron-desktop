import type { ShadowUsageList } from '../api'

// 后端在部分版本/异常情况下可能返回缺字段或 items: null 的影子列表；
// 统一归一化，避免模板在渲染期读 undefined.length 白屏。
export function normalizeUsageList(raw: ShadowUsageList | null | undefined): ShadowUsageList {
  const items = Array.isArray(raw?.items)
    ? raw.items
        .filter(item => item && typeof item === 'object')
        .map(item => {
          const changes = Number(item.changes)
          return {
            ...item,
            size_bytes: Number(item.size_bytes) || 0,
            changes: item.changes == null || !Number.isFinite(changes) ? -1 : changes,
            updated_at: Number(item.updated_at) || 0,
            busy: Boolean(item.busy),
          }
        })
    : []
  return {
    root: raw?.root || '',
    volume: raw?.volume || {},
    quota_bytes: Number(raw?.quota_bytes) || 0,
    global_quota_bytes: Number(raw?.global_quota_bytes) || 0,
    ttl_seconds: Number(raw?.ttl_seconds) || 0,
    total_bytes: Number(raw?.total_bytes) || 0,
    items,
  }
}

export function formatBytes(bytes?: number): string {
  const value = Number(bytes || 0)
  if (!value) return '—'
  const gb = value / 1024 / 1024 / 1024
  return gb >= 1 ? `${gb.toFixed(1)} GB` : `${Math.round(value / 1024 / 1024)} MB`
}

export function formatAgo(seconds: number): string {
  const value = Number(seconds || 0)
  if (!value) return '—'
  const diff = Math.max(0, Date.now() / 1000 - value)
  if (diff < 3600) return `${Math.round(diff / 60)} min`
  if (diff < 86400) return `${Math.round(diff / 3600)} h`
  return `${Math.round(diff / 86400)} d`
}
