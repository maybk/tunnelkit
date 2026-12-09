import type { Tone } from '@/constants/tone'
import { VPN_PHASE_LABELS, VPN_STATUS_META, type StatusMeta } from '@/constants/vpn'
import { isTransitionStatus, resolveViewingStatus } from '@/domain/vpn'
import type { Profile } from '@/types/profile'
import type { ConnectionStatus, VpnError, VpnPendingAction, VpnState } from '@/types/vpn'
import { formatEndpoint } from '@/utils/network'

export type VpnHeroIconKind = 'connected' | 'loading' | 'error' | 'idle'
export type VpnHeroActionIconKind = 'power' | 'switch' | 'loading'
export type VpnHeroActionVariant = 'default' | 'destructive' | 'outline'

export interface VpnHeroActionView {
  label: string
  variant: VpnHeroActionVariant
  iconKind: VpnHeroActionIconKind
  disabled: boolean
  loading: boolean
}

export interface VpnHeroView {
  tone: Tone
  title: string
  iconKind: VpnHeroIconKind
  error: VpnError | null
  action: VpnHeroActionView
}

export interface VpnHeroSource {
  profileId: string
  state: VpnState
  busy?: boolean
  pendingAction?: VpnPendingAction | null
  canceling?: boolean
  disconnectFeedback?: boolean
}

export function getStatusMeta(status?: ConnectionStatus): StatusMeta {
  return VPN_STATUS_META[status ?? 'disconnected'] ?? VPN_STATUS_META.disconnected
}

export function getViewingStatusMeta(state: VpnState, viewingProfileId?: string): StatusMeta {
  const status = resolveViewingStatus(state, viewingProfileId)
  const meta = getStatusMeta(status)
  if (status === 'connecting')
    return { ...meta, label: VPN_PHASE_LABELS[state.phase] || meta.label }
  if (
    status === 'disconnected' &&
    viewingProfileId &&
    state.profileId === viewingProfileId &&
    state.error?.message
  ) {
    return { ...meta, tone: 'danger' }
  }
  return meta
}

function resolveHeroIconKind(viewingStatus: ConnectionStatus, tone: Tone): VpnHeroIconKind {
  switch (viewingStatus) {
    case 'connected':
      return 'connected'
    case 'connecting':
    case 'disconnecting':
      return 'loading'
    default:
      return tone === 'danger' ? 'error' : 'idle'
  }
}

function resolveHeroAction(params: {
  viewingStatus: ConnectionStatus
  globalStatus: ConnectionStatus
  isDisconnecting: boolean
  isOtherActive: boolean
  isConnectPending: boolean
  busy: boolean
  canceling: boolean
}): VpnHeroActionView {
  const {
    viewingStatus,
    globalStatus,
    isDisconnecting,
    isOtherActive,
    isConnectPending,
    busy,
    canceling,
  } = params

  if (isDisconnecting) {
    return {
      label: '断开中…',
      variant: 'destructive',
      iconKind: 'loading',
      disabled: true,
      loading: true,
    }
  }

  switch (viewingStatus) {
    case 'connected':
      return {
        label: '断开',
        variant: 'destructive',
        iconKind: 'power',
        disabled: busy,
        loading: false,
      }
    case 'connecting':
      return {
        label: canceling ? '取消中…' : '取消',
        variant: 'outline',
        iconKind: 'loading',
        disabled: canceling,
        loading: true,
      }
    default:
      if (isOtherActive) {
        return {
          label: '切换',
          variant: 'default',
          iconKind: isConnectPending ? 'loading' : 'switch',
          disabled: busy || isTransitionStatus(globalStatus),
          loading: isConnectPending,
        }
      }
      return {
        label: '连接',
        variant: 'default',
        iconKind: isConnectPending ? 'loading' : 'power',
        disabled: busy,
        loading: isConnectPending,
      }
  }
}

export function resolveVpnHeroView(source: VpnHeroSource): VpnHeroView {
  const {
    profileId,
    state,
    busy = false,
    pendingAction = null,
    canceling = false,
    disconnectFeedback = false,
  } = source

  const isCurrentProfile = Boolean(state.profileId && state.profileId === profileId)
  const viewingStatus = resolveViewingStatus(state, profileId)
  const statusMeta = getViewingStatusMeta(state, profileId)
  const tone: Tone = statusMeta.tone === 'neutral' ? 'brand' : statusMeta.tone
  const pendingKind = pendingAction?.profileId === profileId ? pendingAction.kind : null
  const isDisconnecting =
    state.status === 'disconnecting' ||
    disconnectFeedback ||
    (pendingKind === 'disconnect' && viewingStatus === 'connected')

  return {
    tone,
    title: statusMeta.label,
    iconKind: resolveHeroIconKind(viewingStatus, tone),
    error:
      isCurrentProfile && state.status === 'disconnected' && state.error?.message
        ? state.error
        : null,
    action: resolveHeroAction({
      viewingStatus,
      globalStatus: state.status,
      isDisconnecting,
      isOtherActive: state.status !== 'disconnected' && !isCurrentProfile,
      isConnectPending: pendingKind === 'connect',
      busy,
      canceling,
    }),
  }
}

export function describeVpnPhase(state: VpnState, selectedProfile?: Profile | null): string {
  const isViewingActive = Boolean(
    selectedProfile && state.profileId && state.profileId === selectedProfile.id,
  )

  if (isViewingActive) {
    if (state.status === 'connected') {
      const ip = state.info?.localIp
      return ip ? `隧道已就绪 · 内网地址 ${ip}` : '安全隧道已建立，正在承载加密流量'
    }
    if (state.status === 'connecting' || state.status === 'disconnecting') {
      return VPN_PHASE_LABELS[state.phase] || '正在处理连接请求…'
    }
    if (state.error?.message) {
      return state.error.message
    }
  }

  if (state.status !== 'disconnected' && state.profileName && !isViewingActive) {
    return `当前「${state.profileName}」${getStatusMeta(state.status).label}`
  }

  if (selectedProfile) {
    return `目标网关 ${formatEndpoint(selectedProfile.host, selectedProfile.port)}`
  }

  return '选择或新建一个 VPN 连接以开始使用'
}
