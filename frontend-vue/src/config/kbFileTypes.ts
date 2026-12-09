export const KB_SELF_HOSTED_SUFFIXES = ['.pdf'] as const
export const KB_CLOUD_SUFFIXES = ['.doc', '.docx', '.pdf', '.ppt', '.pptx'] as const

export function kbSupportedSuffixes(provider?: string | null): readonly string[] {
  if (provider === 'selfhosted') return KB_SELF_HOSTED_SUFFIXES
  if (provider === 'cloud') return KB_CLOUD_SUFFIXES
  return Array.from(
    new Set<string>([...KB_SELF_HOSTED_SUFFIXES, ...KB_CLOUD_SUFFIXES]),
  ).sort()
}

export function isSupportedKbFile(
  provider: string | null | undefined,
  name: string,
): boolean {
  const dot = name.lastIndexOf('.')
  if (dot < 0) return false
  const ext = name.slice(dot).toLowerCase()
  return kbSupportedSuffixes(provider).includes(ext)
}

export function kbAcceptAttr(provider?: string | null): string {
  return kbSupportedSuffixes(provider).join(',')
}
