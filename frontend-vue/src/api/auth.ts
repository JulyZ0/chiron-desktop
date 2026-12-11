import api from './index'


export interface CaptchaPublicConfig {
  enabled: boolean
  provider?: string
  site_key?: string
  verify_url?: string
}

export interface CaptchaAdminConfig {
  provider: string
  site_key: string
  secret: string
  verify_url?: string
  enabled: boolean
}


export interface SsoPublicProvider {
  id: string
  name: string
  display_name: string
  provider_type: string
  icon: string
  sort_order: number
  protocol: string
}

export async function listPublicSsoProviders(): Promise<SsoPublicProvider[]> {
  const { data } = await api.get('/v1/auth/sso/providers')
  return data?.data ?? []
}

export interface AuthUser {
  id: string
  email: string
  name: string
  role: string
  tenant_id: number
}

export interface SsoProvider {
  id: string
  name: string
  issuer: string
  client_id: string
  client_secret: string
  scopes: string[]
  enabled: boolean
  auto_provision: boolean
  role_mapping: Record<string, string>
  protocol: string
  provider_type: string
  display_name: string
  icon: string
  sort_order: number
  auth_url: string
  token_url: string
  userinfo_url: string
  extra: Record<string, string>
  created_at?: string
  updated_at?: string
}

export function ssoLoginURL(providerId: string, mode?: 'bind'): string {
  const base = (api.defaults?.baseURL || '').replace(/\/$/, '')
  const u = `${base}/v1/auth/sso/login/${encodeURIComponent(providerId)}`
  return mode === 'bind' ? `${u}?mode=bind` : u
}


export interface SmsStatus {
  enabled: boolean
  login_enabled: boolean
}

export interface SendSmsCodeResult {
  status: string
  expire_seconds: number
  interval: number
}

export interface SmsAdminConfig {
  provider: string
  sign_name: string
  template_id: string
  access_key_id: string
  secret: string
  endpoint: string
  code_ttl_seconds: number
  send_interval_seconds: number
  daily_limit: number
  login_enabled: boolean
  auto_register: boolean
  enabled: boolean
  exists?: boolean
}


export interface EmailStatus {
  enabled: boolean
  login_enabled: boolean
  register_verify: boolean
  reset_enabled: boolean
}

export interface SendEmailCodeResult {
  status: string
  expire_seconds: number
  interval: number
}

export interface MailAdminConfig {
  provider: 'smtp' | 'qingchen'
  enabled: boolean
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_password: string
  smtp_security: 'none' | 'starttls' | 'ssl'
  smtp_skip_verify: boolean
  api_base_url: string
  api_key: string
  api_channel_id: number
  api_template_id: number
  from_address: string
  from_name: string
  reply_to: string
  site_name: string
  app_base_url: string
  login_enabled: boolean
  register_verify: boolean
  auto_register: boolean
  reset_enabled: boolean
  welcome_enabled: boolean
  code_subject: string
  code_body: string
  welcome_subject: string
  welcome_body: string
  reset_subject: string
  reset_body: string
  code_ttl_seconds: number
  send_interval_seconds: number
  daily_limit: number
  timeout_seconds: number
  exists?: boolean
}

export async function acceptInvite(token: string, password: string): Promise<void> {
  await api.post(
    '/v1/auth/invite/accept',
    { token, password },
    { __silent: true },
  )
}
