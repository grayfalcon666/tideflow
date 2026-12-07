<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '../../stores/auth'
import * as userService from '../../services/user'
import { useInteractionStore } from '../../stores/interaction'

const props = defineProps<{
  userId: number
  isFollowingMe?: boolean
}>()

const emit = defineEmits<{ changed: [following: boolean] }>()
const router = useRouter()
const authStore = useAuthStore()
const pending = ref(false)
const interactionStore = useInteractionStore()
const following = computed(() => interactionStore.isFollowing(props.userId))
const isMutual = computed(() => following.value && props.isFollowingMe)

const followLabel = computed(() => {
  if (isMutual.value) return '互关'
  if (following.value) return '已关注'
  return '关注'
})

const toggle = async () => {
  if (pending.value) return
  if (!authStore.isLoggedIn) {
    void router.push({ path: '/account', query: { redirect: router.currentRoute.value.fullPath } })
    return
  }
  const userId = props.userId
  const was = following.value
  pending.value = true
  interactionStore.syncFollow(userId, !was)
  try {
    if (was) {
      await userService.unfollow(userId)
    } else {
      await userService.follow(userId)
    }
    emit('changed', !was)
  } catch {
    if (authStore.isLoggedIn) interactionStore.syncFollow(userId, was)
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <q-btn
    no-caps
    :label="followLabel"
    :loading="pending"
    :class="['follow-btn', { 'follow-btn--following': following || isMutual }]"
    @click="toggle"
  />
</template>

<style scoped lang="scss">
.follow-btn {
  background: var(--accent);
  color: #000;
  font-size: 15px;
  font-weight: 700;
  border-radius: var(--radius-full);
  padding: 8px 28px;
  min-height: unset;

  &--following {
    background: transparent;
    border: 1px solid var(--border);
    color: var(--text-base);
  }
}
</style>
