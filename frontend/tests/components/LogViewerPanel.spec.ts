import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vite-plus/test'
import { vpnApi } from '@/api/vpn'
import LogViewerPanel from '@/components/logs/LogViewerPanel.vue'
import { LOG_POLL_INTERVAL_MS } from '@/constants/log'
import { useVpnStore } from '@/stores/useVpnStore'
import { createTestVpnState } from '../fixtures/profiles'

describe('LogViewerPanel polling and lifecycle refreshes', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('ignores steady-state connected stats ticks and keeps a single poll interval', async () => {
    vi.useFakeTimers()
    const getLog = vi.spyOn(vpnApi, 'getLog').mockResolvedValue({
      profileId: 'p1',
      content: '2026-12-01 10:00:00 INFO Tunnel is up and running.',
      exists: true,
      updatedAt: '2026-12-01T10:00:00Z',
    })

    const vpnStore = useVpnStore()
    vpnStore.state = createTestVpnState({
      revision: 1,
      status: 'connected',
      phase: 'connected',
      profileId: 'p1',
      connectedAt: '2026-12-01T10:00:00Z',
    })

    const wrapper = mount(LogViewerPanel, {
      props: { profileId: 'p1', active: true },
    })
    await Promise.resolve()
    expect(getLog).toHaveBeenCalledTimes(1)

    // Repeated 2s stats ticks bump revision while staying steady-state connected.
    for (let rev = 2; rev <= 5; rev++) {
      vpnStore.state = createTestVpnState({
        revision: rev,
        status: 'connected',
        phase: 'connected',
        profileId: 'p1',
        connectedAt: '2026-12-01T10:00:00Z',
        stats: {
          rxBytes: rev * 1024,
          txBytes: rev * 512,
          rxPackets: rev,
          txPackets: rev,
          rttMillis: 12,
        },
      })
      await nextTick()
    }
    expect(getLog).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(LOG_POLL_INTERVAL_MS)
    expect(getLog).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })

  it('refreshes immediately on lifecycle transitions or repeated errors and skips fetching while hidden', async () => {
    vi.useFakeTimers()
    const getLog = vi.spyOn(vpnApi, 'getLog').mockResolvedValue({
      profileId: 'p1',
      content: '2026-12-01 10:00:01 INFO Authenticating...',
      exists: true,
      updatedAt: '2026-12-01T10:00:01Z',
    })

    const vpnStore = useVpnStore()
    vpnStore.state = createTestVpnState({
      revision: 1,
      status: 'connecting',
      phase: 'connecting',
      profileId: 'p1',
    })

    const wrapper = mount(LogViewerPanel, {
      props: { profileId: 'p1', active: false },
    })
    await Promise.resolve()
    expect(getLog).not.toHaveBeenCalled()

    await wrapper.setProps({ active: true })
    await Promise.resolve()
    expect(getLog).toHaveBeenCalledTimes(1)

    vpnStore.state = createTestVpnState({
      revision: 2,
      status: 'connecting',
      phase: 'authenticating',
      profileId: 'p1',
    })
    await nextTick()
    expect(getLog).toHaveBeenCalledTimes(2)

    vpnStore.state = createTestVpnState({
      revision: 3,
      status: 'disconnected',
      phase: 'disconnected',
      profileId: 'p1',
      error: { message: '认证失败', hint: '', trustedCert: '' },
    })
    await nextTick()
    expect(getLog).toHaveBeenCalledTimes(3)

    // Repeated disconnected failure with the same message still triggers a refresh via revision.
    vpnStore.state = createTestVpnState({
      revision: 4,
      status: 'disconnected',
      phase: 'disconnected',
      profileId: 'p1',
      error: { message: '认证失败', hint: '', trustedCert: '' },
    })
    await nextTick()
    expect(getLog).toHaveBeenCalledTimes(4)

    // Polling must stop after disconnect.
    await vi.advanceTimersByTimeAsync(LOG_POLL_INTERVAL_MS * 3)
    expect(getLog).toHaveBeenCalledTimes(4)

    wrapper.unmount()
  })
})
