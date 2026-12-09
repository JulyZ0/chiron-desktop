import api from './index'


export interface UserAPIKey {
  id: string
  name: string
  created_at?: string
  last_used_at?: string
  expires_at?: string
  revoked: boolean
}

export interface CreatedUserAPIKey extends UserAPIKey {
  key: string
}

export async function listUserApiKeys(): Promise<UserAPIKey[]> {
  const { data } = await api.get('/v1/api-keys')
  return data?.data ?? []
}

export async function createUserApiKey(name: string): Promise<CreatedUserAPIKey> {
  const { data } = await api.post('/v1/api-keys', { name })
  return data?.data
}

export async function revokeUserApiKey(id: string): Promise<void> {
  await api.delete(`/v1/api-keys/${encodeURIComponent(id)}`)
}
