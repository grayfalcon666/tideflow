<script setup lang="ts">
import { computed, defineAsyncComponent, ref, onMounted } from 'vue'
import { isAxiosError } from 'axios'
import { useRoute, useRouter } from 'vue-router'
import VideoPlayer from '../components/video/VideoPlayer.vue'
import VideoPlayerContainer from '../components/video/VideoPlayerContainer.vue'
import VideoDetailHeader from '../components/video/VideoDetailHeader.vue'
import VideoMetaSection from '../components/video/VideoMetaSection.vue'
import VideoCommentPreview from '../components/video/VideoCommentPreview.vue'
import { useVideoControls } from '../composables/useVideoControls'
import * as videoService from '../services/video'
import { useAuthStore } from '../stores/auth'
import * as noteService from '../services/note'
import * as historyApi from '../services/history'
import { useInteractionStore } from '../stores/interaction'
import type { VideoDetail, RawNote } from '../types'
import TFIcon from '../components/common/TFIcon.vue'

const CommentDrawer = defineAsyncComponent(() => import('../components/comment/CommentDrawer.vue'))
const NotePanel = defineAsyncComponent(() => import('../components/note/NotePanel.vue'))
const LearnPanel = defineAsyncComponent(() => import('../components/learn/LearnPanel.vue'))
const authStore = useAuthStore()
const route = useRoute()
const router = useRouter()
const video = ref<VideoDetail | null>(null)
const isDeleted = ref(false)
const loading = ref(true)
const error = ref('')
const showDrawer = ref(false)
const showNotePanel = ref(false)
const showLearnPanel = ref(false)
const videoPlayerRef = ref<InstanceType<typeof VideoPlayer>>()
const playerCurrentTime = ref(0)
const playerNoteTimestamps = ref<number[]>([])

const mediaRatio = ref<number>()
const playerRatio = computed(() => {
  const { width, height } = video.value ?? {}
  const ratio = mediaRatio.value ?? (width && height && width > 0 && height > 0 ? width / height : 16 / 9)
  return Math.min(2.4, Math.max(9 / 16, ratio))
})

const setMediaDimensions = (width: number, height: number) => {
  mediaRatio.value = width / height
}

const { isMuted } = useVideoControls((key) => {
  if (key === 'c' || key === 'C') {
    showDrawer.value = true
  }
})

const handleViewReported = async (id: number) => {
  if (!id || !authStore.isLoggedIn) return
  try {
    const { data } = (await videoService.recordView(id)).data
    if (video.value?.video_id === id && typeof data?.view_count === 'number') {
      video.value.view_count = Math.max(video.value.view_count ?? 0, data.view_count)
    }
  } catch {}
}

const handleHistoryReported = async (videoId: number) => {
  if (!videoId) return
  try {
    await historyApi.recordHistory(videoId)
  } catch {}
}

const handleTimeUpdate = () => {
  playerCurrentTime.value = videoPlayerRef.value?.getCurrentTime() ?? 0
}

const handleNoteSeek = (timestamp: number) => {
  videoPlayerRef.value?.seekTo(timestamp)
}

const fetchNoteTimestamps = async () => {
  try {
    const resp = await noteService.getNotes(videoId, undefined, 50)
    const items = (resp.data.data?.items ?? []) as RawNote[]
    playerNoteTimestamps.value = items.map((n: RawNote) => n.timestamp)
  } catch {}
}

const videoId = Number(route.params.id)

const fetchVideo = async () => {
  try {
    const resp = await videoService.getVideo(videoId)
    const d = resp.data.data
    if (d) {
      if ((d as any).is_deleted) {
        isDeleted.value = true
        loading.value = false
        return
      }
      // Normalize: backend returns "id" but components expect "video_id"
      video.value = { ...d, video_id: d.id } as VideoDetail
      // sync with persisted interaction store
      const interactionStore = useInteractionStore()
      if (d.is_liked && d.id) interactionStore.syncLike(d.id)
      if (d.is_following_author && d.author?.id) interactionStore.syncFollow(d.author.id)
    } else {
      error.value = '视频不存在或已删除'
    }
  } catch (err) {
    error.value = isAxiosError(err) && err.response?.status === 404 ? '视频不存在或已删除' : '暂时无法加载视频'
  } finally {
    loading.value = false
  }
}

