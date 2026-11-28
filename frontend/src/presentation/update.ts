import { isDownloadingUpdatePhase, isLockedUpdatePhase } from '@/domain/update'
import type { UpdateInfo, UpdatePhase, UpdateProgress } from '@/types/update'
import { formatBytes } from '@/utils/format'

export interface UpdateViewModel {
  title: string
  description: string
  metaText: string
  progressPercent: number
  isIndeterminate: boolean
  isLocked: boolean
}

function resolveUpdateTitle(phase: UpdatePhase, progress: UpdateProgress | null): string {
  switch (phase) {
    case 'downloading':
      return progress?.message || '正在下载更新…'
    case 'verifying':
      return progress?.message || '正在校验更新…'
    case 'ready':
      return '可以开始安装了'
    case 'installing':
      return progress?.message || '正在安装更新…'
    default:
      return '发现新版本'
  }
}

function resolveUpdateDescription(
  phase: UpdatePhase,
  options: {
    canSelfUpdate: boolean
    vpnActive: boolean
  },
): string {
  switch (phase) {
    case 'downloading':
      return '正在下载更新安装包'
    case 'verifying':
      return '正在校验更新包完整性'
    case 'ready':
      return options.vpnActive ? '安装前将自动断开当前 VPN 并重启应用' : '更新包已通过完整性校验'
    case 'installing':
      return '正在安装更新，完成后将自动重启'
    default:
      return options.canSelfUpdate ? '发现可安装的新版本' : '请前往发布页下载安装包完成更新'
  }
}

function resolveUpdateMeta(
  phase: UpdatePhase,
  options: {
    downloadedBytes: number
    totalBytes: number
    stage?: string
    vpnActive: boolean
  },
): string {
  switch (phase) {
    case 'downloading':
      if (options.totalBytes > 0) {
        return `${formatBytes(options.downloadedBytes)} / ${formatBytes(options.totalBytes)}`
      }
      if (options.downloadedBytes > 0) {
        return `已下载 ${formatBytes(options.downloadedBytes)}`
      }
      return '正在连接更新源…'
    case 'verifying':
      return '请稍候'
    case 'ready':
      return options.vpnActive ? '将先断开当前 VPN' : ''
    case 'installing':
      return options.stage === 'restarting' ? '请稍候' : '完成后将自动重启'
    default:
      return ''
  }
}

export function getAboutUpdateActionLabel(phase: UpdatePhase, latestVersion: string): string {
  if (phase === 'installing') return '正在安装…'
  if (isDownloadingUpdatePhase(phase)) return '正在下载…'
  if (phase === 'checking') return '正在检查…'
  if (phase === 'ready' && latestVersion) return `安装 v${latestVersion}`
  return latestVersion ? `新版本 v${latestVersion}` : '查看更新'
}

export function buildUpdateViewModel(input: {
  phase: UpdatePhase
  updateInfo: UpdateInfo | null
  progress: UpdateProgress | null
  vpnActive: boolean
}): UpdateViewModel {
  const { phase, updateInfo, progress, vpnActive } = input
  const canSelfUpdate = Boolean(updateInfo?.canSelfUpdate)
  const isLocked = isLockedUpdatePhase(phase)

  const rawTotal = progress?.totalBytes || updateInfo?.assetSize || 0
  const totalBytes = Number.isFinite(rawTotal) && rawTotal > 0 ? rawTotal : 0
  const rawDownloaded = progress?.downloadedBytes ?? 0
  const downloadedBytes = Number.isFinite(rawDownloaded) && rawDownloaded > 0 ? rawDownloaded : 0

  const rawPct = progress?.percent ?? 0
  const progressPercent =
    phase === 'verifying' || phase === 'ready' || phase === 'installing'
      ? 100
      : Number.isFinite(rawPct)
        ? Math.max(0, Math.min(100, Math.round(rawPct)))
        : 0

  const isIndeterminate =
    phase === 'verifying' || phase === 'installing' || (phase === 'downloading' && totalBytes <= 0)

  return {
    title: resolveUpdateTitle(phase, progress),
    description: resolveUpdateDescription(phase, {
      canSelfUpdate,
      vpnActive,
    }),
    metaText: resolveUpdateMeta(phase, {
      downloadedBytes,
      totalBytes,
      stage: progress?.stage,
      vpnActive,
    }),
    progressPercent,
    isIndeterminate,
    isLocked,
  }
}
