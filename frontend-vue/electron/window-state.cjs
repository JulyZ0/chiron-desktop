'use strict'
const fs = require('node:fs')
const path = require('node:path')

const SAVE_DELAY_MS = 400

const GRAB = { width: 120, height: 40 }

function stateFile(userData) {
  const dir = String(userData || '')
  if (!dir) return ''
  return path.join(dir, 'window-state.json')
}

const whole = value => Number.isFinite(value) && Number.isInteger(value)

function loadState(file) {
  if (!file) return null
  try {
    const raw = JSON.parse(fs.readFileSync(file, 'utf8'))
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
    if (!whole(raw.width) || !whole(raw.height) || raw.width <= 0 || raw.height <= 0) return null
    const placed = whole(raw.x) && whole(raw.y)
    return {
      ...(placed ? { x: raw.x, y: raw.y } : {}),
      width: raw.width,
      height: raw.height,
      maximized: raw.maximized === true,
    }
  } catch {
    return null
  }
}

function saveState(file, state) {
  if (!file) throw new Error('no-state-file')
  fs.mkdirSync(path.dirname(file), { recursive: true })
  const tmp = `${file}.tmp`
  fs.writeFileSync(tmp, JSON.stringify(state), 'utf8')
  fs.renameSync(tmp, file)
}

function grabbable(saved, areas) {
  if (!saved || saved.x === undefined || saved.y === undefined) return null
  const list = Array.isArray(areas) ? areas : []
  return (
    list.find(area => {
      if (!area) return false
      const across = Math.min(saved.x + saved.width, area.x + area.width) - Math.max(saved.x, area.x)
      const enoughWidth = across >= Math.min(GRAB.width, saved.width)
      const grabTop = saved.y
      const grabBottom = saved.y + Math.min(GRAB.height, saved.height)
      return enoughWidth && grabTop >= area.y && grabBottom <= area.y + area.height
    }) || null
  )
}

function placement({ saved, areas, primary, fallback, min } = {}) {
  const base = { ...(fallback || {}) }
  const minimum = { width: Number(min?.width) || 0, height: Number(min?.height) || 0 }
  if (!saved) return { ...base, maximized: false }

  const home = grabbable(saved, areas)
  const area = home || primary
  const clamp = (value, lo, span) => Math.max(lo, Math.min(value, lo + span))
  if (!area || !Number.isFinite(area.width) || !Number.isFinite(area.height)) {
    return { ...base, maximized: saved.maximized === true }
  }

  const width = Math.max(minimum.width, Math.min(saved.width, area.width))
  const height = Math.max(minimum.height, Math.min(saved.height, area.height))
  if (!home) return { width, height, maximized: saved.maximized === true }

  return {
    x: Math.round(clamp(saved.x, area.x, area.width - width)),
    y: Math.round(clamp(saved.y, area.y, area.height - height)),
    width: Math.round(width),
    height: Math.round(height),
    maximized: saved.maximized === true,
  }
}

const settled = win => !win.isMinimized() && !win.isFullScreen()

function capture(win) {
  return { ...win.getNormalBounds(), maximized: win.isMaximized() }
}

function track(win, file, options = {}) {
  const delay = Number.isFinite(options.delay) ? options.delay : SAVE_DELAY_MS
  const schedule = options.timer || setTimeout
  const unschedule = options.untimer || clearTimeout
  let pending = null

  const flush = () => {
    pending = null
    if (!win || win.isDestroyed() || !settled(win)) return
    try {
      saveState(file, capture(win))
    } catch {
    }
  }

  const later = () => {
    if (pending) unschedule(pending)
    pending = schedule(flush, delay)
  }

  for (const event of ['resize', 'move', 'maximize', 'unmaximize']) win.on(event, later)
  win.on('close', () => {
    if (pending) unschedule(pending)
    flush()
  })

  return flush
}

module.exports = {
  SAVE_DELAY_MS,
  GRAB,
  stateFile,
  loadState,
  saveState,
  grabbable,
  placement,
  track,
}
