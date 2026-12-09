import DOMPurify from 'dompurify'
import { t } from '../../i18n'


export interface MermaidAdapter {
  initialize(options: Record<string, unknown>): void
  render(id: string, code: string): Promise<{ svg: string }>
}

export interface RenderOptions {
  dark: boolean
}

let injected: MermaidAdapter | null = null
let loader: Promise<MermaidAdapter> | null = null
let seq = 0

export function setMermaidAdapter(adapter: MermaidAdapter | null): void {
  injected = adapter
  loader = null
}

function loadAdapter(): Promise<MermaidAdapter> {
  if (injected) return Promise.resolve(injected)
  if (!loader) {
    loader = import('mermaid')
      .then(mod => ((mod as { default?: MermaidAdapter }).default ?? (mod as unknown as MermaidAdapter)))
      .catch((err) => {
        loader = null
        throw err
      })
  }
  return loader
}


const SVG_ALLOWED_TAGS = [
  'svg', 'g', 'defs', 'desc', 'title', 'symbol', 'use', 'marker', 'pattern', 'style',
  'path', 'rect', 'circle', 'ellipse', 'line', 'polyline', 'polygon',
  'text', 'tspan', 'textPath',
  'linearGradient', 'radialGradient', 'stop', 'clipPath', 'mask', 'a',
  'filter', 'feGaussianBlur', 'feOffset', 'feBlend', 'feColorMatrix',
  'feMerge', 'feMergeNode', 'feFlood', 'feComposite', 'feDropShadow',
  'math', 'mrow', 'mi', 'mo', 'mn', 'ms', 'mtext', 'mspace', 'msub', 'msup',
  'msubsup', 'mfrac', 'msqrt', 'mroot', 'mover', 'munder', 'munderover',
  'mtable', 'mtr', 'mtd',
] as const

const SVG_ALLOWED_ATTRS = [
  'id', 'class', 'role', 'aria-label', 'aria-hidden', 'aria-roledescription',
  'xmlns', 'xmlns:xlink', 'version', 'xml:space', 'transform',
  'viewBox', 'preserveAspectRatio',
  'd', 'points', 'pathLength', 'x', 'y', 'x1', 'y1', 'x2', 'y2', 'dx', 'dy', 'rotate',
  'cx', 'cy', 'r', 'rx', 'ry', 'fx', 'fy', 'width', 'height', 'offset',
  'fill', 'fill-opacity', 'fill-rule', 'stroke', 'stroke-width', 'stroke-opacity',
  'stroke-linecap', 'stroke-linejoin', 'stroke-dasharray', 'stroke-dashoffset',
  'stroke-miterlimit', 'opacity', 'color', 'paint-order', 'shape-rendering',
  'vector-effect', 'visibility', 'display', 'clip-path', 'clip-rule', 'mask',
  'marker-start', 'marker-mid', 'marker-end', 'markerWidth', 'markerHeight',
  'markerUnits', 'refX', 'refY', 'orient', 'gradientUnits', 'gradientTransform',
  'patternUnits', 'patternContentUnits', 'clipPathUnits', 'maskUnits',
  'stop-color', 'stop-opacity', 'filter', 'filterUnits',
  'font-family', 'font-size', 'font-weight', 'font-style', 'letter-spacing',
  'word-spacing', 'text-anchor', 'dominant-baseline', 'alignment-baseline',
  'text-decoration', 'textLength', 'lengthAdjust',
  'href', 'xlink:href', 'rel', 'target',
  'data-id', 'data-et', 'data-points', 'data-type', 'data-look',
] as const

const SVG_ALLOWED_CSS_PROPS = new Set([
  'fill', 'fill-opacity', 'fill-rule', 'stroke', 'stroke-width', 'stroke-opacity',
  'stroke-linecap', 'stroke-linejoin', 'stroke-dasharray', 'stroke-dashoffset',
  'stroke-miterlimit', 'opacity', 'color', 'font-family', 'font-size', 'font-weight',
  'font-style', 'letter-spacing', 'word-spacing', 'text-anchor', 'text-decoration',
  'dominant-baseline', 'alignment-baseline', 'shape-rendering', 'paint-order',
  'visibility', 'display', 'vector-effect', 'stop-color', 'stop-opacity',
])

const URI_ALLOWED_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

const URI_ATTRS = new Set(['href', 'xlink:href', 'src', 'action', 'formaction', 'poster', 'cite'])

function expandCase(names: readonly string[]): string[] {
  const out = new Set<string>()
  for (const n of names) {
    out.add(n)
    out.add(n.toLowerCase())
  }
  return [...out]
}

const ALLOWED_TAGS = expandCase(SVG_ALLOWED_TAGS)
const ALLOWED_ATTRS = expandCase(SVG_ALLOWED_ATTRS)
const ALLOWED_TAG_SET = new Set(ALLOWED_TAGS.map(n => n.toLowerCase()))
const ALLOWED_ATTR_SET = new Set(ALLOWED_ATTRS.map(n => n.toLowerCase()))

function normalizeUri(raw: string): string {
  return raw
    // eslint-disable-next-line no-control-regex
    .replace(/[\u0000-\u0020\u007f-\u00a0\u200b-\u200f\u202a-\u202e\u2060\ufeff]/g, '')
    .toLowerCase()
}

function isSafeUri(raw: string): boolean {
  const value = normalizeUri(raw)
  if (!value) return false
  const scheme = /^([a-z][a-z0-9+.-]*):/.exec(value)
  if (!scheme) return true
  const proto = `${scheme[1]}:`
  if (proto === 'data:') {
    return /^data:image\/(png|jpe?g|gif|webp|bmp)[;,]/.test(value)
  }
  return URI_ALLOWED_PROTOCOLS.has(proto)
}

