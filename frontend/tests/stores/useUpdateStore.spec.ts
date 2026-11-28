import { afterEach, describe, expect, it, vi } from 'vite-plus/test'
import { profileApi } from '@/api/profile'
import { updateApi } from '@/api/update'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import type { UpdateInfo, UpdateState } from '@/types/update'

const sampleInfo: UpdateInfo = {
  currentVersion: '1.1.5',
  latestVersion: '1.2.0',
  hasUpdate: true,
  releaseUrl: 'https://github.com/maybk/tunnelkit/releases/tag/v1.2.0',
  canSelfUpdate: true,
  assetName: 'tunnelkit-darwin-arm64.dmg',
  assetUrl: 'https://github.com/maybk/tunnelkit/releases/download/v1.2.0/tunnelkit.dmg',
  assetSize: 8192,
  assetSha256: 'abc123',
}

describe('useUpdateStore', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('syncs backend UpdateState snapshots and discards out-of-order revisions', async () => {
    const sub: { emit?: (state: UpdateState) => void } = {}
    vi.spyOn(updateApi, 'getState').mockResolvedValue({
      revision: 3,
      phase: 'available',
      info: sampleInfo,
      progress: null,
      error: '',
    })
    vi.spyOn(updateApi, 'subscribeState').mockImplementation((listener) => {
      sub.emit = listener
      return () => {
        sub.emit = undefined
      }
    })

    const store = useUpdateStore()
    store.startWatching()
    await store.loadState()

    expect(store.phase).toBe('available')
    expect(store.hasUpdate).toBe(true)
    expect(store.latestVersion).toBe('1.2.0')

    // 旧 revision 必须被丢弃，不能回退已有状态。
    sub.emit?.({
      revision: 2,
      phase: 'checking',
      info: null,
      progress: null,
      error: '',
    })
    expect(store.phase).toBe('available')
    expect(store.state.revision).toBe(3)

    // 新 revision 正常生效并更新锁定态与就绪态。
    sub.emit?.({
      revision: 4,
      phase: 'downloading',
      info: sampleInfo,
      progress: {
        stage: 'downloading',
        downloadedBytes: 4096,
        totalBytes: 8192,
        percent: 50,
        message: '正在下载更新…',
      },
      error: '',
    })
    expect(store.isDownloading).toBe(true)
    expect(store.isLocked).toBe(true)

    sub.emit?.({
      revision: 5,
      phase: 'ready',
      info: sampleInfo,
      progress: {
        stage: 'ready',
        downloadedBytes: 8192,
        totalBytes: 8192,
        percent: 100,
        message: '可以开始安装了',
      },
      error: '',
    })
    expect(store.isReady).toBe(true)
    expect(store.isLocked).toBe(false)

    store.stopWatching()
  })

  it('handles inline check up-to-date confirmation and opens updater window when a new version is found', async () => {
    vi.useFakeTimers()
    const openWindowSpy = vi.spyOn(updateApi, 'openWindow').mockResolvedValue()
    const current = {
      ...sampleInfo,
      latestVersion: '1.1.5',
      hasUpdate: false,
      canSelfUpdate: false,
    }

    const checkSpy = vi.spyOn(updateApi, 'check').mockResolvedValueOnce(current)
    vi.spyOn(updateApi, 'getState')
      .mockResolvedValueOnce({
        revision: 1,
        phase: 'upToDate',
        info: current,
        progress: null,
        error: '',
      })
      .mockResolvedValueOnce({
        revision: 2,
        phase: 'available',
        info: sampleInfo,
        progress: null,
        error: '',
      })

    const store = useUpdateStore()
    const noticeStore = useNoticeStore()

    await store.check({ inline: true })
    expect(store.upToDateFeedback).toBe(true)
    expect(openWindowSpy).not.toHaveBeenCalled()
    expect(noticeStore.items).toHaveLength(0)

    vi.advanceTimersByTime(2500)
    expect(store.upToDateFeedback).toBe(false)

    checkSpy.mockResolvedValueOnce(sampleInfo)
    await store.check({ inline: true })
    expect(store.hasUpdate).toBe(true)
    expect(openWindowSpy).toHaveBeenCalledOnce()
  })

  it('persists skipped version into settings.json and blocks skip while locked', async () => {
    const saveSettingsSpy = vi.spyOn(profileApi, 'saveSettings').mockResolvedValue({
      revision: 1,
      theme: 'system',
      autoCheckUpdate: true,
      skippedUpdateVersion: '1.2.0',
    })

    const store = useUpdateStore()
    const settingsStore = useSettingsStore()
    store.applyState({
      revision: 1,
      phase: 'available',
      info: sampleInfo,
      progress: null,
      error: '',
    })

    await expect(store.skip('1.2.0')).resolves.toBe(true)
    expect(saveSettingsSpy).toHaveBeenCalledWith({ skippedUpdateVersion: '1.2.0' })
    expect(settingsStore.settings.skippedUpdateVersion).toBe('1.2.0')
    // 忽略后熄灭被动提醒圆点，但 hasUpdate 保持为 true，用户主动进入关于页仍可升级。
    expect(store.isSkipped).toBe(true)
    expect(store.hasUpdate).toBe(true)
    expect(store.hasUpdateBadge).toBe(false)

    // 主动触发下载该版本时自动清除忽略标记。
    saveSettingsSpy.mockResolvedValueOnce({
      revision: 2,
      theme: 'system',
      autoCheckUpdate: true,
      skippedUpdateVersion: '',
    })
    vi.spyOn(updateApi, 'download').mockResolvedValueOnce()
    await store.download()
    expect(saveSettingsSpy).toHaveBeenLastCalledWith({ skippedUpdateVersion: '' })
    expect(store.hasUpdateBadge).toBe(true)

    // 锁定阶段禁止忽略版本。
    store.applyState({
      revision: 2,
      phase: 'downloading',
      info: sampleInfo,
      progress: null,
      error: '',
    })
    await expect(store.skip('1.2.0')).resolves.toBe(false)
    expect(saveSettingsSpy).toHaveBeenCalledTimes(2)
  })

  it('deduplicates concurrent download and install invocations before backend state updates arrive', async () => {
    let resolveDownload!: () => void
    let resolveInstall!: () => void
    const downloadSpy = vi.spyOn(updateApi, 'download').mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveDownload = resolve
        }),
    )
    const installSpy = vi.spyOn(updateApi, 'install').mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveInstall = resolve
        }),
    )

    const store = useUpdateStore()
    const noticeStore = useNoticeStore()
    store.applyState({
      revision: 1,
      phase: 'available',
      info: sampleInfo,
      progress: null,
      error: '',
    })

    const firstDownload = store.download()
    const secondDownload = store.download()
    resolveDownload()
    await Promise.all([firstDownload, secondDownload])
    expect(downloadSpy).toHaveBeenCalledTimes(1)

    store.applyState({
      revision: 2,
      phase: 'ready',
      info: sampleInfo,
      progress: null,
      error: '',
    })
    const firstInstall = store.install()
    const secondInstall = store.install()
    resolveInstall()
    await Promise.all([firstInstall, secondInstall])
    expect(installSpy).toHaveBeenCalledTimes(1)
    expect(noticeStore.items).toHaveLength(0)
  })

  it('handles cancel silently, surfaces elevation cancellation warning, and returns openRelease outcome', async () => {
    vi.spyOn(updateApi, 'download').mockRejectedValueOnce(new Error('已取消下载更新'))
    vi.spyOn(updateApi, 'cancel').mockResolvedValue(true)
    vi.spyOn(updateApi, 'install').mockRejectedValueOnce(new Error('已取消管理员授权，更新未安装'))
    const openUrlSpy = vi.spyOn(updateApi, 'openReleaseUrl').mockResolvedValueOnce()

    const store = useUpdateStore()
    const noticeStore = useNoticeStore()
    store.applyState({
      revision: 1,
      phase: 'available',
      info: sampleInfo,
      progress: null,
      error: '',
    })

    await store.download()
    expect(noticeStore.items).toHaveLength(0)

    store.applyState({ revision: 2, phase: 'ready', info: sampleInfo, progress: null, error: '' })
    await store.install()
    expect(noticeStore.items).toHaveLength(1)
    expect(noticeStore.items[0]).toMatchObject({
      tone: 'warning',
      title: '已取消管理员授权',
      message: '更新未安装',
    })

    await expect(store.openRelease(sampleInfo.releaseUrl)).resolves.toBe(true)
    expect(openUrlSpy).toHaveBeenCalledWith(sampleInfo.releaseUrl)

    openUrlSpy.mockRejectedValueOnce(new Error('blocked'))
    await expect(store.openRelease(sampleInfo.releaseUrl)).resolves.toBe(false)
    expect(noticeStore.items[noticeStore.items.length - 1]?.tone).toBe('danger')
  })

  it('preserves newer state snapshots received while check is in flight', async () => {
    let resolveCheck!: (info: UpdateInfo) => void
    vi.spyOn(updateApi, 'check').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveCheck = resolve
        }),
    )
    vi.spyOn(updateApi, 'getState').mockResolvedValue({
      revision: 3,
      phase: 'available',
      info: sampleInfo,
      progress: null,
      error: '',
    })

    const store = useUpdateStore()
    const pending = store.check()
    store.applyState({
      revision: 4,
      phase: 'available',
      info: { ...sampleInfo, latestVersion: '1.3.0' },
      progress: null,
      error: '',
    })
    resolveCheck(sampleInfo)
    await pending

    expect(store.latestVersion).toBe('1.3.0')
  })
})