const retryVideo = async () => {
  loading.value = true
  error.value = ''
  await fetchVideo()
  if (video.value && authStore.isLoggedIn) void fetchNoteTimestamps()
}

onMounted(retryVideo)
</script>

<template>
  <div class="video-detail-page">
    <div v-if="loading" class="loading-state">
      <q-spinner color="accent" size="48px" />
    </div>

    <div v-else-if="isDeleted" class="error-state">
      <TFIcon name="delete" :size="48" color="var(--text-secondary)" />
      <p>视频已删除</p>
      <q-btn flat no-caps label="返回首页" @click="router.push('/')" />
    </div>

    <div v-else-if="error" class="error-state">
      <TFIcon name="error_outline" :size="48" color="#ef4444" />
      <p>{{ error }}</p>
      <q-btn flat no-caps label="重试" @click="retryVideo" />
      <q-btn flat no-caps label="返回首页" @click="router.push('/')" />
    </div>

    <template v-else-if="video">
      <VideoDetailHeader :title="video.title" @back="router.back()" />

      <VideoPlayerContainer class="detail-media" :style="{ '--detail-media-ratio': playerRatio }">
        <VideoPlayer
          ref="videoPlayerRef"
          :src="video.play_url"
          :poster="video.cover_url"
          :muted="isMuted"
          :autoPlay="true"
          :duration="video.duration"
          :videoId="videoId"
          :noteTimestamps="playerNoteTimestamps"
          @viewReported="handleViewReported(videoId)"
          @completionReported="handleViewReported(videoId)"
          @historyReported="handleHistoryReported"
          @timeupdate="handleTimeUpdate"
          @dimensions="setMediaDimensions"
        />
      </VideoPlayerContainer>

      <VideoMetaSection :video="video" />

      <!-- Note entry (above comments) -->
      <div class="note-entry" @click="showNotePanel = true">
        <TFIcon name="sticky_note_2" :size="20" color="var(--text-secondary)" />
        <span class="note-entry-label">时间轴笔记</span>
        <TFIcon name="chevron_right" :size="20" color="var(--text-muted)" />
      </div>

      <div
        v-if="video.wordbank_status === 'ready'"
        class="note-entry"
        @click="showLearnPanel = true"
      >
        <TFIcon name="school" :size="20" color="#1ed760" />
        <span class="note-entry-label">学习模式</span>
        <TFIcon name="chevron_right" :size="20" color="var(--text-muted)" />
      </div>

      <VideoCommentPreview
        :videoId="videoId"
        :commentCount="video.comment_count"
        @click="showDrawer = true"
      />

      <CommentDrawer
        v-if="showDrawer"
        :open="showDrawer"
        :videoId="videoId"
        mode="dialog"
        @close="showDrawer = false"
      />

      <NotePanel
        v-if="showNotePanel"
        :open="showNotePanel"
        :videoId="videoId"
        :currentTime="playerCurrentTime"
        mode="dialog"
        @seek="handleNoteSeek"
        @close="showNotePanel = false"
      />

      <LearnPanel
        v-if="showLearnPanel"
        :open="showLearnPanel"
        :videoId="videoId"
        :videoPlayerRef="videoPlayerRef"
        mode="dialog"
        @close="showLearnPanel = false"
      />
    </template>
  </div>
</template>

<style scoped lang="scss">
.video-detail-page {
  min-height: 100svh;
  width: 100%;
  display: flex;
  flex-direction: column;
  background: var(--bg-base);
}

.detail-media {
  --detail-media-max-height: min(62svh, 540px);
  width: min(calc(100% - 2 * var(--space-4)), 960px, calc(var(--detail-media-max-height) * var(--detail-media-ratio)));
  aspect-ratio: var(--detail-media-ratio);
  flex: 0 0 auto;
  align-self: center;
  margin: var(--space-3) 0;
  border-radius: var(--radius-lg);
  overflow: hidden;
}

.note-entry {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  cursor: pointer;
  border-bottom: 1px solid var(--border-color-light, rgba(0,0,0,0.04));
  transition: background 0.15s;

  &:hover {
    background: var(--bg-hover);
  }
}

.note-entry-label {
  flex: 1;
  font-size: 14px;
  color: var(--text-secondary);
}

.loading-state,
.error-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  min-height: 60svh;
  gap: var(--space-4);
  color: var(--text-secondary);
}
</style>
