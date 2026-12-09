import { api } from './index'

export interface ProjectFileEntry {
  name: string
  path: string
  type: 'file' | 'dir'
  size?: number
}

export interface ProjectListing {
  root: string
  path: string
  entries: ProjectFileEntry[]
  truncated: boolean
  shadow?: boolean
}

export interface ProjectFileContent {
  path: string
  binary: boolean
  size: number
  content?: string
  total_lines?: number
  offset?: number
  truncated?: boolean
  shadow?: boolean
}

function normalizeEntry(raw: unknown): ProjectFileEntry | null {
  const e = (raw ?? {}) as Partial<ProjectFileEntry>
  if (typeof e.path !== 'string' || e.path === '') return null
  return {
    name: typeof e.name === 'string' ? e.name : e.path.split('/').pop() || e.path,
    path: e.path,
    type: e.type === 'dir' ? 'dir' : 'file',
    size: typeof e.size === 'number' ? e.size : 0,
  }
}

function encodePath(path: string): string {
  return encodeURIComponent(path)
}

export async function listProjectFiles(
  projectId: string,
  path = '',
  options: { hidden?: boolean; shadow?: boolean } = {},
): Promise<ProjectListing> {
  const params = new URLSearchParams()
  if (path) params.set('path', path)
  if (options.hidden) params.set('hidden', '1')
  if (options.shadow) params.set('shadow', '1')
  const qs = params.toString()
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/files${qs ? `?${qs}` : ''}`,
  )
  const payload = data?.data ?? {}
  const list: unknown[] = Array.isArray(payload.entries) ? payload.entries : []
  return {
    root: typeof payload.root === 'string' ? payload.root : '',
    path: typeof payload.path === 'string' ? payload.path : path,
    entries: list.map(normalizeEntry).filter((e): e is ProjectFileEntry => e !== null),
    truncated: !!payload.truncated,
    shadow: !!payload.shadow,
  }
}

export async function searchProjectFiles(
  projectId: string,
  query: string,
  limit = 0,
  signal?: AbortSignal,
): Promise<{ files: ProjectFileEntry[]; truncated: boolean }> {
  const params = new URLSearchParams({ q: query })
  if (limit > 0) params.set('limit', String(limit))
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/files/search?${params.toString()}`,
    signal ? { signal } : undefined,
  )
  const payload = data?.data ?? {}
  const list: unknown[] = Array.isArray(payload.files) ? payload.files : []
  return {
    files: list.map(normalizeEntry).filter((e): e is ProjectFileEntry => e !== null),
    truncated: !!payload.truncated,
  }
}

export async function readProjectFile(
  projectId: string,
  path: string,
  offset = 0,
  limit = 0,
  options: { shadow?: boolean } = {},
): Promise<ProjectFileContent> {
  const params = new URLSearchParams()
  params.set('path', path)
  if (offset > 0) params.set('offset', String(offset))
  if (limit > 0) params.set('limit', String(limit))
  if (options.shadow) params.set('shadow', '1')
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/file?${params.toString()}`,
  )
  const payload = data?.data ?? {}
  return {
    path: typeof payload.path === 'string' ? payload.path : path,
    binary: !!payload.binary,
    size: typeof payload.size === 'number' ? payload.size : 0,
    content: typeof payload.content === 'string' ? payload.content : undefined,
    total_lines: typeof payload.total_lines === 'number' ? payload.total_lines : undefined,
    offset: typeof payload.offset === 'number' ? payload.offset : undefined,
    truncated: !!payload.truncated,
    shadow: !!payload.shadow,
  }
}

export async function projectFileObjectURL(projectId: string, path: string): Promise<string> {
  const res = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/file/raw?path=${encodePath(path)}`,
    { responseType: 'blob' },
  )
  return URL.createObjectURL(res.data as Blob)
}

const IMAGE_EXTS = new Set([
  'png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'ico', 'avif', 'svg',
])

export function fileExt(path: string): string {
  const base = path.split('/').pop() ?? path
  const dot = base.lastIndexOf('.')
  return dot > 0 ? base.slice(dot + 1).toLowerCase() : ''
}

export function isImagePath(path: string): boolean {
  return IMAGE_EXTS.has(fileExt(path))
}

export function isPdfPath(path: string): boolean {
  return fileExt(path) === 'pdf'
}

export interface ProjectContentHit {
  path: string
  line: number
  text: string
}

export async function searchProjectContent(
  projectId: string,
  query: string,
  limit = 50,
  signal?: AbortSignal,
): Promise<{ files: ProjectContentHit[]; truncated: boolean; unsupported: boolean }> {
  const params = new URLSearchParams({ q: query, limit: String(limit) })
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/files/search-content?${params.toString()}`,
    signal ? { signal } : undefined,
  )
  const payload = data?.data ?? {}
  const list: unknown[] = Array.isArray(payload.files) ? payload.files : []
  return {
    files: list.map((raw) => {
      const h = (raw ?? {}) as Partial<ProjectContentHit>
      return {
        path: typeof h.path === 'string' ? h.path : '',
        line: typeof h.line === 'number' ? h.line : 0,
        text: typeof h.text === 'string' ? h.text : '',
      }
    }).filter(h => h.path !== ''),
    truncated: !!payload.truncated,
    unsupported: !!payload.unsupported,
  }
}
