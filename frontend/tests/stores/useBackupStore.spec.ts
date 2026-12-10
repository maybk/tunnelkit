import { describe, expect, it, vi } from 'vite-plus/test'
import { backupApi } from '@/api/backup'
import { profileApi } from '@/api/profile'
import { useBackupStore } from '@/stores/useBackupStore'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useProfilesStore } from '@/stores/useProfilesStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'
import { createTestProfile } from '../fixtures/profiles'

describe('useBackupStore', () => {
  it('keeps export dialog open when user cancels save picker and succeeds when saved', async () => {
    const store = useBackupStore()
    const noticeStore = useNoticeStore()
    store.openExportDialog()
    expect(store.exportDialogOpen).toBe(true)

    const pickSpy = vi.spyOn(backupApi, 'pickSavePath').mockResolvedValueOnce('')
    const exportSpy = vi.spyOn(backupApi, 'exportArchive')

    expect(await store.executeExport({ includeSecrets: true, passphrase: 'my-secret-pass' })).toBe(
      false,
    )
    expect(store.exportDialogOpen).toBe(true)
    expect(exportSpy).not.toHaveBeenCalled()

    pickSpy.mockResolvedValueOnce('/Users/alice/Downloads/tunnelkit-backup-20261210.zip')
    exportSpy.mockResolvedValueOnce('/Users/alice/Downloads/tunnelkit-backup-20261210.zip')

    expect(await store.executeExport({ includeSecrets: false })).toBe(true)
    expect(store.exportDialogOpen).toBe(false)
    expect(noticeStore.items.at(-1)?.title).toBe('已导出备份')
    expect(noticeStore.items.at(-1)?.message).toContain('tunnelkit-backup-20261210.zip')
  })

  it('allows opening backup picker while VPN is active and blocks only when updater is locked', async () => {
    const store = useBackupStore()
    const vpnStore = useVpnStore()
    const updateStore = useUpdateStore()
    const noticeStore = useNoticeStore()
    const openSpy = vi.spyOn(backupApi, 'pickOpenPath').mockResolvedValueOnce('')

    vpnStore.state = {
      revision: 1,
      status: 'connected',
      phase: 'connected',
      profileId: 'p1',
      profileName: '总部网关',
      connectedAt: '2026-12-10T00:00:00Z',
      info: null,
      stats: null,
      prompt: null,
      error: null,
    }
    expect(store.activeVpnName).toBe('总部网关')
    expect(store.updateBlockedReason).toBe('')
    await store.pickAndInspectBackup()
    expect(openSpy).toHaveBeenCalledOnce()

    updateStore.applyState({
      revision: 1,
      phase: 'installing',
      info: null,
      progress: null,
      error: '',
    })
    expect(store.updateBlockedReason).toContain('更新应用')
    expect(await store.pickAndInspectBackup()).toBe(false)
    expect(noticeStore.items.at(-1)?.title).toContain('更新应用')
  })

  it('shows inline passphrase error without duplicate toast and reloads state on import success', async () => {
    const store = useBackupStore()
    const noticeStore = useNoticeStore()
    const profilesStore = useProfilesStore()
    const settingsStore = useSettingsStore()

    const summary = {
      filePath: '/tmp/backup.zip',
      fileName: 'backup.zip',
      exportedAt: '2026-12-10T01:00:00Z',
      profileCount: 1,
      localProfileCount: 1,
      newProfileCount: 1,
      skippedProfileCount: 0,
      hasSettings: true,
      hasEncryptedSecrets: true,
      encryptedSecretCount: 1,
    }
    vi.spyOn(backupApi, 'pickOpenPath').mockResolvedValueOnce(summary.filePath)
    vi.spyOn(backupApi, 'inspectArchive').mockResolvedValueOnce(summary)

    expect(await store.pickAndInspectBackup()).toBe(true)
    expect(store.importDialogOpen).toBe(true)

    const importSpy = vi
      .spyOn(backupApi, 'importArchive')
      .mockRejectedValueOnce(new Error('备份口令不正确，请重新输入'))

    expect(
      await store.executeImport({
        mode: 'merge',
        restoreSecrets: true,
        passphrase: 'wrong-passphrase',
      }),
    ).toBe(false)
    expect(store.importPassphraseError).toBe('备份口令不正确，请重新输入')
    expect(noticeStore.items).toHaveLength(0)
    expect(store.importDialogOpen).toBe(true)

    const importedProfile = createTestProfile({ id: 'p-new', name: '新分支网关' })
    importSpy.mockResolvedValueOnce({
      profiles: [importedProfile],
      settings: {
        revision: 3,
        theme: 'dark',
        autoCheckUpdate: false,
        skippedUpdateVersion: '',
      },
      mode: 'replace',
      importedCount: 1,
      skippedCount: 0,
      secretsRestored: true,
      settingsRestored: true,
      disconnectedActiveVpn: true,
    })
    const listSpy = vi.spyOn(profileApi, 'list').mockResolvedValueOnce([importedProfile])

    expect(
      await store.executeImport({
        mode: 'replace',
        restoreSecrets: true,
        passphrase: 'correct-passphrase',
      }),
    ).toBe(true)
    expect(listSpy).toHaveBeenCalledOnce()
    expect(profilesStore.profiles).toHaveLength(1)
    expect(settingsStore.settings.theme).toBe('dark')
    expect(store.importDialogOpen).toBe(false)
    expect(noticeStore.items.at(-1)?.title).toBe('已导入备份')
    expect(noticeStore.items.at(-1)?.message).toContain('已断开原连接')
  })

  it('prevents re-entrant file pickers while native save or open dialogs are pending', async () => {
    const store = useBackupStore()

    let resolveSave!: (value: string) => void
    const savePickSpy = vi.spyOn(backupApi, 'pickSavePath').mockImplementation(
      () =>
        new Promise<string>((resolve) => {
          resolveSave = resolve
        }),
    )

    const firstExport = store.executeExport({ includeSecrets: false })
    expect(store.exportBusy).toBe(true)
    expect(store.exporting).toBe(false)
    expect(await store.executeExport({ includeSecrets: false })).toBe(false)
    expect(savePickSpy).toHaveBeenCalledOnce()

    resolveSave('')
    expect(await firstExport).toBe(false)
    expect(store.exportBusy).toBe(false)

    let resolveOpen!: (value: string) => void
    const openPickSpy = vi.spyOn(backupApi, 'pickOpenPath').mockImplementation(
      () =>
        new Promise<string>((resolve) => {
          resolveOpen = resolve
        }),
    )

    const firstPick = store.pickAndInspectBackup()
    expect(store.importTriggerBusy).toBe(true)
    expect(store.inspecting).toBe(false)
    expect(await store.pickAndInspectBackup()).toBe(false)
    expect(openPickSpy).toHaveBeenCalledOnce()

    resolveOpen('')
    expect(await firstPick).toBe(false)
    expect(store.importTriggerBusy).toBe(false)
  })
})
