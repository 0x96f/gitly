import http from 'node:http'
import https from 'node:https'
import { createReadStream } from 'node:fs'
import { realpath, stat } from 'node:fs/promises'
import path from 'node:path'
import { Readable } from 'node:stream'
import { fileURLToPath } from 'node:url'
import serverModule from './dist/server/server.js'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const CLIENT_DIR = path.resolve(__dirname, 'dist/client')

const PORT = Number.parseInt(process.env.PORT || '3000', 10)
const HOST = process.env.HOST || '127.0.0.1'
const API_URL = new URL(process.env.GITLY_API_URL || 'http://127.0.0.1:8080')

const fetchHandler =
  typeof serverModule?.fetch === 'function'
    ? serverModule.fetch.bind(serverModule)
    : typeof serverModule?.default?.fetch === 'function'
      ? serverModule.default.fetch.bind(serverModule.default)
      : null

if (!fetchHandler) {
  throw new Error('dist/server/server.js does not export a valid fetch handler')
}

const MIME_TYPES = {
  '.css': 'text/css; charset=utf-8',
  '.gif': 'image/gif',
  '.html': 'text/html; charset=utf-8',
  '.ico': 'image/x-icon',
  '.jpeg': 'image/jpeg',
  '.jpg': 'image/jpeg',
  '.js': 'text/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.map': 'application/json; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.otf': 'font/otf',
  '.png': 'image/png',
  '.svg': 'image/svg+xml; charset=utf-8',
  '.ttf': 'font/ttf',
  '.txt': 'text/plain; charset=utf-8',
  '.wasm': 'application/wasm',
  '.webmanifest': 'application/manifest+json; charset=utf-8',
  '.webp': 'image/webp',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.xml': 'application/xml; charset=utf-8',
}

const GIT_HTTP_PATH_RE =
  /^\/[^/]+\/[^/]+(?:\.git(?:\/.*)?|\/(?:info\/refs|git-upload-pack|git-receive-pack))$/

function shouldProxy(pathname) {
  return pathname === '/api' || pathname.startsWith('/api/') || GIT_HTTP_PATH_RE.test(pathname)
}

function getRequestProto(req) {
  const forwarded = req.headers['x-forwarded-proto']
  if (typeof forwarded === 'string' && forwarded.trim()) {
    return forwarded.split(',')[0].trim()
  }
  return req.socket.encrypted ? 'https' : 'http'
}

function proxyRequest(req, res) {
  const upstreamTransport = API_URL.protocol === 'https:' ? https : http
  const basePath = API_URL.pathname === '/' ? '' : API_URL.pathname.replace(/\/+$/, '')
  const targetPath = `${basePath}${req.url || '/'}`

  const headers = { ...req.headers }
  const remoteAddr = req.socket.remoteAddress
  if (remoteAddr) {
    headers['x-forwarded-for'] = headers['x-forwarded-for']
      ? `${headers['x-forwarded-for']}, ${remoteAddr}`
      : remoteAddr
  }
  headers['x-forwarded-proto'] = getRequestProto(req)
  if (req.headers.host && !headers['x-forwarded-host']) {
    headers['x-forwarded-host'] = req.headers.host
  }
  if (API_URL.protocol === 'https:') {
    headers.host = API_URL.host
  }

  const proxyReq = upstreamTransport.request(
    {
      protocol: API_URL.protocol,
      hostname: API_URL.hostname,
      port: API_URL.port || (API_URL.protocol === 'https:' ? 443 : 80),
      method: req.method,
      path: targetPath,
      headers,
    },
    (proxyRes) => {
      res.writeHead(proxyRes.statusCode || 502, proxyRes.statusMessage, proxyRes.headers)
      if (req.method === 'HEAD') {
        proxyRes.resume()
        res.end()
        return
      }
      proxyRes.pipe(res)
      proxyRes.on('error', () => {
        if (!res.writableEnded) {
          res.destroy()
        }
      })
    },
  )

  proxyReq.on('error', (err) => {
    if (!res.headersSent) {
      res.writeHead(502, { 'content-type': 'text/plain; charset=utf-8' })
      res.end('Bad Gateway')
    } else if (!res.writableEnded) {
      res.destroy()
    }
    console.error(`[proxy] ${req.method} ${req.url} -> ${API_URL.origin} failed:`, err.message)
  })

  res.on('close', () => {
    if (!res.writableEnded) {
      proxyReq.destroy()
    }
  })

  req.pipe(proxyReq)
}

