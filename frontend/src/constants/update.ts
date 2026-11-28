import type { UpdatePhase } from '@/types/update'

export const UPDATE_PHASES = [
  'idle',
  'checking',
  'upToDate',
  'failed',
  'available',
  'downloading',
  'verifying',
  'ready',
  'installing',
] as const satisfies readonly UpdatePhase[]

export const UP_TO_DATE_FEEDBACK_MS = 2500
