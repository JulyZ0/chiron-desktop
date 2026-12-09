import type { ZcodePluginUi } from '../../api/zcodePlugins'

export const DEFAULT_PLUGIN_ENTRY = 'index.html'

export interface PluginSurfaceInfo {
  name: string
  version: string
  entry: string
  title: string
}

export function pluginUiEntry(ui?: ZcodePluginUi | null): string {
  if (ui?.entry) return ui.entry
  const surface = ui?.surfaces?.[0]
  if (surface?.entry) return surface.entry
  if (surface?.resourceUri) return surface.resourceUri.split('/').pop() || DEFAULT_PLUGIN_ENTRY
  return DEFAULT_PLUGIN_ENTRY
}
