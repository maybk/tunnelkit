import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { backupApi } from '@/api/backup'
import {
  extractBackupFileName,
  formatBackupImportSuccess,
  isBackupPassphraseError,
  isBackupPickerCancelledError,
} from '@/presentation/backup'
import { formatErrorMessage } from '@/presentation/error'
import { useNoticeStore } from '@/stores/useNoticeStore'
import { useProfilesStore } from '@/stores/useProfilesStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'
import type { BackupExportOptions, BackupImportOptions, BackupInspectResult } from '@/types/backup'

const BACKUP_NOTICE_KEY = 'settings:backup'

type ExportPhase = 'idle' | 'picking' | 'exporting'
type ImportPhase = 'idle' | 'picking' | 'inspecting' | 'importing'

export const useBackupStore = defineStore('backup', () => {
  const profilesStore = useProfilesStore()
  const settingsStore = useSettingsStore()
  const vpnStore = useVpnStore()
  const updateStore = useUpdateStore()
  const noticeStore = useNoticeStore()

  const exportDialogOpen = ref(false)
  const importDialogOpen = ref(false)
  const exportPhase = ref<ExportPhase>('idle')
  const importPhase = ref<ImportPhase>('idle')
  const importSummary = ref<BackupInspectResult | null>(null)
  const importPassphraseError = ref('')

  const exporting = computed(() => exportPhase.value === 'exporting')
  const exportBusy = computed(() => exportPhase.value !== 'idle')
  const inspecting = computed(() => importPhase.value === 'inspecting')
  const importing = computed(() => importPhase.value === 'importing')
  const importTriggerBusy = computed(() => importPhase.value !== 'idle')

  watch(importDialogOpen, (open) => {
    if (!open) {
      importPassphraseError.value = ''
    }
  })

  const savedPasswordCount = computed(
    () => profilesStore.profiles.filter((item) => item.hasPassword).length,
  )

  const activeVpnName = computed(() => {
    if (vpnStore.state.status !== 'disconnected' || vpnStore.busyAction) {
      return vpnStore.state.profileName || '当前连接'
    }
    return ''
  })

  const updateBlockedReason = computed(() =>
    updateStore.isLocked ? '正在更新应用，请稍后再导入' : '',
  )

  const openExportDialog = () => {
    if (exportBusy.value) return
    exportDialogOpen.value = true
  }

  const executeExport = async (opts: BackupExportOptions): Promise<boolean> => {
    if (exportBusy.value) return false
    exportPhase.value = 'picking'
    let destPath = ''
    try {
      destPath = await backupApi.pickSavePath()
    } catch (err) {
      if (!isBackupPickerCancelledError(err)) {
        noticeStore.showError(err, '打开保存对话框失败', { replaceKey: BACKUP_NOTICE_KEY })
      }
      exportPhase.value = 'idle'
      return false
    }
    if (!destPath) {
      exportPhase.value = 'idle'
      return false
    }

    exportPhase.value = 'exporting'
    try {
      const savedPath = await backupApi.exportArchive(destPath, opts)
      exportDialogOpen.value = false
      const fileName = extractBackupFileName(savedPath)
      noticeStore.showSuccess('已导出备份', fileName ? `已保存至 ${fileName}` : undefined, {
        replaceKey: BACKUP_NOTICE_KEY,
      })
      return true
    } catch (err) {
      noticeStore.showError(err, '导出备份失败', { replaceKey: BACKUP_NOTICE_KEY })
      return false
    } finally {
      exportPhase.value = 'idle'
    }
  }

  const pickAndInspectBackup = async (): Promise<boolean> => {
    if (importTriggerBusy.value) return false
    if (updateBlockedReason.value) {
      noticeStore.showWarning(updateBlockedReason.value, undefined, {
        replaceKey: BACKUP_NOTICE_KEY,
      })
      return false
    }
    importPhase.value = 'picking'
    let srcPath = ''
    try {
      srcPath = await backupApi.pickOpenPath()
    } catch (err) {
      if (!isBackupPickerCancelledError(err)) {
        noticeStore.showError(err, '打开文件对话框失败', { replaceKey: BACKUP_NOTICE_KEY })
      }
      importPhase.value = 'idle'
      return false
    }
    if (!srcPath) {
      importPhase.value = 'idle'
      return false
    }

    importPhase.value = 'inspecting'
    importPassphraseError.value = ''
    try {
      importSummary.value = await backupApi.inspectArchive(srcPath)
      importDialogOpen.value = true
      return true
    } catch (err) {
      noticeStore.showError(err, '无法读取备份文件', { replaceKey: BACKUP_NOTICE_KEY })
      return false
    } finally {
      importPhase.value = 'idle'
    }
  }

  const executeImport = async (opts: BackupImportOptions): Promise<boolean> => {
    const summary = importSummary.value
    if (importTriggerBusy.value || !summary || updateBlockedReason.value) return false

    importPhase.value = 'importing'
    importPassphraseError.value = ''
    try {
      const result = await backupApi.importArchive(summary.filePath, opts)
      if (result.settingsRestored) {
        settingsStore.applyRemoteSettings(result.settings)
      }
      await profilesStore.loadProfiles()
      if (result.disconnectedActiveVpn) {
        void vpnStore.loadState().catch(() => {})
      }
      importDialogOpen.value = false
      const notice = formatBackupImportSuccess(result)
      noticeStore.showSuccess(notice.title, notice.message, { replaceKey: BACKUP_NOTICE_KEY })
      return true
    } catch (err) {
      if (opts.restoreSecrets && isBackupPassphraseError(err)) {
        importPassphraseError.value = formatErrorMessage(err, '口令不正确，请重新输入')
      } else {
        noticeStore.showError(err, '导入备份失败', { replaceKey: BACKUP_NOTICE_KEY })
      }
      return false
    } finally {
      importPhase.value = 'idle'
    }
  }

  const clearImportPassphraseError = () => {
    importPassphraseError.value = ''
  }

  return {
    exportDialogOpen,
    importDialogOpen,
    exporting,
    exportBusy,
    inspecting,
    importing,
    importTriggerBusy,
    importSummary,
    importPassphraseError,
    savedPasswordCount,
    activeVpnName,
    updateBlockedReason,
    openExportDialog,
    executeExport,
    pickAndInspectBackup,
    executeImport,
    clearImportPassphraseError,
  }
})
