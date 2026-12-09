'use strict'

const DEFAULT_BINDING = 'CommandOrControl+Alt+Space'

const MAX_BINDING_LENGTH = 128

const MODIFIER_WORDS = [
  'CommandOrControl',
  'CmdOrCtrl',
  'Command',
  'Cmd',
  'Control',
  'Ctrl',
  'Alt',
  'Option',
  'AltGr',
  'Shift',
  'Super',
  'Meta',
]

const modifierPattern = new RegExp(`^(${MODIFIER_WORDS.join('|')})$`, 'i')

function normalizeBinding(value) {
  if (typeof value !== 'string') return { ok: false, binding: '', reason: 'not-a-string' }
  if (value.length > MAX_BINDING_LENGTH) return { ok: false, binding: '', reason: 'too-long' }
  const binding = value.trim().replace(/\s+/g, '')
  if (!binding) return { ok: true, binding: '' }
  const parts = binding.split('+')
  const key = parts[parts.length - 1]
  if (!key) return { ok: false, binding: '', reason: 'no-key' }
  const modifiers = parts.slice(0, -1)
  if (modifiers.length === 0) return { ok: false, binding: '', reason: 'no-modifier' }
  if (!modifiers.every(part => modifierPattern.test(part))) {
    return { ok: false, binding: '', reason: 'no-modifier' }
  }
  const canonical = modifiers.map(part => {
    const lower = part.toLowerCase()
    if (lower === 'cmdorctrl' || lower === 'commandorcontrol') return 'CommandOrControl'
    if (lower === 'cmd' || lower === 'command') return 'Command'
    if (lower === 'ctrl' || lower === 'control') return 'Control'
    if (lower === 'option' || lower === 'alt') return 'Alt'
    if (lower === 'super' || lower === 'meta') return 'Super'
    if (lower === 'altgr') return 'AltGr'
    return 'Shift'
  })
  return { ok: true, binding: [...canonical, key].join('+') }
}

function createGlobalShortcut({ globalShortcut, binding = '', save, press } = {}) {
  let state = { binding: '', status: 'disabled', error: '' }
  let closed = false

  function release() {
    if (state.status === 'registered' && state.binding && globalShortcut) {
      try {
        globalShortcut.unregister(state.binding)
      } catch {
      }
    }
  }

  function register(value) {
    try {
      return globalShortcut.register(value, press || (() => {})) ? '' : 'unavailable'
    } catch {
      return 'invalid'
    }
  }

  function apply(value, persist) {
    if (closed) return { ...state, error: 'quitting' }
    const normalized = normalizeBinding(value)
    if (!normalized.ok) return { ...state, error: normalized.reason }
    const next = normalized.binding
    const previous = state

    if (next === previous.binding && previous.status === 'registered') return { ...previous }

    release()

    let failure = ''
    if (next) {
      failure = register(next)
      if (failure) {
        if (previous.status === 'registered' && previous.binding) {
          const restored = register(previous.binding)
          state = restored
            ? { ...previous }
            : { binding: next, status: restored, error: restored }
        } else {
          state = { binding: next, status: failure, error: failure }
        }
        return { ...state }
      }
    }

    if (persist) {
      try {
        save?.(next)
      } catch {
        if (next) release()
        if (previous.status === 'registered' && previous.binding) register(previous.binding)
        state = { ...previous, error: 'save' }
        return { ...state }
      }
    }

    state = { binding: next, status: next ? 'registered' : 'disabled', error: '' }
    return { ...state }
  }

  return {
    start() {
      const result = apply(binding, false)
      if (result.error) {
        state = { binding: result.binding || String(binding || ''), status: result.status === 'disabled' ? result.error : result.status, error: result.error }
      }
      return { ...state }
    },
    read() {
      return { ...state }
    },
    apply(value) {
      return apply(value, true)
    },
    close() {
      closed = true
      release()
      state = { ...state, status: state.status === 'registered' ? 'disabled' : state.status }
    },
  }
}

module.exports = {
  DEFAULT_BINDING,
  MAX_BINDING_LENGTH,
  MODIFIER_WORDS,
  normalizeBinding,
  createGlobalShortcut,
}
