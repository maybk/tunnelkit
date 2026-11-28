import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it, vi } from 'vite-plus/test'
import { profileApi } from '@/api/profile'
import { useProfilesStore } from '@/stores/useProfilesStore'
import { useSystemStore } from '@/stores/useSystemStore'
import WorkspaceView from '@/views/WorkspaceView.vue'
import { createTestProfile } from '../fixtures/profiles'

describe('WorkspaceView component', () => {
  it('renders EmptyState, helper missing warning, and workbench in WorkspaceView', async () => {
    vi.spyOn(profileApi, 'list').mockResolvedValue([createTestProfile()])

    const systemStore = useSystemStore()
    systemStore.systemInfo = {
      appVersion: '0.3.2',
      platform: 'darwin',
      helperReady: false,
      helperPath: '',
      dataDir: '',
    }

    const wrapperEmpty = mount(WorkspaceView)
    expect(wrapperEmpty.text()).toContain('添加第一个 VPN 连接')
    expect(wrapperEmpty.find('[data-testid="helper-missing-banner"]').exists()).toBe(true)

    const profilesStore = useProfilesStore()
    await profilesStore.loadProfiles()
    profilesStore.setActiveTab('config')
    await nextTick()

    const wrapperWithProfile = mount(WorkspaceView)
    expect(wrapperWithProfile.get('[data-testid="hero-status-title"]').text()).toBe('未连接')
    expect(wrapperWithProfile.text()).toContain('vpn.example.com:443')

    const nameInput = wrapperWithProfile.find('[data-testid="profile-name-input"]')
    await nameInput.setValue('未保存草稿')
    profilesStore.setActiveTab('status')
    await nextTick()
    profilesStore.setActiveTab('config')
    await nextTick()
    expect(
      wrapperWithProfile.find<HTMLInputElement>('[data-testid="profile-name-input"]').element.value,
    ).toBe('未保存草稿')

    wrapperEmpty.unmount()
    wrapperWithProfile.unmount()
  })
})
