// 媒体预览的「来源文件名」解析。
//
// 背景：@file-viewer 是**按扩展名**选渲染器的——core 里 registry 就是一张
// extension → renderer 的表，没有 MIME 嗅探；它用
// `normalizeFilename(filename || file.name || url)` 推断文件名，推断不出扩展名时
// 退化成 `preview.bin`，于是 Office / PDF / OFD / CAD / EPUB 等整张格式矩阵
// 一条都不命中。
//
// 而产品的媒体地址两条来源都不带文件名：
//   - 桌面模式：进程内桥返回 `blob:http://…/<uuid>`（永远没有扩展名）
//   - 远程模式：签名直链 `/media/s/<id><存储键扩展名>?…`（存储键通常带扩展名，但不可依赖）
// 所以调用方要能判断「地址里有没有可用扩展名」，并在没有时改用
// 带文件名的 File（官方推荐做法）。

/** 从 URL / 文件名里取扩展名：小写、不含点；取不到返回空串。 */
export function urlExtension(url: string): string {
  if (!url) return ''
  const path = url.split(/[?#]/)[0]
  const last = path.slice(Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\')) + 1)
  const dot = last.lastIndexOf('.')
  return dot > 0 ? last.slice(dot + 1).toLowerCase() : ''
}

/** 常见 MIME → 扩展名：仅在资产名本身没扩展名时兜底。 */
export const MIME_EXTENSION: Record<string, string> = {
  'application/pdf': 'pdf',
  'application/ofd': 'ofd',
  'application/zip': 'zip',
  'application/x-rar-compressed': 'rar',
  'application/x-7z-compressed': '7z',
  'application/gzip': 'gz',
  'application/msword': 'doc',
  'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'docx',
  'application/vnd.ms-excel': 'xls',
  'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': 'xlsx',
  'application/vnd.ms-powerpoint': 'ppt',
  'application/vnd.openxmlformats-officedocument.presentationml.presentation': 'pptx',
  'application/epub+zip': 'epub',
  'application/rtf': 'rtf',
  'message/rfc822': 'eml',
  'image/svg+xml': 'svg',
  'text/markdown': 'md',
  'text/csv': 'csv',
  'text/plain': 'txt',
  'application/json': 'json',
}

/**
 * 保证交给 viewer 的文件名带扩展名。
 *
 * 名字本身有扩展名就用名字；否则用 MIME 兜底；都拿不到时退回 id
 * （此时确实无法识别格式，让 viewer 走它自己的降级路径）。
 */
export function previewFileName(
  name: string | undefined,
  mimeType: string | undefined,
  fallback: string,
): string {
  const trimmed = String(name ?? '').trim()
  if (urlExtension(trimmed)) return trimmed
  const byMime = MIME_EXTENSION[String(mimeType ?? '').toLowerCase()]
  const base = trimmed || String(fallback ?? 'media')
  return byMime ? `${base}.${byMime}` : base
}
