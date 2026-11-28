import { computed, onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { updateApi } from '@/api/update'
import { GITHUB_RELEASES_URL } from '@/constants/releases'
import { UP_TO_DATE_FEEDBACK_MS } from '@/constants/update'
import {
  createInitialUpdateState,
  isDownloadingUpdatePhase,
  isLockedUpdatePhase,
  isSkippedUpdateVersion,
} from '@/domain/update'
import {
  formatErrorMessage,
  isElevationCancelledError,
  isUpdateCancelledError,
} from '@/presentation/error'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import type { UpdateInfo, UpdateState } from '@/types/update'

export const useUpdateStore = defineStore('update', () => {
  const noticeStore = useNoticeStore()
  const settingsStore = useSettingsStore()

  const state = ref<UpdateState>(createInitialUpdateState())
  const isCheckingLocally = ref(false)
  const isStartingDownload = ref(false)
  const isStartingInstall = ref(false)
  const isSkipping = ref(false)
  const isCanceling = ref(false)
  const isOpeningRelease = ref(false)
  const upToDateFeedback = ref(false)

  let checkInFlight: Promise<UpdateInfo | null> | null = null
  let stopStateSub: (() => void) | null = null
  let upToDateTimer: ReturnType<typeof setTimeout> | undefined

  const clearUpToDateFeedback = () => {
    clearTimeout(upToDateTimer)
    upToDateTimer = undefined
    upToDateFeedback.value = false
  }

  const markUpToDateFeedback = () => {
    clearUpToDateFeedback()
    upToDateFeedback.value = true
    upToDateTimer = setTimeout(() => {
      upToDateTimer = undefined
      upToDateFeedback.value = false
    }, UP_TO_DATE_FEEDBACK_MS)
  }

  onScopeDispose(clearUpToDateFeedback)

  const phase = computed(() => state.value.phase)
  const info = computed(() => state.value.info)
  const progress = computed(() => state.value.progress)
  const error = computed(() => state.value.error)
  const hasUpdate = computed(() => Boolean(state.value.info?.hasUpdate))
  const latestVersion = computed(() => state.value.info?.latestVersion ?? '')
  const isSkipped = computed(() =>
    isSkippedUpdateVersion(
      state.value.phase,
      latestVersion.value,
      settingsStore.settings.skippedUpdateVersion,
    ),
  )
  const hasUpdateBadge = computed(() => hasUpdate.value && !isSkipped.value)
  const isChecking = computed(() => isCheckingLocally.value || phase.value === 'checking')
  const isDownloading = computed(() => isDownloadingUpdatePhase(state.value.phase))
  const isReady = computed(() => state.value.phase === 'ready')
  const isInstalling = computed(() => state.value.phase === 'installing')
  const isLocked = computed(() => isLockedUpdatePhase(state.value.phase))
  const isActionBusy = computed(
    () => isOpeningRelease.value || isStartingDownload.value || isSkipping.value,
  )

  const applyState = (next: UpdateState) => {
    if (next.revision < state.value.revision) return
    if (next.phase !== 'downloading') {
      isCanceling.value = false
    }
    state.value = next
  }

  const loadState = async (): Promise<UpdateState> => {
    const latest = await updateApi.getState()
    applyState(latest)
    return state.value
  }

  const startWatching = () => {
    stopStateSub ??= updateApi.subscribeState((next) => {
      applyState(next)
    })
  }

  const stopWatching = () => {
    stopStateSub?.()
    stopStateSub = null
    clearUpToDateFeedback()
  }

  const openUpdater = async () => {
    try {
      await updateApi.openWindow()
    } catch (err) {
      noticeStore.showError(err, '打开更新窗口失败')
    }
  }

  const check = async (options: { inline?: boolean } = {}): Promise<UpdateInfo | null> => {
    const inline = Boolean(options.inline)
    clearUpToDateFeedback()
    if (checkInFlight) {
      return checkInFlight
    }
    isCheckingLocally.value = true
    const task = (async (): Promise<UpdateInfo | null> => {
      try {
        const checked = await updateApi.check()
        const latest = await loadState()
        if (inline && latest.info?.hasUpdate) {
          await openUpdater()
        } else if (inline && latest.phase === 'upToDate') {
          markUpToDateFeedback()
        }
        return checked
      } catch (err) {
        if (inline) {
          noticeStore.showError(err, '检查更新失败')
        }
        return null
      } finally {
        isCheckingLocally.value = false
        checkInFlight = null
      }
    })()

    checkInFlight = task
    return task
  }

  const download = async () => {
    if (isStartingDownload.value || phase.value !== 'available') return
    isStartingDownload.value = true
    if (isSkipped.value) {
      void settingsStore.saveSettings({ skippedUpdateVersion: '' })
    }
    isCanceling.value = false
    try {
      await updateApi.download()
    } catch (err) {
      if (!isUpdateCancelledError(err)) {
        noticeStore.showError(err, '下载更新失败')
      }
    } finally {
      isStartingDownload.value = false
      isCanceling.value = false
    }
  }

  const cancel = async () => {
    if (phase.value !== 'downloading' || isCanceling.value) return
    isCanceling.value = true
    try {
      const cancelled = await updateApi.cancel()
      if (!cancelled) {
        isCanceling.value = false
      }
    } catch (err) {
      isCanceling.value = false
      noticeStore.showError(err, '取消下载失败')
    }
  }

  const install = async () => {
    if (isStartingInstall.value || !isReady.value) return
    isStartingInstall.value = true
    try {
      await updateApi.install()
    } catch (err) {
      if (isElevationCancelledError(err)) {
        const detail = formatErrorMessage(err, '已取消管理员授权')
        noticeStore.showWarning(
          '已取消管理员授权',
          detail === '已取消管理员授权'
            ? undefined
            : detail.replace(/^已取消管理员授权[，,:：\s]*/, '') || undefined,
        )
      } else {
        noticeStore.showError(err, '安装更新失败')
      }
    } finally {
      isStartingInstall.value = false
    }
  }

  const skip = async (version?: string): Promise<boolean> => {
    if (isSkipping.value || isLocked.value) return false
    const target = (version || info.value?.latestVersion || '').trim()
    if (!target) return true
    isSkipping.value = true
    try {
      return await settingsStore.saveSettings({ skippedUpdateVersion: target })
    } finally {
      isSkipping.value = false
    }
  }

  const openRelease = async (url?: string): Promise<boolean> => {
    if (isOpeningRelease.value) return false
    const targetUrl = url || info.value?.releaseUrl || GITHUB_RELEASES_URL
    isOpeningRelease.value = true
    try {
      await updateApi.openReleaseUrl(targetUrl)
      return true
    } catch (err) {
      noticeStore.showError(err, '打开版本发布页面失败')
      return false
    } finally {
      isOpeningRelease.value = false
    }
  }

  return {
    state,
    phase,
    info,
    progress,
    error,
    hasUpdate,
    isSkipped,
    hasUpdateBadge,
    latestVersion,
    isChecking,
    isDownloading,
    isReady,
    isInstalling,
    isLocked,
    isStartingDownload,
    isStartingInstall,
    isSkipping,
    isCanceling,
    isOpeningRelease,
    isActionBusy,
    upToDateFeedback,
    applyState,
    loadState,
    startWatching,
    stopWatching,
    clearUpToDateFeedback,
    check,
    download,
    cancel,
    install,
    skip,
    openRelease,
    openUpdater,
  }
})
