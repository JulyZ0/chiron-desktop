import { t, hasMessage } from '../i18n'

interface ApiErrorLike {
  response?: {
    status?: number
    data?: {
      error?: string
      message?: string
      code?: string
      retryable?: boolean
      params?: Record<string, unknown>
    }
  }
  code?: string
  message?: string
}

export function statusMessageKey(status?: number): string | null {
  switch (status) {
    case 400: return 'invalid_request'
    case 401: return 'auth_required'
    case 402: return 'insufficient_credits'
    case 403: return 'forbidden'
    case 404: return 'not_found'
    case 408: return 'timeout'
    case 413: return 'payload_too_large'
    case 429: return 'rate_limited'
    case 500:
    case 502:
    case 503:
    case 504: return 'service_unavailable'
    default: return null
  }
}

export function statusMessage(status?: number): string | null {
  const key = statusMessageKey(status)
  return key ? t(`errors.${key}`) : null
}

const SERVER_ERROR_MIN = 500

interface ErrorResponseLike {
  response?: { status?: number; data?: { error?: unknown; code?: unknown } }
}

export function serverErrorMessage(error: unknown, fallback: string): string {
  const detail = (error as ErrorResponseLike).response?.data?.error
  return typeof detail === 'string' && detail ? detail : fallback
}

export function errorStatus(error: unknown): number | undefined {
  return (error as ErrorResponseLike).response?.status
}

export function errorCode(error: unknown): string | undefined {
  const code = (error as ErrorResponseLike).response?.data?.code
  return typeof code === 'string' && code ? code : undefined
}

export function errorDetail(error: unknown, fallback: string): string {
  const err = (error ?? {}) as ErrorResponseLike & { message?: unknown }
  const detail = err.response?.data?.error
  if (typeof detail === 'string' && detail) return detail
  if (typeof err.message === 'string' && err.message) return err.message
  return fallback
}

export function errorMessageText(error: unknown, fallback: string): string {
  const msg = (error as { message?: unknown } | null | undefined)?.message
  return typeof msg === 'string' && msg ? msg : fallback
}

export function serverErrorDetail(error: unknown, fallback: string): string {
  const data = (error as { response?: { data?: unknown } } | null | undefined)?.response?.data
  const d = (data ?? {}) as { detail?: unknown; error?: unknown; message?: unknown }
  for (const value of [d.detail, d.error, d.message]) {
    if (typeof value === 'string' && value) return value
  }
  return fallback
}

function localizedCodeMessage(
  code?: string,
  params?: Record<string, unknown>,
): string | null {
  if (!code) return null
  const key = `errors.${code}`
  if (params && Object.keys(params).length && hasMessage(`${key}_in`)) {
    return t(`${key}_in`, params)
  }
  return hasMessage(key) ? t(key) : null
}

export function describeApiError(error: unknown, fallback?: string): string {
  const err = (error ?? {}) as ApiErrorLike
  const status = err.response?.status
  const serverMessage = serverErrorDetail(err, '') || undefined
  const code = err.response?.data?.code
  const params = err.response?.data?.params

  const byCode = localizedCodeMessage(code, params)
  const known = statusMessage(status)

  if (status && status >= SERVER_ERROR_MIN) {
    const base = byCode ?? known
    if (base && serverMessage && serverMessage !== base) return `${base}（${serverMessage}）`
    return base ?? serverMessage ?? t('errors.internal_error')
  }

  if (byCode) return byCode
  if (known) return known
  if (serverMessage) return serverMessage
  if (status) return t('errors.http_status', { status })

  const message = err.message || ''
  if (err.code === 'ECONNABORTED' || /timeout/i.test(message)) return t('errors.timeout')
  if (/network\s*error/i.test(message)) return t('errors.network_error')
  return fallback ?? t('errors.request_failed')
}
