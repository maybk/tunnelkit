import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { systemApi } from '@/api/system'
import { GITHUB_REPO_URL } from '@/constants/releases'
import { useNoticeStore } from '@/stores/useNoticeStore'
import type { SystemInfo } from '@/types/system'

export const useSystemStore = defineStore('system', () => {
  const noticeStore = useNoticeStore()

  const systemInfo = ref<SystemInfo | null>(null)
  const checkingSystem = ref(false)

  const appVersion = computed(() => systemInfo.value?.appVersion ?? '')

  const loadSystemInfo = async (): Promise<SystemInfo | null> => {
    checkingSystem.value = true
    try {
      const info = await systemApi.getInfo()
      systemInfo.value = info
      return info
    } catch {
      return null
    } finally {
      checkingSystem.value = false
    }
  }

  const openRepository = async () => {
    try {
      await systemApi.openRepositoryUrl(GITHUB_REPO_URL)
    } catch (err) {
      noticeStore.showError(err, '打开开源仓库页面失败')
    }
  }

  return {
    systemInfo,
    checkingSystem,
    appVersion,
    loadSystemInfo,
    openRepository,
  }
})
