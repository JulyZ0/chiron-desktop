const HAS_EXT = /(^|[\\/])[^\\/\s]+\.[A-Za-z0-9]{1,8}$/

const NOT_A_PATH = /^(https?:|mailto:|data:|git@|\/\/)/i

export function isLikelyProjectPath(text: string): boolean {
  const value = String(text || '').trim()
  if (!value || value.length > 180) return false
  if (/\s/.test(value)) return false
  if (NOT_A_PATH.test(value)) return false
  return HAS_EXT.test(value)
}
