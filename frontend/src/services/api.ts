import axios from 'axios'
import type { AxiosError, AxiosInstance, InternalAxiosRequestConfig } from 'axios'
import { Notify } from 'quasar'
import type { Router } from 'vue-router'

const API_BASE = '/api/v1'

const api: AxiosInstance = axios.create({
  baseURL: API_BASE,
  timeout: 30000,
})

export type RefreshResult = 'refreshed' | 'expired' | 'unavailable'
type AuthSession = {
  accessToken: string
  sessionVersion: number
  refreshAccessToken: () => Promise<RefreshResult>
  logout: (router?: Router) => void
}
type AuthRequest = InternalAxiosRequestConfig & {
  authRetried?: boolean
  authSessionVersion?: number
}
const authEntryPaths = new Set(['/auth/login', '/auth/register', '/auth/refresh', '/auth/oauth2/token'])

let _router: Router | null = null
let _getAuthStore: (() => AuthSession) | null = null

export function initApi(router: Router, getAuthStore: () => AuthSession) {
  _router = router
  _getAuthStore = getAuthStore
}

api.interceptors.request.use((config: AuthRequest) => {
  if (authEntryPaths.has(config.url ?? '')) return config
  const store = _getAuthStore?.()
  if (config.authSessionVersion !== undefined && config.authSessionVersion !== store?.sessionVersion) {
    throw new axios.CanceledError('Session changed')
  }
  if (store?.accessToken) {
    config.authSessionVersion ??= store.sessionVersion
    config.headers.Authorization = `Bearer ${store.accessToken}`
  }
  return config
})

// Response interceptor: handle errors
api.interceptors.response.use(
  (res) => {
    const data = res.data
    if (data.code !== undefined && data.code !== 0) {
      return Promise.reject(new Error(data.message || `API error ${data.code}`))
    }
    return res
  },
  async (error: AxiosError) => {
    const status = error.response?.status
    const data = error.response?.data as any

    const config: AuthRequest | undefined = error.config

    if (axios.isCancel(error)) return Promise.reject(error)
    if (status === 401) {
      if (!config || authEntryPaths.has(config.url ?? '')) return Promise.reject(error)
      const store = _getAuthStore?.()
      if (!store?.accessToken || config.authSessionVersion !== store.sessionVersion) {
        return Promise.reject(error)
      }

      const sentWithCurrentToken = config.headers.Authorization === `Bearer ${store.accessToken}`
      if (config.authRetried) {
        if (sentWithCurrentToken) store.logout(_router ?? undefined)
        return Promise.reject(error)
      }

      config.authRetried = true
      // Another request may already have refreshed the token while this 401 was in flight.
      const result = sentWithCurrentToken ? await store.refreshAccessToken() : 'refreshed'
      if (config.authSessionVersion !== store.sessionVersion) return Promise.reject(error)
      if (result === 'refreshed' && !config.signal?.aborted) return api(config)
      if (result === 'expired') store.logout(_router ?? undefined)
    } else if (status === 429) {
      Notify.create({ message: '操作太频繁，请稍后再试', type: 'warning', icon: 'warning' })
    } else if (status && status >= 500) {
      Notify.create({ message: '服务器繁忙，请稍后重试', type: 'negative', icon: 'error' })
    } else if (data?.message) {
      Notify.create({ message: data.message, type: 'negative', icon: 'error' })
    }
    return Promise.reject(error)
  }
)

export default api

// ============ Service modules ============
export * as authService from './auth'
export * as userService from './user'
export * as videoService from './video'
export * as feedService from './feed'
export * as commentService from './comment'
export * as notificationService from './notification'
export * as messageService from './message'
export * as tagService from './tag'
export * as noteService from './note'
export * as learnService from './learn'
export * as historyService from './history'
export * as searchService from './search'
