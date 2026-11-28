import { onMounted, onUnmounted } from 'vue'
import { useAppearanceStore } from '@/stores/useAppearanceStore'
import { useDesktopWindowStore } from '@/stores/useDesktopWindowStore'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'

/** 独立更新窗口启动初始化：同步平台、主题与更新/连接快照，并绑定非锁定态 Esc 关闭。 */
export function useUpdaterBootstrap() {
  useAppearanceStore()
  const desktopWin = useDesktopWindowStore()
  const noticeStore = useNoticeStore()
  const settingsStore = useSettingsStore()
  const updateStore = useUpdateStore()
  const vpnStore = useVpnStore()

  const handleKeydown = (event: KeyboardEvent) => {
    if (
      event.defaultPrevented ||
      event.isComposing ||
      event.metaKey ||
      event.ctrlKey ||
      event.altKey ||
      event.shiftKey
    ) {
      return
    }
    if (event.key === 'Escape' && !updateStore.isLocked) {
      event.preventDefault()
      void desktopWin.close()
    }
  }

  onMounted(async () => {
    desktopWin.syncPlatform()
    settingsStore.startWatching()
    updateStore.startWatching()
    vpnStore.startWatching()
    window.addEventListener('keydown', handleKeydown)

    const [updateResult] = await Promise.allSettled([
      updateStore.loadState(),
      vpnStore.loadState(),
      settingsStore.loadSettings(),
    ])
    if (updateResult.status === 'rejected') {
      noticeStore.showError(updateResult.reason, '读取更新状态失败')
    }
  })

  onUnmounted(() => {
    window.removeEventListener('keydown', handleKeydown)
    settingsStore.stopWatching()
    updateStore.stopWatching()
    vpnStore.stopWatching()
    desktopWin.stopWatching()
  })
}
