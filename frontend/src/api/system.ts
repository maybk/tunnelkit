import type { SystemInfo } from '@/types/system'
import { isTrustedRepositoryUrl } from '@/validate/update'
import * as SystemAPI from '@bindings/tunnelkit/internal/api/systemapi.js'
import { Browser } from '@wailsio/runtime'
import { mapSystemInfoFromDto } from './mappers'

export const systemApi = {
  async getInfo(): Promise<SystemInfo> {
    const dto = await SystemAPI.Info()
    return mapSystemInfoFromDto(dto)
  },

  async openRepositoryUrl(url: string): Promise<void> {
    if (!isTrustedRepositoryUrl(url)) {
      throw new Error('仅允许打开官方 GitHub 仓库链接')
    }
    await Browser.OpenURL(url)
  },
}
