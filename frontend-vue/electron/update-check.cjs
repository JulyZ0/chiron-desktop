function parseLatestYml(text) {
  const lines = String(text || '').split(/\r?\n/)
  let version = ''
  let path = ''
  const files = []
  let current = null
  for (const raw of lines) {
    const line = raw.trimEnd()
    const top = line.match(/^([A-Za-z0-9_]+):\s*(.*)$/)
    if (top) {
      const key = top[1]
      const value = top[2].trim().replace(/^['"]|['"]$/g, '')
      if (key === 'version') version = value
      if (key === 'path') path = value
      if (key === 'files') current = null
      continue
    }
    const item = line.match(/^\s*-\s*url:\s*(.*)$/)
    if (item) {
      current = { url: item[1].trim().replace(/^['"]|['"]$/g, '') }
      files.push(current)
      continue
    }
    const field = line.match(/^\s+(sha512|size):\s*(.*)$/)
    if (field && current) {
      current[field[1]] = field[2].trim().replace(/^['"]|['"]$/g, '')
    }
  }
  const installers = files.filter(f => f.url && /\.(exe|msi)$/i.test(f.url))
  const chosen = installers.find(f => /x64/i.test(f.url)) || installers[0] || null
  if (!chosen && path) {
    return { version, file: { url: path, sha512: '' } }
  }
  return { version, file: chosen }
}

function parseSemver(input) {
  const text = String(input || '').trim().replace(/^v/i, '')
  const m = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$/.exec(text)
  if (!m) {
    const loose = /^(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$/.exec(text)
    if (!loose) return { ok: false, raw: text }
    return {
      ok: true,
      raw: text,
      major: Number(loose[1] || 0),
      minor: Number(loose[2] || 0),
      patch: Number(loose[3] || 0),
      prerelease: loose[4] ? loose[4].split('.') : [],
      build: loose[5] || '',
    }
  }
  return {
    ok: true,
    raw: text,
    major: Number(m[1]),
    minor: Number(m[2]),
    patch: Number(m[3]),
    prerelease: m[4] ? m[4].split('.') : [],
    build: m[5] || '',
  }
}

function comparePrereleaseIdentifier(a, b) {
  const aNum = /^\d+$/.test(a)
  const bNum = /^\d+$/.test(b)
  if (aNum && bNum) {
    const d = Number(a) - Number(b)
    return d === 0 ? 0 : d > 0 ? 1 : -1
  }
  if (aNum) return -1
  if (bNum) return 1
  if (a === b) return 0
  return a > b ? 1 : -1
}

function compareVersions(a, b) {
  const x = parseSemver(a)
  const y = parseSemver(b)
  if (!x.ok || !y.ok) {
    return 0
  }
  for (const key of ['major', 'minor', 'patch']) {
    const d = x[key] - y[key]
    if (d !== 0) return d > 0 ? 1 : -1
  }
  const xp = x.prerelease
  const yp = y.prerelease
  if (!xp.length && !yp.length) return 0
  if (!xp.length) return 1
  if (!yp.length) return -1
  const len = Math.max(xp.length, yp.length)
  for (let i = 0; i < len; i += 1) {
    if (i >= xp.length) return -1
    if (i >= yp.length) return 1
    const d = comparePrereleaseIdentifier(xp[i], yp[i])
    if (d !== 0) return d
  }
  return 0
}

function isPrereleaseVersion(input) {
  const parsed = parseSemver(input)
  return parsed.ok && parsed.prerelease.length > 0
}
function pickLatestRelease(releases, options = {}) {
  const list = Array.isArray(releases) ? releases : []
  const channel = options.channel ? String(options.channel).toLowerCase() : ''
  const allowPrerelease = channel === '' || channel === 'prerelease' || options.allowPrerelease === true
  const normalizeTag = t => {
    const parsed = parseSemver(t)
    return parsed.ok ? parsed.raw.toLowerCase() : String(t || '').trim().toLowerCase()
  }
  const withdrawn = new Set(
    (Array.isArray(options.withdrawn) ? options.withdrawn : []).map(normalizeTag),
  )
  const pinned = String(options.pin || '').trim()
  const current = String(options.current || '').trim()

  const candidates = list
    .filter(r => r && r.draft !== true && typeof r.tag_name === 'string' && r.tag_name.trim())
    .map(r => ({
      tag: r.tag_name.trim(),
      htmlUrl: typeof r.html_url === 'string' ? r.html_url : '',
      prerelease: r.prerelease === true,
      hasManifest:
        Array.isArray(r.assets) &&
        r.assets.some(a => a && typeof a.name === 'string' && a.name.toLowerCase() === 'latest.yml'),
    }))
    .filter(r => r.hasManifest)
    .filter(r => !withdrawn.has(normalizeTag(r.tag)))
    .filter(r => allowPrerelease || !isPrereleaseVersion(r.tag))

  if (!candidates.length) return null

  if (pinned) {
    const exact = candidates.find(c => c.tag.toLowerCase() === pinned.toLowerCase())
    return exact || null
  }

  const best = candidates.reduce((acc, cur) => (!acc || compareVersions(cur.tag, acc.tag) > 0 ? cur : acc), null)

  if (current && compareVersions(best.tag, current) <= 0) return null
  return best
}
function manifestUrlForTag(repo, tag) {
  return `https://github.com/${repo}/releases/download/${encodeURIComponent(tag)}/latest.yml`
}

function installerUrlForTag(repo, tag, file) {
  const dir = tag
    ? `releases/download/${encodeURIComponent(tag)}`
    : 'releases/latest/download'
  return `https://github.com/${repo}/${dir}/${encodeURIComponent(file)}`
}

module.exports = {
  parseSemver,
  isPrereleaseVersion,
  comparePrereleaseIdentifier,
  parseLatestYml,
  compareVersions,
  pickLatestRelease,
  manifestUrlForTag,
  installerUrlForTag,
}
