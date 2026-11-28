import type { ParsedProfileText, Profile, ProfileInput } from '@/types/profile'
import type { AppSettings, SettingsPatch } from '@/types/settings'
import { SettingsChanged as EVENT_SETTINGS_CHANGED } from '@bindings/events/index.js'
import * as ProfileAPI from '@bindings/tunnelkit/internal/api/profileapi.js'
import type * as profileModels from '@bindings/tunnelkit/internal/profile/models.js'
import { Events } from '@wailsio/runtime'
import {
  mapParsedProfileTextFromDto,
  mapProfileFromDto,
  mapProfileInputToDto,
  mapSettingsFromDto,
  mapSettingsPatchToDto,
} from './mappers'

export { EVENT_SETTINGS_CHANGED }

export const profileApi = {
  async list(): Promise<Profile[]> {
    const items = await ProfileAPI.List()
    return (items ?? []).map((item) => mapProfileFromDto(item))
  },

  async save(input: ProfileInput): Promise<Profile> {
    const saved = await ProfileAPI.Save(mapProfileInputToDto(input))
    return mapProfileFromDto(saved)
  },

  async remove(id: string): Promise<void> {
    await ProfileAPI.Delete(id)
  },

  async trustCert(id: string, sha256: string): Promise<Profile> {
    const updated = await ProfileAPI.TrustCert(id, sha256)
    return mapProfileFromDto(updated)
  },

  async formatText(input: ProfileInput, hasSavedPassword: boolean): Promise<string> {
    return ProfileAPI.FormatText(mapProfileInputToDto(input), hasSavedPassword)
  },

  async parseText(base: ProfileInput, text: string): Promise<ParsedProfileText> {
    const parsed = await ProfileAPI.ParseText(mapProfileInputToDto(base), text)
    return mapParsedProfileTextFromDto(parsed)
  },

  async getSettings(): Promise<AppSettings> {
    const dto = await ProfileAPI.GetSettings()
    return mapSettingsFromDto(dto)
  },

  async saveSettings(patch: SettingsPatch): Promise<AppSettings> {
    const saved = await ProfileAPI.SaveSettings(mapSettingsPatchToDto(patch))
    return mapSettingsFromDto(saved)
  },

  subscribeSettings(listener: (settings: AppSettings) => void): () => void {
    return Events.On(
      EVENT_SETTINGS_CHANGED,
      (event: { data?: profileModels.AppSettings | null }) => {
        listener(mapSettingsFromDto(event.data))
      },
    )
  },
}
