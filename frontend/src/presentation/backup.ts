import type { BackupImportResult, BackupInspectResult } from '@/types/backup'
import { formatErrorMessage } from './error'

export const BACKUP_PASSPHRASE_MIN_CHARS = 8
export const BACKUP_PASSPHRASE_MAX_CHARS = 256

export function isBackupPassphraseError(err: unknown): boolean {
  const message = formatErrorMessage(err, '')
  return (
    message.includes('备份口令') ||
    message.includes('口令不正确') ||
    message.includes('请输入备份口令')
  )
}

export function isBackupPickerCancelledError(err: unknown): boolean {
  const message = formatErrorMessage(err, '').toLowerCase()
  return message.includes('cancelled') || message.includes('canceled') || message.includes('已取消')
}

export function extractBackupFileName(filePath: string): string {
  const normalized = filePath.trim().replaceAll('\\', '/')
  if (!normalized) return ''
  const idx = normalized.lastIndexOf('/')
  return idx >= 0 ? normalized.slice(idx + 1) : normalized
}

export function formatBackupExportedAt(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const parsed = new Date(trimmed)
  if (Number.isNaN(parsed.getTime())) return trimmed
  return parsed.toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}

export function formatBackupInspectStats(summary: BackupInspectResult): string {
  const parts: string[] = [`${summary.profileCount} 个连接`]
  if (summary.hasSettings) {
    parts.push('含应用设置')
  }
  if (summary.hasEncryptedSecrets && summary.encryptedSecretCount > 0) {
    parts.push(`${summary.encryptedSecretCount} 个加密密码`)
  }
  return parts.join(' · ')
}

export function formatBackupMergeDescription(summary: BackupInspectResult): string {
  if (summary.profileCount === 0) {
    return summary.hasSettings ? '备份不含连接，合并模式不改动设置。' : '该备份为空，无需导入。'
  }
  if (summary.newProfileCount === 0) {
    return '备份中的连接均已存在，无需合并。'
  }
  const keep = summary.hasSettings ? '现有连接与设置' : '现有连接'
  const skip = summary.skippedProfileCount > 0 ? `，跳过 ${summary.skippedProfileCount} 个已有` : ''
  return `保留${keep}，新增 ${summary.newProfileCount} 个连接${skip}。`
}

export function formatBackupReplaceDescription(
  summary: BackupInspectResult,
  activeVpnName?: string,
): string {
  const action =
    summary.profileCount === 0
      ? `清空现有 ${summary.localProfileCount} 个连接${summary.hasSettings ? '并覆盖设置' : ''}`
      : `覆盖现有 ${summary.localProfileCount} 个连接${summary.hasSettings ? '与设置' : ''}`
  if (activeVpnName) {
    return `先断开「${activeVpnName}」，再${action}，无法撤销。`
  }
  return `${action}，无法撤销。`
}

export function formatBackupImportConfirmLabel(opts: {
  busy: boolean
  hasLocalProfiles: boolean
  isDestructiveReplace: boolean
  willDisconnectActiveVpn: boolean
}): string {
  if (opts.busy) {
    return opts.willDisconnectActiveVpn ? '正在断开并替换…' : '正在导入…'
  }
  if (opts.willDisconnectActiveVpn) return '断开并替换'
  if (opts.isDestructiveReplace) return '替换导入'
  return opts.hasLocalProfiles ? '合并导入' : '导入备份'
}

export function formatBackupImportSuccess(result: BackupImportResult): {
  title: string
  message: string
} {
  const extras: string[] = []
  if (result.settingsRestored) extras.push('设置')
  if (result.secretsRestored) extras.push('密码')
  const suffix = extras.length > 0 ? `（含${extras.join('、')}）` : ''

  if (result.mode === 'merge') {
    const skippedPart = result.skippedCount > 0 ? `，跳过 ${result.skippedCount} 个已有` : ''
    return {
      title: '已合并备份',
      message: `新增 ${result.importedCount} 个连接${skippedPart}${suffix}`,
    }
  }

  if (result.importedCount === 0) {
    const body = result.settingsRestored ? '恢复应用设置' : '清空连接'
    return {
      title: '已导入备份',
      message: result.disconnectedActiveVpn ? `已断开原连接，${body}` : `已${body}`,
    }
  }

  const prefix = result.disconnectedActiveVpn ? '已断开原连接，恢复' : '已恢复'
  return {
    title: '已导入备份',
    message: `${prefix} ${result.importedCount} 个连接${suffix}`,
  }
}
