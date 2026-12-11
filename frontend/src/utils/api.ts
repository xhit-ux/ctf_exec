import { publicConfig } from './runtimeConfig'

const rawApiBaseUrl = publicConfig('VITE_API_BASE_URL')
const rawServerHost = publicConfig('VITE_SERVER_HOST')
const rawServerPort = publicConfig('VITE_SERVER_PORT')
const rawApiProtocol = publicConfig('VITE_API_PROTOCOL') || 'http'

function resolveApiBaseUrl(): string {
  if (rawApiBaseUrl) {
    return rawApiBaseUrl.replace(/\/+$/, '')
  }

  if (!rawServerHost && !rawServerPort) {
    return ''
  }

  if (/^https?:\/\//i.test(rawServerHost)) {
    return rawServerHost.replace(/\/+$/, '')
  }

  const host = rawServerHost || 'localhost'
  const protocol = /^https?$/i.test(rawApiProtocol) ? rawApiProtocol : 'http'
  const portSegment = rawServerPort ? `:${rawServerPort}` : ''

  return `${protocol}://${host}${portSegment}`.replace(/\/+$/, '')
}

export const API_BASE_URL = resolveApiBaseUrl()

export function apiUrl(path: string): string {
  if (/^https?:\/\//i.test(path)) return path

  const normalizedPath = path.startsWith('/') ? path : `/${path}`
  return API_BASE_URL ? `${API_BASE_URL}${normalizedPath}` : normalizedPath
}

export function staticUrl(path?: string): string {
  if (!path) return ''
  if (/^https?:\/\//i.test(path) || /^data:/i.test(path) || /^blob:/i.test(path)) return path

  const normalizedPath = path
    .replace(/\\/g, '/')
    .replace(/^\.\//, '')
    .replace(/^\.\.\//, '')
    .replace(/^\/+/, '')

  return apiUrl(`/${normalizedPath}`)
}
