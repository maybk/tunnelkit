import type { ThemeMode } from '@/types/appearance'

export type SettingsTabKey = 'general' | 'appearance' | 'about'

export interface AppSettings {
  revision: number
  theme: ThemeMode
  autoCheckUpdate: boolean
  skippedUpdateVersion: string
}

export interface SettingsPatch {
  theme?: ThemeMode
  autoCheckUpdate?: boolean
  skippedUpdateVersion?: string
}
