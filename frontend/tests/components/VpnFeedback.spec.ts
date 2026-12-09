import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vite-plus/test'
import VpnConnectionHero from '@/components/vpn/VpnConnectionHero.vue'
import { getViewingStatusMeta } from '@/presentation/vpn'
import { createTestProfile, createTestVpnState } from '../fixtures/profiles'

describe('VPN feedback continuity', () => {
  it('shows the current connection phase and loading state without leaking it to another profile', async () => {
    const state = createTestVpnState({
      status: 'connecting',
      phase: 'authenticating',
      profileId: 'profile-1',
    })
    const wrapper = mount(VpnConnectionHero, {
      props: { profile: createTestProfile(), state, busy: true },
    })
    expect(wrapper.text()).toContain('正在验证身份…')
    expect(wrapper.get('[data-testid="hero-status-icon"]').attributes('data-state')).toBe('loading')
    expect(wrapper.get('button').attributes('disabled')).toBeUndefined()
    await wrapper.setProps({ state: { ...state, phase: 'configuring' } })
    expect(wrapper.text()).toContain('正在配置网络…')
    expect(getViewingStatusMeta(state, 'another-profile')).toMatchObject({
      label: '未连接',
      pulse: false,
    })
    wrapper.unmount()
  })

  it('keeps failure feedback local to the affected profile and falls back for empty phases', () => {
    const failed = createTestVpnState({
      profileId: 'profile-1',
      error: { message: '失败', hint: '', trustedCert: '' },
    })
    expect(getViewingStatusMeta(failed, 'profile-1').tone).toBe('danger')
    expect(getViewingStatusMeta(failed, 'another-profile').tone).toBe('neutral')
    expect(
      getViewingStatusMeta({ ...failed, status: 'connecting', phase: '' }, 'profile-1').label,
    ).toBe('正在处理连接请求…')
  })

  it('shows immediate request feedback and keeps the same button across cancel and disconnect', async () => {
    const state = createTestVpnState()
    const wrapper = mount(VpnConnectionHero, {
      props: { profile: createTestProfile(), state },
    })
    const button = wrapper.get('[data-testid="vpn-connect-toggle"]')
    expect(wrapper.classes()).toContain('surface-tone-brand')
    expect(button.attributes('data-size')).toBe('lg')
    expect(button.classes()).toContain('min-w-26')
    expect(button.classes()).toContain('px-3')
    await wrapper.setProps({
      busy: true,
      pendingAction: { kind: 'connect', profileId: 'profile-1' },
    })
    expect(button.get('svg').classes()).toContain('motion-safe:animate-spin')
    expect(button.attributes('aria-busy')).toBe('true')
    expect(button.attributes('disabled')).toBeDefined()
    await wrapper.setProps({
      state: { ...state, status: 'connecting', phase: 'connecting', profileId: 'profile-1' },
      pendingAction: null,
    })
    expect(wrapper.classes()).toContain('surface-tone-warning')
    expect(button.text()).toBe('取消')
    expect(button.attributes('data-variant')).toBe('outline')
    expect(button.attributes('aria-busy')).toBe('true')
    expect(button.get('svg').classes()).toContain('motion-safe:animate-spin')
    expect(button.attributes('disabled')).toBeUndefined()
    await wrapper.setProps({ canceling: true })
    expect(button.text()).toBe('取消中…')
    expect(button.attributes('data-variant')).toBe('outline')
    expect(button.attributes('aria-busy')).toBe('true')
    expect(button.get('svg').classes()).toContain('motion-safe:animate-spin')
    expect(button.attributes('disabled')).toBeDefined()
    await wrapper.setProps({
      state: { ...state, status: 'connected', phase: 'connected', profileId: 'profile-1' },
      busy: false,
      canceling: false,
    })
    expect(wrapper.classes()).toContain('surface-tone-success')
    expect(button.text()).toBe('断开')
    expect(button.attributes('data-variant')).toBe('destructive')
    await wrapper.setProps({
      state: { ...state, status: 'connected', phase: 'connected', profileId: 'other-profile' },
    })
    expect(button.text()).toBe('切换')
    expect(button.attributes('data-variant')).toBe('default')
    await wrapper.setProps({
      state: { ...state, status: 'disconnecting', phase: 'disconnecting', profileId: 'profile-1' },
      canceling: false,
    })
    expect(button.text()).toBe('断开中…')
    expect(button.attributes('data-variant')).toBe('destructive')
    expect(wrapper.get('[data-testid="vpn-connect-toggle"]').element).toBe(button.element)
    await wrapper.setProps({ busy: false, state })
    expect(button.text()).toBe('连接')
    expect(button.attributes('aria-busy')).toBe('false')
    expect(button.get('svg').classes()).not.toContain('motion-safe:animate-spin')
    await wrapper.setProps({
      state: createTestVpnState({
        profileId: 'profile-1',
        error: { message: '连接失败', hint: '', trustedCert: '' },
      }),
    })
    expect(wrapper.classes()).toContain('surface-tone-danger')
    wrapper.unmount()
  })
})
