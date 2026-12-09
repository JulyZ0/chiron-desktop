export function isAbsolutePath(path: string): boolean {
  const p = String(path || '').trim()
  return /^[a-zA-Z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\\\')
}

function trimTrailingSlash(path: string): string {
  return path.replace(/[\\/]+$/, '')
}

export function projectRelative(raw: string, root: string): { rel: string; inside: boolean } {
  const normalized = String(raw || '').trim().replace(/\\/g, '/')
  if (!normalized) return { rel: '', inside: true }

  const rootNorm = trimTrailingSlash(String(root || '').trim().replace(/\\/g, '/'))
  if (rootNorm) {
    const lower = normalized.toLowerCase()
    const rootLower = rootNorm.toLowerCase()
    if (lower === rootLower) return { rel: '', inside: true }
    if (lower.startsWith(`${rootLower}/`)) {
      return { rel: normalized.slice(rootNorm.length + 1), inside: true }
    }
  }

  if (isAbsolutePath(normalized)) return { rel: '', inside: false }

  return { rel: normalized.replace(/^\.\//, ''), inside: true }
}

export function pathKey(path: string): string {
  return String(path || '')
    .trim()
    .replace(/\\/g, '/')
    .replace(/^\.\//, '')
    .toLowerCase()
}
