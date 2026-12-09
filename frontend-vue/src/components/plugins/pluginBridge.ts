export const PLUGIN_REFERENCE_MESSAGE = 'chiron:reference-selection'

export interface PluginReferenceMessage {
  type: 'reference'
  text: string
}

export function parsePluginMessage(data: unknown): PluginReferenceMessage | null {
  if (!data || typeof data !== 'object') return null
  const message = data as { type?: unknown; text?: unknown }
  if (message.type !== PLUGIN_REFERENCE_MESSAGE) return null
  if (typeof message.text !== 'string') return null
  const text = message.text.trim()
  if (!text) return null
  return { type: 'reference', text }
}
