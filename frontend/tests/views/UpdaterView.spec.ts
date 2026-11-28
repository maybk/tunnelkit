import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vite-plus/test'
import { profileApi } from '@/api/profile'
import { updateApi } from '@/api/update'
import { vpnApi } from '@/api/vpn'
import { desktopWindowApi } from '@/api/window'
import UpdaterLayout from '@/layouts/UpdaterLayout.vue'
import { backFromSettings, router } from '@/router'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'
import type { UpdateInfo, UpdatePhase } from '@/types/update'

const selfUpdateInfo: UpdateInfo = {
  currentVersion: '1.1.5',
  latestVersion: '1.2.0',
  hasUpdate: true,
  releaseUrl: 'https://github.com/maybk/tunnelkit/releases/tag/v1.2.0',
  canSelfUpdate: true,
  assetName: 'tunnelkit-1.2.0-darwin-arm64.dmg',
  assetUrl: 'https://github.com/maybk/tunnelkit/releases/download/v1.2.0/tunnelkit.dmg',
  assetSize: 16 * 1024 * 1024,
  assetSha256: 'abc123',
}

function stubUpdaterBootstrap(initialPhase: UpdatePhase = 'available') {
  vi.spyOn(updateApi, 'getState').mockResolvedValue({
    revision: initialPhase === 'idle' ? 0 : 1,
    phase: initialPhase,
    info: initialPhase === 'available' ? selfUpdateInfo : null,
    progress: null,
    error: '',
  })
  vi.spyOn(updateApi, 'subscribeState').mockReturnValue(() => {})
  vi.spyOn(vpnApi, 'getState').mockResolvedValue({
    revision: 1,
    status: 'disconnected',
    phase: 'disconnected',
    profileId: '',
    profileName: '',
    connectedAt: '',
    info: null,
    stats: null,
    prompt: null,
    error: null,
  })
  vi.spyOn(vpnApi, 'subscribeState').mockReturnValue(() => {})
  vi.spyOn(profileApi, 'getSettings').mockResolvedValue({
    revision: 0,
    theme: 'system',
    autoCheckUpdate: true,
    skippedUpdateVersion: '',
  })
}

