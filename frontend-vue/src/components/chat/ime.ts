export const GHOST_ENTER_WINDOW_MS = 500

export function classifyEnter(
  lastCompositionEndAt: number,
  now: number,
): { ghost: boolean; nextTimestamp: number } {
  if (lastCompositionEndAt > 0 && now - lastCompositionEndAt < GHOST_ENTER_WINDOW_MS) {
    return { ghost: true, nextTimestamp: 0 }
  }
  return { ghost: false, nextTimestamp: lastCompositionEndAt }
}
