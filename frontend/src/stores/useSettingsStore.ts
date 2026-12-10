import { ref } from 'vue'
import { defineStore } from 'pinia'
import { profileApi } from '@/api/profile'
import { DEFAULT_THEME_MODE } from '@/constants/appearance'
import { useAppearanceStore } from '@/stores/useAppearanceStore'
import { useNoticeStore } from '@/stores/useNoticeStore'
import type { AppSettings, SettingsPatch } from '@/types/settings'

const AUTO_CHECK_UPDATE_REPLACE_KEY = 'setting:autoCheckUpdate'
const THEME_REPLACE_KEY = 'setting:theme'

const DEFAULT_SETTINGS: AppSettings = {
  revision: 0,
  theme: DEFAULT_THEME_MODE,
  autoCheckUpdate: true,
  skippedUpdateVersion: '',
}

export const useSettingsStore = defineStore('settings', () => {
  const appearanceStore = useAppearanceStore()
  const noticeStore = useNoticeStore()

  let confirmedBaseline: AppSettings = { ...DEFAULT_SETTINGS, theme: appearanceStore.theme }
  const settings = ref<AppSettings>(confirmedBaseline)
  const loaded = ref(false)

  let saveQueue: Promise<boolean> = Promise.resolve(true)
  let stopSettingsSub: (() => void) | null = null
  const pendingPatches: SettingsPatch[] = []

  const projectPending = () => {
    settings.value = pendingPatches.reduce<AppSettings>(
      (current, patch) => ({
        revision: current.revision,
        theme: patch.theme ?? current.theme,
        autoCheckUpdate: patch.autoCheckUpdate ?? current.autoCheckUpdate,
        skippedUpdateVersion: patch.skippedUpdateVersion ?? current.skippedUpdateVersion,
      }),
      confirmedBaseline,
    )
    appearanceStore.setTheme(settings.value.theme)
  }

  const acceptSnapshot = (next: AppSettings) => {
    if (loaded.value && next.revision <= confirmedBaseline.revision) return
    confirmedBaseline = next
    loaded.value = true
  }

  const applyRemoteSettings = (next: AppSettings) => {
    acceptSnapshot(next)
    projectPending()
  }

  const startWatching = () => {
    stopSettingsSub ??= profileApi.subscribeSettings(applyRemoteSettings)
  }

  const stopWatching = () => {
    stopSettingsSub?.()
    stopSettingsSub = null
  }

  const loadSettings = async (): Promise<AppSettings> => {
    applyRemoteSettings(await profileApi.getSettings())
    return settings.value
  }

  const resolveReplaceKey = (patch: SettingsPatch): string | undefined => {
    if (patch.autoCheckUpdate !== undefined) return AUTO_CHECK_UPDATE_REPLACE_KEY
    if (patch.theme !== undefined) return THEME_REPLACE_KEY
    return undefined
  }

  const saveSettings = (patch: SettingsPatch): Promise<boolean> => {
    if (
      patch.theme === undefined &&
      patch.autoCheckUpdate === undefined &&
      patch.skippedUpdateVersion === undefined
    ) {
      return Promise.resolve(true)
    }
    const replaceKey = resolveReplaceKey(patch)
    pendingPatches.push(patch)
    projectPending()

    const run = async (): Promise<boolean> => {
      try {
        const saved = await profileApi.saveSettings(patch)
        acceptSnapshot(saved)
        const supersededAuto =
          patch.autoCheckUpdate !== undefined &&
          pendingPatches.some((item) => item !== patch && item.autoCheckUpdate !== undefined)
        if (
          patch.autoCheckUpdate !== undefined &&
          !supersededAuto &&
          confirmedBaseline.autoCheckUpdate === saved.autoCheckUpdate
        ) {
          noticeStore.showSuccess(
            saved.autoCheckUpdate ? '已开启自动检查更新' : '已关闭自动检查更新',
            undefined,
            { replaceKey: AUTO_CHECK_UPDATE_REPLACE_KEY },
          )
        }
        return true
      } catch (err) {
        noticeStore.showError(err, '保存设置失败', replaceKey ? { replaceKey } : undefined)
        return false
      } finally {
        const idx = pendingPatches.indexOf(patch)
        if (idx >= 0) pendingPatches.splice(idx, 1)
        projectPending()
      }
    }

    saveQueue = saveQueue.then(run, run)
    return saveQueue
  }

  return {
    settings,
    loaded,
    loadSettings,
    saveSettings,
    applyRemoteSettings,
    startWatching,
    stopWatching,
  }
})