describe('UpdaterLayout and UpdaterView integration', () => {
  let wrapper: VueWrapper | null = null

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders available self-update and manual download states, persists skipped version, and closes window', async () => {
    stubUpdaterBootstrap('available')
    const downloadSpy = vi.spyOn(updateApi, 'download').mockResolvedValue()
    const releaseSpy = vi.spyOn(updateApi, 'openReleaseUrl').mockResolvedValue()
    const saveSettingsSpy = vi.spyOn(profileApi, 'saveSettings').mockResolvedValue({
      revision: 1,
      theme: 'system',
      autoCheckUpdate: true,
      skippedUpdateVersion: '1.2.0',
    })
    const closeSpy = vi.spyOn(desktopWindowApi, 'close').mockResolvedValue()
    vi.spyOn(desktopWindowApi, 'platform', 'get').mockReturnValue('linux')

    await router.push('/updater')
    wrapper = mount(UpdaterLayout)
    await vi.waitFor(() => {
      expect(wrapper!.find('[data-testid="updater-view"]').exists()).toBe(true)
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="updater-layout"]').classes()).toContain('border')
    expect(wrapper.find('[data-testid="updater-drag-region"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="updater-close-btn"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('发现新版本')
    expect(wrapper.get('[data-testid="update-latest-version"]').text()).toBe('v1.2.0')

    // 支持自更新时打开「更新说明」不关闭窗口。
    await wrapper.get('[data-testid="update-release-link"]').trigger('click')
    await flushPromises()
    expect(releaseSpy).toHaveBeenCalledWith(selfUpdateInfo.releaseUrl)
    expect(closeSpy).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="update-apply-btn"]').trigger('click')
    await flushPromises()
    expect(downloadSpy).toHaveBeenCalledOnce()

    // 点击「忽略此版本」持久化失败时保留窗口展示错误提示，成功后才关闭窗口。
    saveSettingsSpy.mockRejectedValueOnce(new Error('disk full'))
    await wrapper.get('[data-testid="update-dismiss-btn"]').trigger('click')
    await flushPromises()
    expect(closeSpy).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="update-dismiss-btn"]').trigger('click')
    await flushPromises()
    expect(saveSettingsSpy).toHaveBeenLastCalledWith({ skippedUpdateVersion: '1.2.0' })
    expect(closeSpy).toHaveBeenCalledTimes(1)

    // 不可自更新时切换为「前往下载」，打开后关闭窗口。
    useUpdateStore().applyState({
      revision: 2,
      phase: 'available',
      info: { ...selfUpdateInfo, canSelfUpdate: false },
      progress: null,
      error: '',
    })
    await nextTick()
    expect(wrapper.text()).toContain('请前往发布页下载安装包完成更新')
    expect(wrapper.find('[data-testid="update-release-link"]').exists()).toBe(false)
    await wrapper.get('[data-testid="update-download-btn"]').trigger('click')
    await flushPromises()
    expect(closeSpy).toHaveBeenCalledTimes(2)
  })

  it('renders download/ready/installing phases, guards close/Escape while locked, and never renders a progress bar for idle or upToDate', async () => {
    stubUpdaterBootstrap('idle')
    const cancelSpy = vi.spyOn(updateApi, 'cancel').mockResolvedValue(true)
    const installSpy = vi.spyOn(updateApi, 'install').mockResolvedValue()
    const closeSpy = vi.spyOn(desktopWindowApi, 'close').mockResolvedValue()

    await router.push('/updater')
    wrapper = mount(UpdaterLayout)
    await vi.waitFor(() => {
      expect(wrapper!.find('[data-testid="updater-view"]').exists()).toBe(true)
    })
    await flushPromises()

    const updateStore = useUpdateStore()
    const vpnStore = useVpnStore()
    vpnStore.state.status = 'connected'

    // idle / checking 阶段不渲染假进度条，避免首帧闪现进度条弹窗。
    expect(wrapper.find('[role="progressbar"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="updater-close-btn"]').exists()).toBe(true)

    // downloading 阶段锁定：隐藏关闭按钮且 Esc 不关闭窗口。
    updateStore.applyState({
      revision: 2,
      phase: 'downloading',
      info: selfUpdateInfo,
      progress: {
        stage: 'downloading',
        downloadedBytes: 8 * 1024 * 1024,
        totalBytes: 16 * 1024 * 1024,
        percent: 50,
        message: '正在下载更新…',
      },
      error: '',
    })
    await nextTick()
    expect(wrapper.find('[data-testid="updater-close-btn"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="update-progress-meta"]').text()).toContain('8.0 MB / 16.0 MB')
    expect(wrapper.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('50')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(closeSpy).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="update-cancel-btn"]').trigger('click')
    await flushPromises()
    expect(cancelSpy).toHaveBeenCalledOnce()

    // ready 阶段解锁关闭与 Esc，仅在 VPN 连接时提示先断开。
    updateStore.applyState({
      revision: 3,
      phase: 'ready',
      info: selfUpdateInfo,
      progress: {
        stage: 'ready',
        downloadedBytes: 16 * 1024 * 1024,
        totalBytes: 16 * 1024 * 1024,
        percent: 100,
        message: '可以开始安装了',
      },
      error: '',
    })
    await nextTick()
    expect(wrapper.find('[data-testid="updater-close-btn"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('将先断开当前 VPN')

    vpnStore.state.status = 'disconnected'
    await nextTick()
    expect(wrapper.get('[data-testid="update-progress-meta"]').text()).toBe('')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(closeSpy).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="update-install-btn"]').trigger('click')
    await flushPromises()
    expect(installSpy).toHaveBeenCalledOnce()

    // installing 阶段重新锁定，不显示关闭或取消按钮。
    updateStore.applyState({
      revision: 4,
      phase: 'installing',
      info: selfUpdateInfo,
      progress: {
        stage: 'installing',
        downloadedBytes: 16 * 1024 * 1024,
        totalBytes: 16 * 1024 * 1024,
        percent: 100,
        message: '正在安装更新…',
      },
      error: '',
    })
    await nextTick()
    expect(wrapper.find('[data-testid="updater-close-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="update-cancel-btn"]').exists()).toBe(false)

    // 若外部重检确认已是最新版本，自动静默收起独立更新窗口且不渲染状态弹窗。
    updateStore.applyState({
      revision: 5,
      phase: 'upToDate',
      info: { ...selfUpdateInfo, latestVersion: '1.1.5', hasUpdate: false },
      progress: null,
      error: '',
    })
    await nextTick()
    expect(wrapper.find('[role="progressbar"]').exists()).toBe(false)
    expect(closeSpy).toHaveBeenCalledTimes(2)

    // 确认 /updater 不会污染主窗口的「设置返回」会话路由记忆。
    await backFromSettings()
    expect(router.currentRoute.value.path).toBe('/workspace')
  })

  it('surfaces a notice toast without rendering a fake progress bar if initial loadState rejects', async () => {
    stubUpdaterBootstrap('idle')
    vi.spyOn(updateApi, 'getState').mockRejectedValueOnce(new Error('IPC 未就绪'))

    await router.push('/updater')
    wrapper = mount(UpdaterLayout)
    await vi.waitFor(() => {
      expect(wrapper!.find('[data-testid="notice-toast-item"]').exists()).toBe(true)
    })
    await flushPromises()

    expect(wrapper.find('[role="progressbar"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="notice-toast-item"]').text()).toContain('IPC 未就绪')
  })
})
