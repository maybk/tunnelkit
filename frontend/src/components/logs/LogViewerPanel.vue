<script setup lang="ts">
import { computed, onMounted, onUnmounted, watch } from 'vue'
import { LOG_POLL_INTERVAL_MS } from '@/constants/log'
import { isProfileActive } from '@/domain/vpn'
import { useVpnStore } from '@/stores/useVpnStore'
import { useLogsStore } from '@/stores/useLogsStore'
import { formatClockTime } from '@/utils/time'
import LogStreamList from './LogStreamList.vue'
import LogToolbar from './LogToolbar.vue'

const props = defineProps<{
  profileId: string
  active?: boolean
}>()

const logsStore = useLogsStore()
const vpnStore = useVpnStore()
const autoRefresh = computed(() => isProfileActive(vpnStore.state, props.profileId))
const activeLifecycleKey = computed(() => {
  const state = vpnStore.state
  if (state.profileId !== props.profileId) return ''
  // 稳态已连接期间后端每 2 秒推送流量统计会递增 revision；此时已有轮询定时器，忽略纯统计增量避免重复读盘。
  if (
    state.status === 'connected' &&
    state.phase === 'connected' &&
    !state.error &&
    !state.prompt
  ) {
    return 'connected'
  }
  return `${state.status}:${state.phase}:${state.revision}`
})
const content = computed(() => logsStore.contentForProfile(props.profileId))
const updatedAt = computed(() => {
  const value = logsStore.updatedAtForProfile(props.profileId)
  return value ? formatClockTime(value) : ''
})
const lines = computed(() => (content.value ? content.value.split('\n').length : 0))

let pollTimer: ReturnType<typeof setInterval> | null = null

const stopPolling = () => {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

const syncPolling = () => {
  stopPolling()
  if (props.active === false || !autoRefresh.value) return
  pollTimer = setInterval(() => {
    void logsStore.fetchLog(props.profileId, true)
  }, LOG_POLL_INTERVAL_MS)
}

watch(
  () => [props.profileId, props.active, autoRefresh.value, activeLifecycleKey.value] as const,
  ([profileId, active, shouldPoll], prev) => {
    if (active === false) {
      stopPolling()
      return
    }
    const pollingChanged =
      !prev || prev[0] !== profileId || prev[1] !== active || prev[2] !== shouldPoll
    if (pollingChanged) {
      syncPolling()
    }
    void logsStore.fetchLog(profileId, true)
  },
)

onMounted(() => {
  if (props.active === false) return
  syncPolling()
  void logsStore.fetchLog(props.profileId, true)
})

onUnmounted(() => {
  stopPolling()
})
</script>

<template>
  <div class="surface-card flex h-full min-h-0 flex-col overflow-hidden rounded-2xl">
    <LogToolbar
      :auto-refresh="autoRefresh"
      :total-lines="lines"
      :updated-at="updatedAt"
      :loading="logsStore.loading"
      @refresh="logsStore.fetchLog(profileId)"
      @copy-all="logsStore.copyProfileLogs(profileId)"
      @clear="logsStore.clearLog(profileId)"
    />

    <LogStreamList :content="content" :auto-scroll="autoRefresh" />
  </div>
</template>
