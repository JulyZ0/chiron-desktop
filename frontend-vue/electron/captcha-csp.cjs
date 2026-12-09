'use strict'

const CAPTCHA_PROVIDERS = {
  turnstile: {
    script: ['https://challenges.cloudflare.com'],
    frame: ['https://challenges.cloudflare.com'],
    connect: ['https://challenges.cloudflare.com'],
  },
  recaptcha: {
    script: ['https://www.google.com', 'https://www.gstatic.com'],
    frame: ['https://www.google.com', 'https://www.gstatic.com'],
    connect: ['https://www.google.com', 'https://www.gstatic.com'],
  },
  hcaptcha: {
    script: ['https://js.hcaptcha.com'],
    frame: ['https://js.hcaptcha.com', 'https://newassets.hcaptcha.com'],
    connect: ['https://js.hcaptcha.com', 'https://newassets.hcaptcha.com'],
  },
  tencent: {
    script: ['https://ssl.captcha.qq.com'],
    frame: ['https://ssl.captcha.qq.com', 'https://turing.captcha.qcloud.com'],
    connect: ['https://ssl.captcha.qq.com', 'https://turing.captcha.qcloud.com'],
  },
}

const DEFAULT_ENABLED_PROVIDERS = ['turnstile']

function parseProviderList(raw, fallback = DEFAULT_ENABLED_PROVIDERS) {
  if (raw === undefined || raw === null) return [...fallback]
  const list = String(raw)
    .split(',')
    .map(item => item.trim().toLowerCase())
    .filter(Boolean)
  if (!list.length) return []
  return [...new Set(list)]
}

function enabledProviders(raw = process.env.CHIRON_CAPTCHA_PROVIDERS) {
  return parseProviderList(raw)
}

function buildCaptchaCsp(enabled = enabledProviders()) {
  const script = new Set()
  const frame = new Set()
  const connect = new Set()
  for (const id of enabled) {
    const spec = CAPTCHA_PROVIDERS[id]
    if (!spec) continue
    spec.script.forEach(o => script.add(o))
    spec.frame.forEach(o => frame.add(o))
    spec.connect.forEach(o => connect.add(o))
  }
  return { script: [...script], frame: [...frame], connect: [...connect] }
}

module.exports = {
  CAPTCHA_PROVIDERS,
  DEFAULT_ENABLED_PROVIDERS,
  parseProviderList,
  enabledProviders,
  buildCaptchaCsp,
}
