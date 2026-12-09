export const REDACTED = '[REDACTED]'

const PATTERNS: Array<{ kind: string; re: RegExp }> = [
  { kind: 'anthropic_key', re: /sk-ant-[A-Za-z0-9_-]{16,}/g },
  { kind: 'openai_key', re: /\bsk-[A-Za-z0-9_-]{16,}/g },
  { kind: 'github_token', re: /\bgh[pousr]_[A-Za-z0-9]{20,}/g },
  { kind: 'aws_access_key', re: /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g },
  { kind: 'google_api_key', re: /\bAIza[0-9A-Za-z_-]{30,}/g },
  { kind: 'slack_token', re: /\bxox[abprs]-[A-Za-z0-9-]{10,}/g },
  { kind: 'bearer_token', re: /\bBearer\s+[A-Za-z0-9._-]{20,}/g },
  { kind: 'jwt', re: /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}/g },
  { kind: 'private_key_block', re: /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----/g },
  {
    kind: 'json_secret_field',
    re: /"(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|secret|token|password|passwd|pwd)"\s*:\s*"[^"]{8,}"/gi,
  },
  {
    kind: 'password_assignment',
    re: /\b(?:password|passwd|pwd)['"]?\s*[:=]\s*["']?[^\s"',]{8,}/gi,
  },
  { kind: 'url_credentials', re: /\/\/[^/@\s]+:[^/@\s]+@/g },
]

export function redactText(input: unknown): string {
  const text = typeof input === 'string' ? input : input == null ? '' : String(input)
  if (!text) return ''
  let out = text
  for (const { kind, re } of PATTERNS) {
    out = out.replace(re, `[REDACTED:${kind}]`)
  }
  return out
}

const SENSITIVE_HEADERS = new Set(['authorization', 'cookie', 'set-cookie', 'x-api-key', 'proxy-authorization'])

function redactHeaders(headers: unknown): unknown {
  if (!headers || typeof headers !== 'object') return headers
  const out: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(headers as Record<string, unknown>)) {
    out[key] = SENSITIVE_HEADERS.has(key.toLowerCase()) ? REDACTED : redactUnknown(value)
  }
  return out
}

export function redactUnknown(value: unknown, depth = 0): unknown {
  if (depth > 6) return REDACTED
  if (value == null) return value
  if (typeof value === 'string') return redactText(value)
  if (typeof value === 'number' || typeof value === 'boolean') return value
  if (Array.isArray(value)) return value.map(item => redactUnknown(item, depth + 1))
  if (typeof value !== 'object') return String(value)

  const src = value as Record<string, unknown>
  const out: Record<string, unknown> = {}
  for (const [key, item] of Object.entries(src)) {
    const lower = key.toLowerCase()
    if (SENSITIVE_HEADERS.has(lower)) {
      out[key] = REDACTED
      continue
    }
    if (lower === 'headers' || lower === 'config') {
      out[key] = redactHeaders(item)
      continue
    }
    out[key] = redactUnknown(item, depth + 1)
  }
  return out
}

export function summarizeApiError(error: unknown): {
  status: number
  code: string
  requestId: string
  message: string
} {
  const err = (error ?? {}) as {
    response?: { status?: number; data?: unknown; headers?: Record<string, unknown> }
    code?: string
    message?: string
    config?: { headers?: Record<string, unknown> }
  }
  const headers = err.response?.headers ?? {}
  const requestId = String(
    headers['x-request-id'] ?? headers['x-request-id'.toUpperCase()] ?? '',
  )
  return {
    status: Number(err.response?.status) || 0,
    code: String(err.code || ''),
    requestId,
    message: redactText(err.message || ''),
  }
}
