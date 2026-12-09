import { api } from './index'

export interface SchemaMismatchInfo {
  expected: string
  actual: string
  reason?: string
  missing?: string[]
  fix: string
}

export const SCHEMA_MISMATCH_STATUS = 'schema_mismatch'

export const DEFAULT_SCHEMA_FIX = 'run alembic upgrade head'

export const SCHEMA_PROBE_TIMEOUT_MS = 4000

export function parseSchemaMismatch(payload: unknown): SchemaMismatchInfo | null {
  if (!payload || typeof payload !== 'object') return null
  const data = payload as Record<string, unknown>
  if (data.status !== SCHEMA_MISMATCH_STATUS) return null
  const missing = Array.isArray(data.missing_tables)
    ? data.missing_tables.filter((item): item is string => typeof item === 'string')
    : undefined
  return {
    expected: typeof data.expected === 'string' ? data.expected : '',
    actual: typeof data.actual === 'string' ? data.actual : '',
    reason: typeof data.reason === 'string' && data.reason ? data.reason : undefined,
    missing: missing && missing.length > 0 ? missing : undefined,
    fix: typeof data.fix === 'string' && data.fix.trim() ? data.fix : DEFAULT_SCHEMA_FIX,
  }
}

export async function probeSchemaMismatch(
  timeoutMs: number = SCHEMA_PROBE_TIMEOUT_MS,
): Promise<SchemaMismatchInfo | null> {
  try {
    const res = await api.get('/healthz', {
      timeout: timeoutMs,
      validateStatus: () => true,
      headers: { 'Cache-Control': 'no-cache', Pragma: 'no-cache' },
    })
    return parseSchemaMismatch(res?.data)
  } catch {
    return null
  }
}
