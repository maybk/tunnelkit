import { describe, expect, it, vi } from 'vite-plus/test'
import { systemApi } from '@/api/system'
import { GITHUB_REPO_URL } from '@/constants/releases'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useSystemStore } from '@/stores/useSystemStore'

describe('useSystemStore', () => {
  it('loads system info and exposes appVersion', async () => {
    vi.spyOn(systemApi, 'getInfo').mockResolvedValue({
      appVersion: '1.1.5',
      platform: 'darwin',
      helperReady: true,
      helperPath: '/Library/PrivilegedHelperTools/tunnelkit-helper',
      dataDir: '/Users/alice/.tunnelkit',
    })

    const store = useSystemStore()
    const info = await store.loadSystemInfo()
    expect(info?.helperReady).toBe(true)
    expect(info?.dataDir).toBe('/Users/alice/.tunnelkit')
    expect(store.appVersion).toBe('1.1.5')
  })

  it('opens the repository URL and reports errors when opening fails', async () => {
    const openSpy = vi.spyOn(systemApi, 'openRepositoryUrl').mockResolvedValueOnce()
    const store = useSystemStore()
    const noticeStore = useNoticeStore()

    await store.openRepository()
    expect(openSpy).toHaveBeenCalledWith(GITHUB_REPO_URL)

    openSpy.mockRejectedValueOnce(new Error('browser unavailable'))
    await store.openRepository()
    expect(noticeStore.items).toHaveLength(1)
    expect(noticeStore.items[0]?.tone).toBe('danger')
  })
})