function isSafeCssValue(value: string): boolean {
  const v = value.toLowerCase()
  return !/url\s*\(|expression\s*\(|javascript:|vbscript:|-moz-binding|behavior\s*:|@import|image-set|image\s*\(|var\s*\(/.test(v)
}

export function sanitizeCssDeclarations(css: string): string {
  return css
    .split(';')
    .map(decl => decl.trim())
    .filter(Boolean)
    .map((decl) => {
      const colon = decl.indexOf(':')
      if (colon <= 0) return ''
      const prop = decl.slice(0, colon).trim().toLowerCase()
      const value = decl.slice(colon + 1).trim()
      if (!prop || !value) return ''
      if (!SVG_ALLOWED_CSS_PROPS.has(prop)) return ''
      if (!isSafeCssValue(value)) return ''
      return `${prop}: ${value}`
    })
    .filter(Boolean)
    .join('; ')
}

export function sanitizeCssText(css: string): string {
  const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const withoutAtRules = withoutComments.replace(/@[^{;}]*(\{[^{}]*\}|;)?/g, '')
  const rules = withoutAtRules.match(/[^{}]+\{[^{}]*\}/g) ?? []
  const out: string[] = []
  for (const rule of rules) {
    const brace = rule.indexOf('{')
    const selector = rule.slice(0, brace).trim()
    const body = rule.slice(brace + 1, rule.lastIndexOf('}'))
    if (!selector || selector.includes('@')) continue
    if (/url\s*\(|expression|javascript:|-moz-binding|behavior\s*:/i.test(selector)) continue
    const declarations = sanitizeCssDeclarations(body)
    if (!declarations) continue
    out.push(`${selector} { ${declarations} }`)
  }
  return out.join('\n')
}

const purify = DOMPurify as unknown as {
  sanitize?: (dirty: string, config: Record<string, unknown>) => string
}

export function sanitizeMermaidSvg(svg: string): string {
  if (!svg || typeof svg !== 'string') return ''
  if (typeof purify.sanitize !== 'function') return ''

  const raw = new DOMParser().parseFromString(svg, 'image/svg+xml')
  if (raw.querySelector('parsererror')) return ''
  if (raw.documentElement?.localName.toLowerCase() !== 'svg') return ''

  const cleaned = purify.sanitize(svg, {
    USE_PROFILES: { svg: true, svgFilters: true, mathMl: true },
    ALLOWED_TAGS,
    ALLOWED_ATTRS,
    ALLOW_DATA_ATTR: false,
    FORBID_TAGS: [
      'script', 'foreignobject', 'iframe', 'frame', 'object', 'embed', 'audio',
      'video', 'animate', 'animatemotion', 'animatetransform', 'set', 'handler',
      'listener', 'image', 'link', 'meta', 'base', 'form', 'input', 'button',
    ],
    FORBID_ATTRS: ['src', 'srcset', 'formaction', 'action', 'ping', 'nonce'],
    SANITIZE_DOM: true,
    KEEP_CONTENT: false,
  })
  if (!cleaned) return ''

  const doc = new DOMParser().parseFromString(cleaned, 'image/svg+xml')
  if (doc.querySelector('parsererror')) return ''
  const root = doc.documentElement
  if (!root || root.localName.toLowerCase() !== 'svg') return ''

  for (const el of [root, ...Array.from(root.querySelectorAll('*'))]) {
    const tag = el.localName.toLowerCase()
    if (tag !== 'svg' && !ALLOWED_TAG_SET.has(tag)) {
      el.remove()
      continue
    }
    for (const attr of Array.from(el.attributes)) {
      const name = attr.name.toLowerCase()
      if (name.startsWith('on')) {
        el.removeAttribute(attr.name)
        continue
      }
      if (URI_ATTRS.has(name)) {
        if (!isSafeUri(attr.value)) el.removeAttribute(attr.name)
        continue
      }
      if (name === 'style') {
        const css = sanitizeCssDeclarations(attr.value)
        if (css) el.setAttribute(attr.name, css)
        else el.removeAttribute(attr.name)
        continue
      }
      if (!ALLOWED_ATTR_SET.has(name)) el.removeAttribute(attr.name)
    }
    if (tag === 'style') {
      const css = sanitizeCssText(el.textContent || '')
      if (css) el.textContent = css
      else el.remove()
    }
  }

  const out = new XMLSerializer().serializeToString(root)
  return /<script[\s>]/i.test(out) ? '' : out
}

export async function renderMermaidBlocks(host: HTMLElement, options: RenderOptions): Promise<void> {
  const slots = host.querySelectorAll<HTMLElement>('.mermaid:not([data-rendered])')
  if (!slots.length) return

  let mermaid: MermaidAdapter
  try {
    mermaid = await loadAdapter()
  } catch {
    return
  }

  mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: options.dark ? 'dark' : 'default' })

  for (const slot of Array.from(slots)) {
    const code = slot.dataset.code ? decodeURIComponent(slot.dataset.code) : slot.textContent || ''
    slot.dataset.rendered = '1'
    try {
      const { svg } = await mermaid.render(`mmd-${++seq}`, code)
      const safe = sanitizeMermaidSvg(svg)
      if (!safe) {
        slot.classList.add('mermaid-error')
        slot.dataset.error = t('errors.chart_syntax_error_showing_source')
        continue
      }
      slot.innerHTML = safe
      slot.classList.add('mermaid-diagram')
    } catch {
      slot.classList.add('mermaid-error')
      slot.dataset.error = t('errors.chart_syntax_error_showing_source')
    }
  }
}
