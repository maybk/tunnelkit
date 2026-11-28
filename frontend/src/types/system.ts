import type { Tone } from '@/constants/tone'

export interface SystemInfo {
  appVersion: string
  platform: string
  helperReady: boolean
  helperPath: string
  dataDir: string
}

export interface NoticeItem {
  id: number
  tone: Tone
  title: string
  message?: string
  replaceKey?: string
}
