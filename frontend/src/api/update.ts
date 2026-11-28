import type { UpdateInfo, UpdateState } from '@/types/update'
import { isTrustedReleaseUrl } from '@/validate/update'
import { UpdateState as EVENT_UPDATE_STATE } from '@bindings/events/index.js'
import * as UpdateAPI from '@bindings/tunnelkit/internal/api/updateapi.js'
import type * as updateModels from '@bindings/tunnelkit/internal/update/models.js'
import { Browser, Events } from '@wailsio/runtime'
import { mapUpdateInfoFromDto, mapUpdateStateFromDto } from './mappers'

export { EVENT_UPDATE_STATE }

export const updateApi = {
  async getState(): Promise<UpdateState> {
    const dto = await UpdateAPI.State()
    return mapUpdateStateFromDto(dto)
  },

  async openWindow(): Promise<void> {
    await UpdateAPI.OpenWindow()
  },

  async check(): Promise<UpdateInfo> {
    const dto = await UpdateAPI.Check()
    return mapUpdateInfoFromDto(dto)
  },

  async download(): Promise<void> {
    await UpdateAPI.Download()
  },

  async cancel(): Promise<boolean> {
    return await UpdateAPI.Cancel()
  },

  async install(): Promise<void> {
    await UpdateAPI.Install()
  },

  async openReleaseUrl(url: string): Promise<void> {
    if (!isTrustedReleaseUrl(url)) {
      throw new Error('仅允许打开官方 GitHub 发布页链接')
    }
    await Browser.OpenURL(url)
  },

  subscribeState(listener: (state: UpdateState) => void): () => void {
    return Events.On(EVENT_UPDATE_STATE, (event: { data?: updateModels.State | null }) => {
      listener(mapUpdateStateFromDto(event.data))
    })
  },
}
