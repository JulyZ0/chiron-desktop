function desktopCopy(text: string): Promise<boolean> | null {
  const host = (globalThis as { chironDesktop?: { copyText?: (v: string) => Promise<{ ok?: boolean }> } })
    .chironDesktop
  if (!host || typeof host.copyText !== 'function') return null
  return host
    .copyText(text)
    .then(result => result?.ok === true)
    .catch(() => false)
}

function legacyCopy(text: string): boolean {
  if (typeof document === 'undefined' || !document.body) return false
  try {
    const area = document.createElement('textarea')
    area.value = text
    area.setAttribute('readonly', '')
    area.style.position = 'fixed'
    area.style.top = '-1000px'
    area.style.left = '-1000px'
    area.style.opacity = '0'
    document.body.appendChild(area)
    const previous = document.activeElement as HTMLElement | null
    area.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(area)
    previous?.focus?.()
    return ok
  } catch {
    return false
  }
}

export async function copyText(text: string): Promise<boolean> {
  const value = String(text ?? '')

  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value)
      return true
    }
  } catch {
  }

  const viaDesktop = desktopCopy(value)
  if (viaDesktop && (await viaDesktop)) return true

  return legacyCopy(value)
}

export async function copyTextOrThrow(text: string): Promise<void> {
  if (!(await copyText(text))) throw new Error('copy failed')
}
