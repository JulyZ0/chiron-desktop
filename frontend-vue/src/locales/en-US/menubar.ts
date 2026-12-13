// Application menu bar copy. Kept in its own domain so it never collides with
// the market / welcome / settings files other people are editing.
export default {
  label: 'Application menu',
  app_name: 'Chiron',
  file: {
    label: 'File',
    new_session: 'New chat',
    open_settings: 'Open settings',
    check_update: 'Check for updates',
    about: 'About Chiron',
    close_window: 'Close window',
  },
  edit: {
    label: 'Edit',
    undo: 'Undo',
    redo: 'Redo',
    cut: 'Cut',
    copy: 'Copy',
    paste: 'Paste',
    select_all: 'Select all',
  },
  view: {
    label: 'View',
    toggle_theme: 'Toggle dark / light',
    toggle_fullscreen: 'Toggle fullscreen',
    reload: 'Reload interface',
  },
  help: {
    label: 'Help',
    about: 'About Chiron',
    shortcuts: 'Keyboard shortcuts',
    open_setup: 'Open connection setup',
    version: 'Version {version}',
    checking: 'Checking for updates…',
    up_to_date: 'You are on the latest version {version}',
    update_available: 'Version {version} is available',
    check_failed: 'Update check failed: {reason}',
    update_unsupported: 'Online updates are not available here',
  },
  about: {
    title: 'About Chiron',
    version: 'Version',
    platform: 'Platform',
    runtime: 'Runtime',
    close: 'Close',
  },
  action_failed: 'Action failed: {reason}',
}
