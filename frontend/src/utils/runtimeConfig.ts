type PublicConfigKey =
  | 'VITE_API_BASE_URL'
  | 'VITE_SERVER_HOST'
  | 'VITE_SERVER_PORT'
  | 'VITE_API_PROTOCOL'
  | 'VITE_TURNSTILE_SITE_KEY'
  | 'VITE_TURNSTILE_SCRIPT_URL'
  | 'VITE_WS_DEBUG'

declare global {
  interface Window {
    ctfRuntimeConfig?: Partial<Record<PublicConfigKey, string>>
  }
}

export function publicConfig(key: PublicConfigKey): string {
  const runtimeValue = window.ctfRuntimeConfig?.[key]
  const value = typeof runtimeValue === 'string' ? runtimeValue : import.meta.env[key]
  return typeof value === 'string' ? value.trim() : ''
}