function isSafeReturnUrl(value) {
  if (typeof value !== 'string') return false
  const trimmed = value.trim()
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return false
  }
  if (trimmed.includes('\\') || /[\u0000-\u001f\u007f]/.test(trimmed)) {
    return false
  }
  return true
}

function setSecurityHeaders(res) {
  res.setHeader('x-content-type-options', 'nosniff')
  res.setHeader('x-frame-options', 'DENY')
  res.setHeader('referrer-policy', 'same-origin')
}

async function tryServeStatic(req, res, pathname) {
  if (req.method !== 'GET' && req.method !== 'HEAD') {
    return false
  }

  let decodedPath
  try {
    decodedPath = decodeURIComponent(pathname)
  } catch {
    res.writeHead(400, { 'content-type': 'text/plain; charset=utf-8' })
    res.end('Bad Request')
    return true
  }

  if (decodedPath.includes('\0') || decodedPath.includes('\\')) {
    res.writeHead(400, { 'content-type': 'text/plain; charset=utf-8' })
    res.end('Bad Request')
    return true
  }

  if (decodedPath === '/') {
    return false
  }

  const relativePath = decodedPath.replace(/^\/+/, '')
  const filePath = path.resolve(CLIENT_DIR, relativePath)
  if (filePath !== CLIENT_DIR && !filePath.startsWith(CLIENT_DIR + path.sep)) {
    res.writeHead(400, { 'content-type': 'text/plain; charset=utf-8' })
    res.end('Bad Request')
    return true
  }

  let info
  try {
    info = await stat(filePath)
  } catch {
    return false
  }

  if (!info.isFile()) {
    return false
  }

  // Ensure symlinks inside CLIENT_DIR cannot escape CLIENT_DIR.
  try {
    const [realClientDir, realFilePath] = await Promise.all([
      realpath(CLIENT_DIR),
      realpath(filePath),
    ])
    if (!realFilePath.startsWith(realClientDir + path.sep)) {
      res.writeHead(403, { 'content-type': 'text/plain; charset=utf-8' })
      res.end('Forbidden')
      return true
    }
  } catch {
    return false
  }

  const ext = path.extname(filePath).toLowerCase()
  const contentType = MIME_TYPES[ext] || 'application/octet-stream'
  const etag = `W/"${info.size.toString(16)}-${Math.trunc(info.mtimeMs).toString(16)}"`
  const cacheControl = pathname.startsWith('/assets/')
    ? 'public, max-age=31536000, immutable'
    : 'public, max-age=3600'

  setSecurityHeaders(res)

  if (req.headers['if-none-match'] === etag) {
    res.writeHead(304, {
      etag,
      'cache-control': cacheControl,
    })
    res.end()
    return true
  }

  res.writeHead(200, {
    'content-type': contentType,
    'content-length': info.size,
    'cache-control': cacheControl,
    etag,
  })

  if (req.method === 'HEAD') {
    res.end()
    return true
  }

  const stream = createReadStream(filePath)
  stream.on('error', () => {
    if (!res.headersSent) {
      res.writeHead(500, { 'content-type': 'text/plain; charset=utf-8' })
      res.end('Internal Server Error')
    } else if (!res.writableEnded) {
      res.destroy()
    }
  })
  res.on('close', () => {
    if (!res.writableEnded) {
      stream.destroy()
    }
  })
  stream.pipe(res)
  return true
}

