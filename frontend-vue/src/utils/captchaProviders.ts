export interface CaptchaCspOrigins {
  script: string[]
  frame: string[]
  connect: string[]
}

export interface CaptchaProviderSpec extends CaptchaCspOrigins {
  id: string
  scriptUrls: string[]
}

export const CAPTCHA_PROVIDERS: Record<string, CaptchaProviderSpec> = {
  turnstile: {
    id: 'turnstile',
    scriptUrls: ['https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'],
    script: ['https://challenges.cloudflare.com'],
    frame: ['https://challenges.cloudflare.com'],
    connect: ['https://challenges.cloudflare.com'],
  },
  recaptcha: {
    id: 'recaptcha',
    scriptUrls: ['https://www.google.com/recaptcha/api.js?render=explicit'],
    script: ['https://www.google.com', 'https://www.gstatic.com'],
    frame: ['https://www.google.com', 'https://www.gstatic.com'],
    connect: ['https://www.google.com', 'https://www.gstatic.com'],
  },
  hcaptcha: {
    id: 'hcaptcha',
    scriptUrls: ['https://js.hcaptcha.com/1/api.js?render=explicit'],
    script: ['https://js.hcaptcha.com'],
    frame: ['https://js.hcaptcha.com', 'https://newassets.hcaptcha.com'],
    connect: ['https://js.hcaptcha.com', 'https://newassets.hcaptcha.com'],
  },
  tencent: {
    id: 'tencent',
    scriptUrls: ['https://ssl.captcha.qq.com/TCaptcha.js'],
    script: ['https://ssl.captcha.qq.com'],
    frame: ['https://ssl.captcha.qq.com', 'https://turing.captcha.qcloud.com'],
    connect: ['https://ssl.captcha.qq.com', 'https://turing.captcha.qcloud.com'],
  },
}

export const DEFAULT_ENABLED_PROVIDERS: string[] = ['turnstile']

export const CAPTCHA_PROVIDERS_ENV = 'VITE_CAPTCHA_PROVIDERS'

export function parseProviderList(
  raw: string | null | undefined,
  fallback: readonly string[] = DEFAULT_ENABLED_PROVIDERS,
): string[] {
  if (raw === undefined || raw === null) return [...fallback]
  const list = raw
    .split(',')
    .map(item => item.trim().toLowerCase())
    .filter(Boolean)
  if (!list.length) return []
  return [...new Set(list)]
}

export function enabledCaptchaProviders(
  env: Record<string, unknown> | undefined = import.meta.env as unknown as Record<string, unknown>,
): string[] {
  const raw = env?.[CAPTCHA_PROVIDERS_ENV]
  return parseProviderList(typeof raw === 'string' ? raw : undefined)
}

export function isCaptchaProviderEnabled(
  provider: string,
  env?: Record<string, unknown>,
): boolean {
  if (provider === 'custom') return true
  return enabledCaptchaProviders(env).includes(provider)
}

export function captchaScriptUrl(provider: string): string | null {
  return CAPTCHA_PROVIDERS[provider]?.scriptUrls[0] ?? null
}

export function buildCaptchaCsp(enabled: readonly string[]): CaptchaCspOrigins {
  const script = new Set<string>()
  const frame = new Set<string>()
  const connect = new Set<string>()
  for (const id of enabled) {
    const spec = CAPTCHA_PROVIDERS[id]
    if (!spec) continue
    spec.script.forEach(o => script.add(o))
    spec.frame.forEach(o => frame.add(o))
    spec.connect.forEach(o => connect.add(o))
  }
  return { script: [...script], frame: [...frame], connect: [...connect] }
}

export function renderCaptchaCspDirectives(enabled: readonly string[] = enabledCaptchaProviders()): string[] {
  const { script, frame, connect } = buildCaptchaCsp(enabled)
  const directives: string[] = []
  if (script.length) directives.push(`script-src 'self' ${script.join(' ')}`)
  if (frame.length) directives.push(`frame-src 'self' blob: ${frame.join(' ')}`)
  if (connect.length) directives.push(`connect-src 'self' ws: wss: ${connect.join(' ')}`)
  return directives
}
