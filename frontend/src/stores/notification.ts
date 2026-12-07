import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { Notification } from '../types'
import * as notificationService from '../services/notification'
import { useAuthStore } from './auth'

export const useNotificationStore = defineStore('notification', () => {
  const notifications = ref<Notification[]>([])
  const unreadCount = ref(0)
  const connected = ref(false)
  let eventSource: EventSource | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let reconnectDelay = 1000
  let refreshPromise: Promise<void> | null = null
  let refreshPending = false
  let generation = 0

  const fetchNotifications = () => {
    if (!useAuthStore().isLoggedIn) return Promise.resolve()
    refreshPending = true
    if (refreshPromise) return refreshPromise

    // Refresh again if another signal came in while these requests were running.
    refreshPromise = (async () => {
      while (refreshPending) {
        refreshPending = false
        const session = generation
        try {
          const resp = await notificationService.getNotifications()
          if (session !== generation) continue
          notifications.value = resp.data.data?.items ?? []
          unreadCount.value = resp.data.data?.unread_count ?? 0
        } catch {
          // Keep the current list. Another event or reconnect can refresh it.
        }
      }
    })().finally(() => {
      refreshPromise = null
      if (refreshPending) void fetchNotifications()
    })
    return refreshPromise
  }

  const connectSSE = () => {
    const authStore = useAuthStore()
    if (eventSource || reconnectTimer || !authStore.isLoggedIn ||
        !authStore.accessToken || document.visibilityState === 'hidden') return

    const source = new EventSource(
      `/api/v1/notifications/stream?token=${encodeURIComponent(authStore.accessToken)}`,
    )
    eventSource = source

    source.onopen = () => {
      if (source !== eventSource) return
      connected.value = true
      reconnectDelay = 1000
      void fetchNotifications()
    }

    source.onmessage = () => {
      if (source === eventSource) void fetchNotifications()
    }

    source.onerror = () => {
      if (source !== eventSource) return
      connected.value = false
      source.close()
      eventSource = null
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        reconnectDelay = Math.min(reconnectDelay * 2, 30000)
        connectSSE()
      }, reconnectDelay)
      // The HTTP client also refreshes expired access tokens when needed.
      void fetchNotifications()
    }
  }

  const disconnectSSE = () => {
    if (reconnectTimer) clearTimeout(reconnectTimer)
    reconnectTimer = null
    reconnectDelay = 1000
    const source = eventSource
    eventSource = null
    source?.close()
    connected.value = false
  }

  const markRead = async (ids: number[]) => {
    await notificationService.markRead(ids)
    await fetchNotifications()
  }

  const markAllRead = async () => {
    await notificationService.markAllRead()
    await fetchNotifications()
  }

  const reset = () => {
    generation++
    refreshPending = false
    notifications.value = []
    unreadCount.value = 0
    disconnectSSE()
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') {
        connectSSE()
      } else {
        disconnectSSE()
      }
    })
  }

  return {
    notifications, unreadCount, connected,
    connectSSE, disconnectSSE,
    fetchNotifications, markRead, markAllRead, reset,
  }
})
