import type {
  BackupExportOptions,
  BackupImportMode,
  BackupImportOptions,
  BackupImportResult,
  BackupInspectResult,
} from '@/types/backup'
import * as ProfileAPI from '@bindings/tunnelkit/internal/api/profileapi.js'
import * as profileModels from '@bindings/tunnelkit/internal/profile/models.js'
import { Dialogs } from '@wailsio/runtime'
import { mapProfileFromDto, mapSettingsFromDto } from './mappers'

const BACKUP_FILE_FILTERS = [{ DisplayName: 'TunnelKit 备份 (*.zip)', Pattern: '*.zip' }]

function buildDefaultBackupFilename(now: Date = new Date()): string {
  const year = String(now.getFullYear())
  const month = String(now.getMonth() + 1).padStart(2, '0')
  const day = String(now.getDate()).padStart(2, '0')
  return `tunnelkit-backup-${year}${month}${day}.zip`
}

function normalizeImportMode(raw?: string): BackupImportMode {
  return raw === 'replace' ? 'replace' : 'merge'
}

function mapImportModeToDto(mode: BackupImportMode): profileModels.BackupImportMode {
  return mode === 'replace'
    ? profileModels.BackupImportMode.BackupImportModeReplace
    : profileModels.BackupImportMode.BackupImportModeMerge
}

function mapInspectResultFromDto(
  dto: Partial<profileModels.BackupInspectResult> | null | undefined,
): BackupInspectResult {
  return {
    filePath: dto?.filePath ?? '',
    fileName: dto?.fileName ?? '',
    exportedAt: dto?.exportedAt ?? '',
    profileCount: Number(dto?.profileCount ?? 0),
    localProfileCount: Number(dto?.localProfileCount ?? 0),
    newProfileCount: Number(dto?.newProfileCount ?? 0),
    skippedProfileCount: Number(dto?.skippedProfileCount ?? 0),
    hasSettings: Boolean(dto?.hasSettings),
    hasEncryptedSecrets: Boolean(dto?.hasEncryptedSecrets),
    encryptedSecretCount: Number(dto?.encryptedSecretCount ?? 0),
  }
}

function mapImportResultFromDto(
  dto: Partial<profileModels.BackupImportResult> | null | undefined,
): BackupImportResult {
  return {
    profiles: Array.isArray(dto?.profiles)
      ? dto.profiles.map((item) => mapProfileFromDto(item))
      : [],
    settings: mapSettingsFromDto(dto?.settings),
    mode: normalizeImportMode(dto?.mode),
    importedCount: Number(dto?.importedCount ?? 0),
    skippedCount: Number(dto?.skippedCount ?? 0),
    secretsRestored: Boolean(dto?.secretsRestored),
    settingsRestored: Boolean(dto?.settingsRestored),
    disconnectedActiveVpn: Boolean(dto?.disconnectedActiveVpn),
  }
}

export const backupApi = {
  async pickSavePath(): Promise<string> {
    const selected = await Dialogs.SaveFile({
      Title: '保存备份文件',
      Message: '保存备份文件',
      Filename: buildDefaultBackupFilename(),
      CanCreateDirectories: true,
      Filters: BACKUP_FILE_FILTERS,
    })
    return typeof selected === 'string' ? selected.trim() : ''
  },

  async pickOpenPath(): Promise<string> {
    const selected = await Dialogs.OpenFile({
      Title: '选择备份文件',
      Message: '选择备份文件',
      CanChooseFiles: true,
      CanChooseDirectories: false,
      AllowsMultipleSelection: false,
      ResolvesAliases: true,
      Filters: BACKUP_FILE_FILTERS,
    })
    return typeof selected === 'string' ? selected.trim() : ''
  },

  async exportArchive(destPath: string, opts: BackupExportOptions): Promise<string> {
    const dto = new profileModels.BackupExportOptions({
      includeSecrets: Boolean(opts.includeSecrets),
      passphrase: opts.includeSecrets ? (opts.passphrase ?? '') : '',
    })
    return ProfileAPI.ExportBackupArchive(destPath, dto)
  },

  async inspectArchive(srcPath: string): Promise<BackupInspectResult> {
    const dto = await ProfileAPI.InspectBackupArchive(srcPath)
    return mapInspectResultFromDto(dto)
  },

  async importArchive(srcPath: string, opts: BackupImportOptions): Promise<BackupImportResult> {
    const dto = new profileModels.BackupImportOptions({
      mode: mapImportModeToDto(opts.mode),
      restoreSecrets: Boolean(opts.restoreSecrets),
      passphrase: opts.restoreSecrets ? (opts.passphrase ?? '') : '',
    })
    const result = await ProfileAPI.ImportBackupArchive(srcPath, dto)
    return mapImportResultFromDto(result)
  },
}
