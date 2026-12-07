<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch, nextTick } from 'vue'
import { useRouter } from 'vue-router'
import FeedTabBar from '../components/feed/FeedTabBar.vue'
import FeedSwiper from '../components/feed/FeedSwiper.vue'
import FeedSlideContent from '../components/feed/FeedSlideContent.vue'
import ShareMenu from '../components/video/ShareMenu.vue'
import BottomNav from '../components/layout/BottomNav.vue'
import { useVideoControls } from '../composables/useVideoControls'
import { useFeedStore, type FeedTab } from '../stores/feed'
import { useAuthStore } from '../stores/auth'
import { useSettingsStore } from '../stores/settings'
import * as noteService from '../services/note'
import * as videoService from '../services/video'
import * as historyApi from '../services/history'
import type { VideoItem, RawNote } from '../types'

const router = useRouter()
const authStore = useAuthStore()
const feedStore = useFeedStore()
const settingsStore = useSettingsStore()

const isMobile = ref(window.innerWidth < 1024)
const onResize = () => { isMobile.value = window.innerWidth < 1024 }

const activeTab = ref<FeedTab>('latest')
const activeIndex = ref(0)
const playingVideoId = ref<number | null>(null)
const commentDrawerOpen = ref(false)
const commentVideoId = ref(0)
const shareMenuOpen = ref(false)
const shareVideoId = ref(0)
const shareVideoTitle = ref('')
const shareVideoCover = ref('')
const shareAuthorName = ref('')
const notePanelOpen = ref(false)
const noteVideoId = ref(0)
const learnPanelOpen = ref(false)
const learnVideoId = ref(0)
const feedPlayerTime = ref(0)
const noteTimestampsMap = ref<Record<number, number[]>>({})
let noteFetchTimer: ReturnType<typeof setTimeout> | undefined
let timePollTimer: ReturnType<typeof setInterval> | null = null
let pendingRestoreIndex = 0

const page = computed(() => feedStore.pages[activeTab.value])
const items = computed(() => page.value.items)
const loadData = (reset = false) => void feedStore.loadPage(activeTab.value, reset)
const loadMore = () => {
  if (!page.value.error) loadData()
}

const onTabChange = (tab: FeedTab) => {
  if (activeTab.value === tab) return
  if (tab === 'following' && !authStore.isLoggedIn) {
    void router.push({ path: '/account', query: { redirect: '/' } })
    return
  }
  activeTab.value = tab
  activeIndex.value = 0
  void nextTick(() => swiperRef.value?.scrollToIndex(0))
  if (!page.value.loaded) loadData(true)
}

const swiperRef = ref()

// Note panel helpers
const noteTimestamps = computed(() => {
  const id = items.value[activeIndex.value]?.video_id
  return id ? (noteTimestampsMap.value[id] ?? []) : []
})

const noteCount = computed(() => {
  const id = items.value[activeIndex.value]?.video_id
  return id ? (noteTimestampsMap.value[id]?.length ?? 0) : 0
})

const fetchFeedNoteTimestamps = async (videoId: number) => {
  if (!authStore.isLoggedIn || noteTimestampsMap.value[videoId]) return
  try {
    const resp = await noteService.getNotes(videoId, undefined, 50)
    const rawItems = (resp.data.data?.items ?? []) as RawNote[]
    noteTimestampsMap.value[videoId] = rawItems.map((n: RawNote) => n.timestamp)
  } catch {}
}

const startTimePoll = () => {
  if (timePollTimer) return
  timePollTimer = setInterval(() => {
    if (!notePanelOpen.value) return
    const player = getActivePlayer()
    if (player) {
      feedPlayerTime.value = player.getCurrentTime?.() ?? 0
    }
  }, 500)
}

const stopTimePoll = () => {
  if (timePollTimer) {
    clearInterval(timePollTimer)
    timePollTimer = null
  }
}

const handleShare = (item: any) => {
  shareVideoId.value = item.video_id ?? item.id
  shareVideoTitle.value = item.title ?? ''
  shareVideoCover.value = item.cover_url ?? ''
  shareAuthorName.value = item.author?.username ?? item.username ?? ''
  shareMenuOpen.value = true
}

const handleOpenNotes = (videoId: number) => {
  if (notePanelOpen.value && noteVideoId.value === videoId) {
    notePanelOpen.value = false
    stopTimePoll()
    return
  }
  commentDrawerOpen.value = false
  learnPanelOpen.value = false
  noteVideoId.value = videoId
  notePanelOpen.value = true
  fetchFeedNoteTimestamps(videoId)
  startTimePoll()
}

const handleOpenComments = (videoId: number) => {
  if (commentDrawerOpen.value && commentVideoId.value === videoId) {
    commentDrawerOpen.value = false
    return
  }
  notePanelOpen.value = false
  learnPanelOpen.value = false
  commentVideoId.value = videoId
  commentDrawerOpen.value = true
}

