import { onMounted, onUnmounted } from 'vue'
import { useAppearanceStore } from '@/stores/useAppearanceStore'
import { useDesktopWindowStore } from '@/stores/useDesktopWindowStore'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useProfilesStore } from '@/stores/useProfilesStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useSystemStore } from '@/stores/useSystemStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'

export function useAppBootstrap() {
  useAppearanceStore()
  const desktopWin = useDesktopWindowStore()
  const profilesStore = useProfilesStore()
  const settingsStore = useSettingsStore()
  const vpnStore = useVpnStore()
  const systemStore = useSystemStore()
  const updateStore = useUpdateStore()
  const noticeStore = useNoticeStore()

  onMounted(async () => {
    desktopWin.startWatching()
    vpnStore.startWatching()
    settingsStore.startWatching()
    updateStore.startWatching()

    const results = await Promise.allSettled([
      vpnStore.loadState(),
      systemStore.loadSystemInfo(),
      profilesStore.loadProfiles(),
      settingsStore.loadSettings(),
      updateStore.loadState(),
    ])
    const stateResult = results[0]
    const profilesResult = results[2]
    if (stateResult?.status === 'fulfilled' && profilesResult?.status === 'fulfilled') {
      const activeProfileId = stateResult.value.profileId
      if (profilesResult.value.some((profile) => profile.id === activeProfileId)) {
        profilesStore.selectProfile(activeProfileId)
      }
    }
    for (const result of results) {
      if (result.status === 'rejected') noticeStore.showError(result.reason, '初始化工作区失败')
    }
  })

  onUnmounted(() => {
    desktopWin.stopWatching()
    vpnStore.stopWatching()
    settingsStore.stopWatching()
    updateStore.stopWatching()
  })
}