function toWebRequest(req, abortController) {
  const proto = getRequestProto(req)
  const host = req.headers.host || `127.0.0.1:${PORT}`
  const url = `${proto}://${host}${req.url || '/'}`

  const headers = new Headers()
  for (const [key, value] of Object.entries(req.headers)) {
    if (value === undefined || key.startsWith(':')) continue
    if (Array.isArray(value)) {
      for (const item of value) {
        headers.append(key, item)
      }
    } else {
      headers.set(key, value)
    }
  }

  const method = req.method || 'GET'
  const init = {
    method,
    headers,
    signal: abortController.signal,
  }

  if (method !== 'GET' && method !== 'HEAD') {
    init.body = Readable.toWeb(req)
    init.duplex = 'half'
  }

  return new Request(url, init)
}

async function handleSSR(req, res) {
  const abortController = new AbortController()
  res.on('close', () => {
    if (!res.writableEnded) {
      abortController.abort()
    }
  })

  const webRequest = toWebRequest(req, abortController)
  const response = await fetchHandler(webRequest)

  const setCookies =
    typeof response.headers.getSetCookie === 'function' ? response.headers.getSetCookie() : []

  for (const [key, value] of response.headers.entries()) {
    if (key.toLowerCase() === 'set-cookie') continue
    res.setHeader(key, value)
  }
  if (setCookies.length > 0) {
    res.setHeader('set-cookie', setCookies)
  }

  setSecurityHeaders(res)
  res.writeHead(response.status, response.statusText)

  if (req.method === 'HEAD' || !response.body) {
    if (response.body) {
      await response.body.cancel().catch(() => {})
    }
    res.end()
    return
  }

  const nodeStream = Readable.fromWeb(response.body)
  nodeStream.on('error', () => {
    if (!res.writableEnded) {
      res.destroy()
    }
  })
  res.on('close', () => {
    if (!res.writableEnded) {
      nodeStream.destroy()
    }
  })
  nodeStream.pipe(res)
}

const server = http.createServer(async (req, res) => {
  try {
    const rawUrl = req.url || '/'
    const queryIdx = rawUrl.indexOf('?')
    const pathname = queryIdx === -1 ? rawUrl : rawUrl.slice(0, queryIdx)

    // Defense-in-depth against open redirects on /login?return_url=...
    if (pathname === '/login' && queryIdx !== -1 && (req.method === 'GET' || req.method === 'HEAD')) {
      const params = new URLSearchParams(rawUrl.slice(queryIdx + 1))
      const returnUrl = params.get('return_url')
      if (returnUrl !== null && !isSafeReturnUrl(returnUrl)) {
        setSecurityHeaders(res)
        res.writeHead(302, { location: '/login' })
        res.end()
        return
      }
    }

    if (shouldProxy(pathname)) {
      proxyRequest(req, res)
      return
    }

    if (await tryServeStatic(req, res, pathname)) {
      return
    }

    await handleSSR(req, res)
  } catch (err) {
    if (err?.name === 'AbortError') {
      return
    }
    console.error(`[server] ${req.method} ${req.url} error:`, err)
    if (!res.headersSent) {
      res.writeHead(500, { 'content-type': 'text/plain; charset=utf-8' })
      res.end('Internal Server Error')
    } else if (!res.writableEnded) {
      res.destroy()
    }
  }
})

server.listen(PORT, HOST, () => {
  console.log(`Gitly web listening on http://${HOST}:${PORT} (API -> ${API_URL.origin})`)
})

function shutdown(signal) {
  console.log(`Received ${signal}, shutting down...`)
  server.close(() => {
    process.exit(0)
  })
  setTimeout(() => {
    process.exit(1)
  }, 10_000).unref()
}

process.on('SIGINT', () => shutdown('SIGINT'))
process.on('SIGTERM', () => shutdown('SIGTERM'))