const handleCloseNotes = () => {
  notePanelOpen.value = false
  stopTimePoll()
}

const handleCloseLearn = () => {
  learnPanelOpen.value = false
}

const handleOpenLearn = (videoId: number) => {
  if (learnPanelOpen.value && learnVideoId.value === videoId) {
    learnPanelOpen.value = false
    return
  }
  commentDrawerOpen.value = false
  notePanelOpen.value = false
  learnVideoId.value = videoId
  learnPanelOpen.value = true
  getActivePlayer()?.pause?.()
}

const handleFeedNoteSeek = (timestamp: number) => {
  const player = getActivePlayer()
  player?.seekTo?.(timestamp)
}

const handleViewReported = async (videoId: number) => {
  if (!videoId) return
  try { await videoService.recordView(videoId) } catch {}
}

const handleHistoryReported = async (videoId: number) => {
  if (!videoId) return
  try { await historyApi.recordHistory(videoId) } catch {}
}

// Fetch note timestamps + poll for current video
watch(notePanelOpen, (val) => {
  if (val && noteVideoId.value) {
    fetchFeedNoteTimestamps(noteVideoId.value)
    startTimePoll()
  } else {
    stopTimePoll()
  }
})

watch(() => items.value[activeIndex.value]?.video_id, (id) => {
  clearTimeout(noteFetchTimer)
  if (id && authStore.isLoggedIn) {
    noteFetchTimer = setTimeout(() => void fetchFeedNoteTimestamps(id), 250)
  }
})

// 数据加载完成后恢复上次位置
watch(() => items.value.length, (len) => {
  if (len > 0 && pendingRestoreIndex > 0) {
    const idx = Math.min(pendingRestoreIndex, len - 1)
    activeIndex.value = idx
    pendingRestoreIndex = 0
    // 确保 swiper 滚动到正确位置，同时暂停非活跃播放器
    nextTick(() => {
      swiperRef.value?.scrollToIndex(idx)
    })
  }
})

watch([activeIndex, activeTab], () => {
  settingsStore.savePosition(activeIndex.value, activeTab.value)
})

const { isMuted } = useVideoControls((key) => {
  if (learnPanelOpen.value) return
  if (key === 'c' || key === 'C') {
    const id = items.value[activeIndex.value]?.video_id
    if (id) {
      handleOpenComments(id)
    }
  }
})

watch(activeIndex, (newIdx, oldIdx) => {
  if (newIdx !== oldIdx) {
    commentDrawerOpen.value = false
    notePanelOpen.value = false
    learnPanelOpen.value = false
  }
  if (newIdx >= items.value.length - 3) loadMore()
})

onMounted(() => {
  // 恢复上次刷到的位置 —— 先记录目标位置，等数据加载完再跳转
  if (settingsStore.rememberPosition && settingsStore.lastActiveIndex > 0) {
    activeTab.value = settingsStore.lastActiveTab === 'following' && !authStore.isLoggedIn
      ? 'latest' : settingsStore.lastActiveTab
    pendingRestoreIndex = settingsStore.lastActiveIndex
  }
  if (!page.value.loaded || Date.now() - page.value.refreshedAt > 30_000) loadData(true)
  window.addEventListener('keydown', onKeyDown)

  window.addEventListener('resize', onResize)

  const tabBar = document.querySelector('.feed-tab-bar') as HTMLElement || document.querySelector('[class*="feed-tab-bar"]') as HTMLElement
  const bottomNav = document.querySelector('.bottom-nav') as HTMLElement
  if (tabBar) {
    document.documentElement.style.setProperty('--tab-bar-height', tabBar.offsetHeight + 'px')
  }
  if (bottomNav) {
    document.documentElement.style.setProperty('--bottom-nav-height', bottomNav.offsetHeight + 'px')
  }
})

onUnmounted(() => {
  clearTimeout(noteFetchTimer)
  pauseAllPlayers()
  window.removeEventListener('keydown', onKeyDown)
  window.removeEventListener('resize', onResize)
  stopTimePoll()
})

const slideRefs = new Map<number, InstanceType<typeof FeedSlideContent>>()

const setSlide = (id: number, component: unknown) => {
  if (component) slideRefs.set(id, component as InstanceType<typeof FeedSlideContent>)
  else slideRefs.delete(id)
}

const getPlayerAtIndex = (idx: number) => slideRefs.get(items.value[idx]?.video_id ?? 0)?.getPlayer()
const getActivePlayer = () => getPlayerAtIndex(activeIndex.value)

const pauseAllPlayers = () => {
  for (const slide of slideRefs.values()) slide.getPlayer()?.pause()
}

