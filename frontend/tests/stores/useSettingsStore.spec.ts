import { describe, expect, it, vi } from 'vite-plus/test'
import { profileApi } from '@/api/profile'
import { useAppearanceStore } from '@/stores/useAppearanceStore'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useSettingsStore } from '@/stores/useSettingsStore'

describe('useSettingsStore', () => {
  it('loads settings from backend and syncs appearance theme', async () => {
    vi.spyOn(profileApi, 'getSettings').mockResolvedValue({
      revision: 1,
      theme: 'dark',
      autoCheckUpdate: false,
      skippedUpdateVersion: '1.2.0',
    })

    const appearanceStore = useAppearanceStore()
    const settingsStore = useSettingsStore()
    const loaded = await settingsStore.loadSettings()

    expect(loaded).toEqual({
      revision: 1,
      theme: 'dark',
      autoCheckUpdate: false,
      skippedUpdateVersion: '1.2.0',
    })
    expect(settingsStore.loaded).toBe(true)
    expect(appearanceStore.theme).toBe('dark')
  })

  it('applies optimistic updates serially, reports toggle feedback, and rolls back on failure', async () => {
    const saveSpy = vi
      .spyOn(profileApi, 'saveSettings')
      .mockResolvedValueOnce({
        revision: 1,
        theme: 'light',
        autoCheckUpdate: true,
        skippedUpdateVersion: '',
      })
      .mockResolvedValueOnce({
        revision: 2,
        theme: 'light',
        autoCheckUpdate: false,
        skippedUpdateVersion: '',
      })
      .mockRejectedValueOnce(new Error('disk full'))

    const appearanceStore = useAppearanceStore()
    const noticeStore = useNoticeStore()
    const settingsStore = useSettingsStore()

    const themeOk = await settingsStore.saveSettings({ theme: 'light' })
    expect(themeOk).toBe(true)
    expect(settingsStore.settings.theme).toBe('light')
    expect(appearanceStore.theme).toBe('light')
    expect(noticeStore.items).toHaveLength(0)

    const toggleOk = await settingsStore.saveSettings({ autoCheckUpdate: false })
    expect(toggleOk).toBe(true)
    expect(settingsStore.settings.autoCheckUpdate).toBe(false)
    expect(noticeStore.items).toHaveLength(1)
    expect(noticeStore.items[0]).toMatchObject({
      tone: 'success',
      title: '已关闭自动检查更新',
      replaceKey: 'setting:autoCheckUpdate',
    })

    const failed = await settingsStore.saveSettings({ theme: 'dark' })
    expect(failed).toBe(false)
    expect(settingsStore.settings.theme).toBe('light')
    expect(appearanceStore.theme).toBe('light')
    expect(saveSpy).toHaveBeenCalledTimes(3)
    expect(noticeStore.items.some((item) => item.tone === 'danger')).toBe(true)
  })

  it('ignores a stale loadSettings response when a newer saveSettings occurred in flight', async () => {
    let resolveLoad!: (value: Awaited<ReturnType<typeof profileApi.getSettings>>) => void
    vi.spyOn(profileApi, 'getSettings').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveLoad = resolve
        }),
    )
    vi.spyOn(profileApi, 'saveSettings').mockResolvedValue({
      revision: 1,
      theme: 'dark',
      autoCheckUpdate: true,
      skippedUpdateVersion: '',
    })

    const appearanceStore = useAppearanceStore()
    const settingsStore = useSettingsStore()

    const loadPromise = settingsStore.loadSettings()
    await settingsStore.saveSettings({ theme: 'dark' })
    expect(settingsStore.settings.theme).toBe('dark')

    resolveLoad({ revision: 0, theme: 'system', autoCheckUpdate: true, skippedUpdateVersion: '' })
    await loadPromise

    expect(settingsStore.settings.theme).toBe('dark')
    expect(appearanceStore.theme).toBe('dark')
  })

  it('syncs cross-window settings:changed events into theme and skippedUpdateVersion', () => {
    const sub: { emit?: (settings: Awaited<ReturnType<typeof profileApi.getSettings>>) => void } =
      {}
    vi.spyOn(profileApi, 'subscribeSettings').mockImplementation((listener) => {
      sub.emit = listener
      return () => {
        sub.emit = undefined
      }
    })

    const appearanceStore = useAppearanceStore()
    const settingsStore = useSettingsStore()
    settingsStore.startWatching()

    sub.emit?.({
      revision: 1,
      theme: 'dark',
      autoCheckUpdate: false,
      skippedUpdateVersion: '1.2.0',
    })
    expect(settingsStore.settings).toEqual({
      revision: 1,
      theme: 'dark',
      autoCheckUpdate: false,
      skippedUpdateVersion: '1.2.0',
    })
    expect(appearanceStore.theme).toBe('dark')

    settingsStore.stopWatching()
  })

  it('preserves newer cross-window settings received while loading', async () => {
    type Snapshot = Awaited<ReturnType<typeof profileApi.getSettings>>
    let resolveRead!: (value: Snapshot) => void
    let publish!: (value: Snapshot) => void
    vi.spyOn(profileApi, 'getSettings').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveRead = resolve
        }),
    )
    vi.spyOn(profileApi, 'subscribeSettings').mockImplementation((listener) => {
      publish = listener
      return () => {}
    })

    const store = useSettingsStore()
    store.startWatching()
    const pending = store.loadSettings()
    publish({ revision: 2, theme: 'dark', autoCheckUpdate: true, skippedUpdateVersion: '1.2.0' })
    resolveRead({ revision: 1, theme: 'light', autoCheckUpdate: true, skippedUpdateVersion: '' })
    await pending
    store.stopWatching()

    expect(store.settings.skippedUpdateVersion).toBe('1.2.0')
    expect(store.settings.theme).toBe('dark')
  })
})
