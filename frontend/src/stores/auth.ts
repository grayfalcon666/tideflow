import { isAxiosError } from 'axios'
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import type { Router } from 'vue-router'
import type { RefreshResult } from '../services/api'
import type { UserInfo } from '../types'
import * as authService from '../services/auth'
import * as userService from '../services/user'
import * as videoService from '../services/video'
import { useFeedStore } from './feed'
import { useInteractionStore } from './interaction'
import { useNotificationStore } from './notification'
import { useMessageStore } from './message'
import { useSettingsStore } from './settings'

export const useAuthStore = defineStore('auth', () => {
  const accountId = ref<number | null>(null)
  const username = ref<string>('')
  const avatarUrl = ref<string>('')
  const accessToken = ref<string>('')
  const isLoggedIn = ref(false)
  const followerCount = ref(0)
  const initialized = ref(false)
  const sessionVersion = ref(0)
  let pendingRefresh: { version: number; promise: Promise<RefreshResult> } | undefined

  const isBigV = computed(() => followerCount.value >= 10000)

  const syncInteractionData = async () => {
    const userID = accountId.value
    if (!userID) return
    const [liked, following] = await Promise.allSettled([
      videoService.getMyLiked(undefined, 50),
      userService.getFollowing(userID, undefined, 50),
    ])
    if (accountId.value !== userID) return
    const interaction = useInteractionStore()
    const videoIDs = liked.status === 'fulfilled'
      ? (liked.value.data.data?.items ?? []).flatMap(video => video?.id ? [video.id] : [])
      : []
    const userIDs = following.status === 'fulfilled'
      ? (following.value.data.data?.items ?? []).filter(Boolean).map(user => user.id)
      : []
    interaction.syncAll(videoIDs, userIDs)
  }

  const login = async (username: string, password: string) => {
    const resp = await authService.login({ username, password })
    const data = resp.data.data
    if (!data) return
    sessionVersion.value++
    accessToken.value = data.access_token
    localStorage.setItem('tideflow_refresh_token', data.refresh_token)
    await fetchMe()
    await syncInteractionData()
  }

  const register = async (username: string, password: string) => {
    const resp = await authService.register({ username, password })
    const data = resp.data.data
    if (!data) return
    sessionVersion.value++
    accessToken.value = data.access_token
    localStorage.setItem('tideflow_refresh_token', data.refresh_token)
    await fetchMe()
    await syncInteractionData()
  }

  const logout = (router?: Router) => {
    sessionVersion.value++
    accountId.value = null
    username.value = ''
    avatarUrl.value = ''
    accessToken.value = ''
    isLoggedIn.value = false
    followerCount.value = 0
    initialized.value = false
    localStorage.removeItem('tideflow_refresh_token')
    localStorage.removeItem('tideflow-settings')
    localStorage.removeItem('tideflow-interaction')

    // 清空其他 store
    useInteractionStore().reset()
    useFeedStore().resetFollowing()
    useNotificationStore().reset()
    useMessageStore().reset()
    useSettingsStore().reset()

    if (router) router.push('/account')
  }

  const fetchMe = async () => {
    const version = sessionVersion.value
    try {
      const resp = await userService.getMe()
      const u: UserInfo | null = resp.data.data ?? null
      if (!u || version !== sessionVersion.value) return
      accountId.value = u.id
      username.value = u.username
      avatarUrl.value = u.avatar_url
      followerCount.value = u.follower_count
      isLoggedIn.value = true
    } catch {
    }
  }

  const refreshAccessToken = (): Promise<RefreshResult> => {
    const version = sessionVersion.value
    if (pendingRefresh?.version === version) return pendingRefresh.promise

    const token = localStorage.getItem('tideflow_refresh_token')
    if (!token) return Promise.resolve('expired')

    const promise = (async (): Promise<RefreshResult> => {
      try {
        const { data } = (await authService.refreshToken(token)).data
        if (sessionVersion.value !== version) return 'unavailable'
        if (!data?.access_token) return 'unavailable'
        if (data.refresh_token) localStorage.setItem('tideflow_refresh_token', data.refresh_token)
        accessToken.value = data.access_token
        return 'refreshed'
      } catch (error) {
        if (sessionVersion.value === version && isAxiosError(error) && error.response?.status === 401) {
          if (localStorage.getItem('tideflow_refresh_token') === token) {
            localStorage.removeItem('tideflow_refresh_token')
          }
          return 'expired'
        }
        return 'unavailable'
      } finally {
        if (pendingRefresh?.version === version) pendingRefresh = undefined
      }
    })()

    pendingRefresh = { version, promise }
    return promise
  }

  const initFromStorage = async () => {
    const rt = localStorage.getItem('tideflow_refresh_token')
    if (rt) {
      const result = await refreshAccessToken()
      if (result === 'refreshed') {
        await fetchMe()
      }
    }
    initialized.value = true
  }

  return {
    accountId, username, avatarUrl, accessToken,
    isLoggedIn, isBigV, followerCount, initialized, sessionVersion,
    login, register, logout, fetchMe, initFromStorage, refreshAccessToken,
  }
})