// Keyboard shortcuts
const onKeyDown = (e: KeyboardEvent) => {
  const tag = (e.target as HTMLElement).tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  // Skip all shortcuts when learn panel or other overlays are open
  if (learnPanelOpen.value) return
  const player = getActivePlayer()
  switch (e.key) {
    case 'ArrowUp':
    case 'w':
    case 'W':
      e.preventDefault()
      swiperRef.value?.step(-1)
      break
    case 'ArrowDown':
    case 's':
    case 'S':
      e.preventDefault()
      swiperRef.value?.step(1)
      break
    case ' ':
      e.preventDefault()
      break
    case 'c':
    case 'C':
      const id = items.value[activeIndex.value]?.video_id
      if (id) {
        handleOpenComments(id)
      }
      break
    case 'n':
    case 'N':
      const nid = items.value[activeIndex.value]?.video_id
      if (nid) {
        handleOpenNotes(nid)
      }
      break
    case 'f':
    case 'F':
      player?.toggleFullscreen?.()
      break
    case 'ArrowLeft':
      player?.seek?.(-5)
      break
    case 'ArrowRight':
      player?.seek?.(5)
      break
  }
}

</script>

<template>
  <div class="feed-page">
    <FeedTabBar :activeTab="activeTab" @update:tab="onTabChange" />

    <div class="feed-swiper-wrap">
      <FeedSwiper
        ref="swiperRef"
        :items="items"
        :activeIndex="activeIndex"
        :disabled="learnPanelOpen"
        @update:activeIndex="activeIndex = $event"
        @reachEnd="loadMore"
      >
        <template #default="{ item, active, ahead }">
          <FeedSlideContent
            :ref="(component) => setSlide(item.video_id, component)"
            :item="item"
            :active="active"
            :warmNext="ahead && playingVideoId !== null && playingVideoId === items[activeIndex]?.video_id"
            @playing="active && (playingVideoId = item.video_id)"
            :muted="isMuted"
            :noteTimestamps="active ? noteTimestamps : undefined"
            :noteCount="active ? noteCount : 0"
            :commentOpen="commentDrawerOpen && commentVideoId === item?.video_id"
            :commentVideoId="commentVideoId"
            :noteOpen="notePanelOpen && noteVideoId === item?.video_id"
            :noteVideoId="noteVideoId"
            :currentTime="feedPlayerTime"
            :learnOpen="learnPanelOpen && learnVideoId === item?.video_id"
            :learnVideoId="learnVideoId"
            @openComments="(videoId) => handleOpenComments(videoId)"
            @closeComments="commentDrawerOpen = false"
            @openNotes="(videoId) => handleOpenNotes(videoId)"
            @closeNotes="handleCloseNotes"
            @closeLearn="handleCloseLearn"
            @noteSeek="(ts) => handleFeedNoteSeek(ts)"
            @learnSeek="(ts) => getActivePlayer()?.seekTo?.(ts)"
            @learnPause="getActivePlayer()?.pause?.()"
            @share="(videoId: number) => handleShare(item)"
            @openLearn="(videoId: number) => handleOpenLearn(videoId)"
            :wordbankStatus="item.wordbank_status"
            @timeupdate="notePanelOpen && (feedPlayerTime = getActivePlayer()?.getCurrentTime?.() ?? 0)"
            @viewReported="handleViewReported(item?.video_id)"
            @historyReported="(videoId) => handleHistoryReported(videoId)"
          />
        </template>
      </FeedSwiper>

      <div v-if="!items.length || page.error" class="feed-status" :class="{ 'feed-status--overlay': items.length }" aria-live="polite">
        <q-spinner v-if="page.loading" color="accent" size="32px" />
        <template v-else-if="page.error">
          <span>暂时无法加载视频</span>
          <q-btn flat dense no-caps label="重试" @click="loadData(!page.loaded)" />
        </template>
        <span v-else-if="page.loaded">{{ activeTab === 'following' ? '关注的人还没有发布视频' : '暂无视频' }}</span>
      </div>

      <BottomNav v-if="isMobile" />
    </div>

    <ShareMenu
      v-model="shareMenuOpen"
      :videoId="shareVideoId"
      :videoTitle="shareVideoTitle"
      :videoCover="shareVideoCover"
      :authorName="shareAuthorName"
    />

  </div>
</template>

<style scoped lang="scss">
.feed-status {
  position: absolute;
  inset: 0;
  display: flex;
  gap: var(--space-2);
  align-items: center;
  justify-content: center;
  pointer-events: none;

  button { pointer-events: auto; }

  &--overlay {
    top: auto;
    bottom: calc(var(--bottom-nav-height, 64px) + var(--space-2));
    z-index: 2;
    background: var(--bg-card);
    padding: var(--space-2);
  }
}

.feed-page {
  height: 100svh;
  display: flex;
  flex-direction: column;
  background: var(--bg-base);
  overflow: hidden;
}

.feed-tab-bar {
  flex-shrink: 0;
}

.feed-swiper-wrap {
  flex: 1;
  overflow: hidden;
  position: relative;
  // Reserve space for bottom nav on mobile so swiper content doesn't hide behind it
  @media (max-width: 1023px) {
    padding-bottom: var(--bottom-nav-height, 60px);
  }

}
</style>