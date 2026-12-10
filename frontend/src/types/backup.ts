import type { Profile } from './profile'
import type { AppSettings } from './settings'

export type BackupExportMode = 'config-only' | 'with-secrets'

export type BackupImportMode = 'merge' | 'replace'

export interface BackupExportOptions {
  includeSecrets: boolean
  passphrase?: string
}

export interface BackupImportOptions {
  mode: BackupImportMode
  restoreSecrets: boolean
  passphrase?: string
}

export interface BackupInspectResult {
  filePath: string
  fileName: string
  exportedAt: string
  profileCount: number
  localProfileCount: number
  newProfileCount: number
  skippedProfileCount: number
  hasSettings: boolean
  hasEncryptedSecrets: boolean
  encryptedSecretCount: number
}

export interface BackupImportResult {
  profiles: Profile[]
  settings: AppSettings
  mode: BackupImportMode
  importedCount: number
  skippedCount: number
  secretsRestored: boolean
  settingsRestored: boolean
  disconnectedActiveVpn: boolean
}
