import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { VideoItem, WordbankStatus } from '../types'
import * as feedService from '../services/feed'

type RawVideoItem = {
  id: number
  author_id: number
  username: string
  avatar_url?: string
  title: string
  description?: string
  play_url: string
  cover_url: string
  create_time: string
  likes_count: number
  comment_count: number
  view_count?: number
  popularity: number
  is_liked: boolean
  is_big_v?: boolean
  tags?: string[]
  width?: number
  height?: number
  duration?: number
  wordbank_status?: string
}

// Normalize flat backend video to frontend VideoItem
const normalizeVideo = (v: RawVideoItem): VideoItem => ({
  video_id: v.id,
  author_id: v.author_id,
  username: v.username,
  title: v.title,
  description: v.description,
  play_url: v.play_url,
  cover_url: v.cover_url,
  create_time: new Date(v.create_time).getTime() / 1000,
  likes_count: v.likes_count,
  comment_count: v.comment_count,
  view_count: v.view_count,
  popularity: v.popularity,
  is_liked: v.is_liked,
  author: {
    id: v.author_id,
    username: v.username,
    avatar_url: v.avatar_url ?? '',
    follower_count: 0,
    is_big_v: v.is_big_v ?? false,
  },
  tags: v.tags,
  width: v.width,
  height: v.height,
  duration: v.duration,
  wordbank_status: v.wordbank_status as WordbankStatus | undefined,
})

const normalizeVideos = (items: RawVideoItem[]): VideoItem[] =>
  (items ?? []).filter(Boolean).map(normalizeVideo)

export type FeedTab = 'latest' | 'following'

const newPage = () => ({
  items: [] as VideoItem[],
  cursor: null as string | null,
  loading: false,
  loaded: false,
  refreshedAt: 0,
  hasMore: true,
  error: false,
})

export const useFeedStore = defineStore('feed', () => {
  const pages = ref({ latest: newPage(), following: newPage() })

  const loadPage = async (tab: FeedTab, reset = false) => {
    const page = pages.value[tab]
    if (page.loading || (!reset && !page.hasMore)) return
    page.loading = true
    page.error = false
    try {
      const fetchPage = tab === 'latest' ? feedService.getLatest : feedService.getFollowing
      const { data } = (await fetchPage(reset ? undefined : page.cursor ?? undefined, 10)).data
      if (!data) throw new Error('Missing feed page')
      const items = normalizeVideos(data.items as unknown as RawVideoItem[])
      const previous = reset ? [] : page.items
      const seen = new Set(previous.map(item => item.video_id))
      page.items = [...previous, ...items.filter(item => {
        if (seen.has(item.video_id)) return false
        seen.add(item.video_id)
        return true
      })]
      page.cursor = data.next_cursor
      page.hasMore = Boolean(data.has_more && data.next_cursor)
      page.loaded = true
      if (!page.refreshedAt || reset) page.refreshedAt = Date.now()
    } catch {
      page.error = true
    } finally {
      page.loading = false
    }
  }

  const resetFollowing = () => {
    pages.value.following = newPage()
  }

  return { pages, loadPage, resetFollowing }
})
