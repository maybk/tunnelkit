import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { describe, expect, it, vi } from 'vite-plus/test'
import { useAppBootstrap } from '@/composables/useAppBootstrap'
import { useDesktopWindowStore } from '@/stores/useDesktopWindowStore'
import { useProfilesStore } from '@/stores/useProfilesStore'
import { useSettingsStore } from '@/stores/useSettingsStore'
import { useSystemStore } from '@/stores/useSystemStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'
import { createTestProfile } from '../fixtures/profiles'

describe('app bootstrap failure isolation and update state subscription', () => {
  it('loads saved profiles even if reading VPN state fails, and subscribes/unsubscribes update state', async () => {
    const vpn = useVpnStore()
    const profiles = useProfilesStore()
    const settings = useSettingsStore()
    const system = useSystemStore()
    const update = useUpdateStore()

    vi.spyOn(useDesktopWindowStore(), 'startWatching').mockImplementation(() => {})
    vi.spyOn(vpn, 'loadState').mockRejectedValue(new Error('IPC unavailable'))
    vi.spyOn(system, 'loadSystemInfo').mockResolvedValue(null)
    vi.spyOn(settings, 'loadSettings').mockResolvedValue({
      revision: 0,
      theme: 'system',
      autoCheckUpdate: true,
      skippedUpdateVersion: '',
    })
    const startUpdateWatch = vi.spyOn(update, 'startWatching').mockImplementation(() => {})
    const stopUpdateWatch = vi.spyOn(update, 'stopWatching').mockImplementation(() => {})
    const loadUpdateState = vi.spyOn(update, 'loadState').mockResolvedValue(update.state)
    const checkSpy = vi.spyOn(update, 'check')
    const loadProfiles = vi.spyOn(profiles, 'loadProfiles').mockImplementation(async () => {
      profiles.profiles = [createTestProfile()]
      profiles.selectProfile('profile-1')
      return profiles.profiles
    })

    const wrapper = mount(defineComponent({ setup: useAppBootstrap, template: '<div />' }))
    await flushPromises()

    expect(loadProfiles).toHaveBeenCalledOnce()
    expect(profiles.selectedProfile?.name).toBe('总部网关')
    expect(startUpdateWatch).toHaveBeenCalledOnce()
    expect(loadUpdateState).toHaveBeenCalledOnce()
    expect(checkSpy).not.toHaveBeenCalled()

    wrapper.unmount()
    expect(stopUpdateWatch).toHaveBeenCalledOnce()
  })
})
