export interface UpdateInfo {
  currentVersion: string
  latestVersion: string
  hasUpdate: boolean
  releaseUrl: string
  assetName: string
  assetUrl: string
  assetSize: number
  assetSha256: string
  canSelfUpdate: boolean
}

export type UpdatePhase =
  | 'idle'
  | 'checking'
  | 'upToDate'
  | 'failed'
  | 'available'
  | 'downloading'
  | 'verifying'
  | 'ready'
  | 'installing'

export interface UpdateProgress {
  stage: string
  downloadedBytes: number
  totalBytes: number
  percent: number
  message: string
}

export interface UpdateState {
  revision: number
  phase: UpdatePhase
  info: UpdateInfo | null
  progress: UpdateProgress | null
  error: string
}
