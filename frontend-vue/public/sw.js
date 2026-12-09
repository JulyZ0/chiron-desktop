const CACHE_NAME = 'chiron-v1'
const MAX_CACHE_AGE = 7 * 24 * 60 * 60 * 1000

const NETWORK_ONLY_PATHS = ['/v1/', '/events', '/ws', '/media/s/', '/submit', '/cancel']

const STATIC_EXTENSIONS = ['.js', '.css', '.html', '.svg', '.png', '.jpg', '.jpeg', '.gif', '.ico', '.woff', '.woff2', '.ttf', '.eot']

self.addEventListener('install', (event) => {
  self.skipWaiting()
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k)))
    ).then(() => {
      return self.clients.claim()
    })
  )
})

self.addEventListener('fetch', (event) => {
  const { request } = event
  if (request.method !== 'GET') return
  
  const url = new URL(request.url)
  
  if (url.origin !== self.location.origin) return
  
  if (NETWORK_ONLY_PATHS.some(path => url.pathname.startsWith(path))) {
    event.respondWith(fetch(request))
    return
  }
  
  if (request.mode === 'navigate') {
    event.respondWith(
      fetch(request).catch(() => caches.match(new URL('index.html', self.registration.scope).href))
    )
    return
  }
  
  const isStatic = STATIC_EXTENSIONS.some(ext => url.pathname.endsWith(ext))
  if (isStatic) {
    event.respondWith(fetchAndApply(request, 'cacheFirst'))
    return
  }
  
  event.respondWith(fetchAndApply(request, 'networkFirst'))
})

async function fetchAndApply(request, strategy) {
  const cache = await caches.open(CACHE_NAME)
  
  switch (strategy) {
    case 'cacheFirst':
      return cacheFirst(request, cache)
    case 'networkFirst':
      return networkFirst(request, cache)
    case 'staleWhileRevalidate':
      return staleWhileRevalidate(request, cache)
    default:
      return fetch(request)
  }
}

async function cacheFirst(request, cache) {
  const cached = await cache.match(request)
  
  if (cached) {
    fetch(request).then((response) => {
      if (response && response.ok) {
        cache.put(request, response.clone())
      }
    }).catch(() => {})
    return cached
  }
  
  try {
    const response = await fetch(request)
    if (response && response.ok) {
      cache.put(request, response.clone())
    }
    return response
  } catch {
    return new Response('', { status: 404, statusText: 'Not Found' })
  }
}

async function networkFirst(request, cache) {
  try {
    const response = await fetch(request)
    if (response && response.ok) {
      cache.put(request, response.clone())
    }
    return response
  } catch {
    const cached = await cache.match(request)
    if (cached) return cached
    return new Response('', { status: 503, statusText: 'Service Unavailable' })
  }
}

async function staleWhileRevalidate(request, cache) {
  const cached = await cache.match(request)
  
  const fetchPromise = fetch(request).then((response) => {
    if (response && response.ok) {
      cache.put(request, response.clone())
    }
    return response
  }).catch(() => {
    return cached
  })
  
  return cached || fetchPromise
}
