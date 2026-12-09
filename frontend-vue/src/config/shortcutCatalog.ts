import type { ShortcutDef } from '../composables/useKeyboardShortcuts'

export type ShortcutGroup = 'navigation' | 'conversation' | 'panel'

export interface ShortcutSpec extends ShortcutDef {
  labelKey: string
  group: ShortcutGroup
}

const CATALOG = [
  {
    id: 'close-shortcuts-help',
    defaultKeys: 'escape',
    labelKey: 'settings.shortcut_close_shortcuts_help',
    group: 'panel',
    customizable: false,
  },
  {
    id: 'open-command-palette',
    defaultKeys: 'mod+k',
    labelKey: 'settings.shortcut_open_command_palette',
    group: 'navigation',
  },
  {
    id: 'open-session-list',
    defaultKeys: 'mod+shift+k',
    labelKey: 'settings.shortcut_open_session_list',
    group: 'navigation',
  },
  {
    id: 'find-in-transcript',
    defaultKeys: 'mod+f',
    labelKey: 'settings.shortcut_find_in_transcript',
    group: 'navigation',
  },
  {
    id: 'show-shortcuts',
    defaultKeys: 'shift+?',
    labelKey: 'settings.shortcut_show_shortcuts',
    group: 'navigation',
  },
  {
    id: 'close-session-map',
    defaultKeys: 'escape',
    labelKey: 'settings.shortcut_close_session_map',
    group: 'conversation',
  },
  {
    id: 'stop-generation',
    defaultKeys: 'escape',
    labelKey: 'settings.shortcut_stop_generation',
    group: 'conversation',
  },
  {
    id: 'close-overlays',
    defaultKeys: 'escape',
    labelKey: 'settings.shortcut_close_overlays',
    group: 'panel',
  },
  {
    id: 'close-panel',
    defaultKeys: 'escape',
    labelKey: 'settings.shortcut_close_panel',
    group: 'panel',
  },
  {
    id: 'goto-workspace-dialogue',
    defaultKeys: 'mod+1',
    labelKey: 'settings.shortcut_goto_dialogue',
    group: 'navigation',
  },
  {
    id: 'goto-workspace-agent',
    defaultKeys: 'mod+2',
    labelKey: 'settings.shortcut_goto_agent',
    group: 'navigation',
  },
  {
    id: 'goto-workspace-skill',
    defaultKeys: 'mod+3',
    labelKey: 'settings.shortcut_goto_skill',
    group: 'navigation',
  },
  {
    id: 'goto-workspace-knowledge',
    defaultKeys: 'mod+4',
    labelKey: 'settings.shortcut_goto_knowledge',
    group: 'navigation',
  },
  {
    id: 'goto-workspace-plugin',
    defaultKeys: 'mod+5',
    labelKey: 'settings.shortcut_goto_plugin',
    group: 'navigation',
  },
] as const satisfies readonly ShortcutSpec[]

export const SHORTCUT_CATALOG: readonly ShortcutSpec[] = CATALOG

export type ShortcutId = (typeof CATALOG)[number]['id']

export const SHORTCUT_GROUP_LABEL_KEY: Record<ShortcutGroup, string> = {
  navigation: 'settings.shortcuts_group_navigation',
  conversation: 'settings.shortcuts_group_conversation',
  panel: 'settings.shortcuts_group_panel',
}
