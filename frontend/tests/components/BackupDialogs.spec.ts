import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it } from 'vite-plus/test'
import BackupExportDialog from '@/components/settings/BackupExportDialog.vue'
import BackupImportDialog from '@/components/settings/BackupImportDialog.vue'
import GeneralView from '@/views/settings/GeneralView.vue'
import { useVpnStore } from '@/stores/useVpnStore'
import type { BackupInspectResult } from '@/types/backup'

function createInspectSummary(overrides: Partial<BackupInspectResult> = {}): BackupInspectResult {
  return {
    filePath: '/Users/alice/Downloads/tunnelkit-backup-20261210.zip',
    fileName: 'tunnelkit-backup-20261210.zip',
    exportedAt: '2026-12-10T02:00:00Z',
    profileCount: 2,
    localProfileCount: 1,
    newProfileCount: 1,
    skippedProfileCount: 1,
    hasSettings: true,
    hasEncryptedSecrets: true,
    encryptedSecretCount: 2,
    ...overrides,
  }
}

describe('Backup dialogs and GeneralView entry', () => {
  let wrapper: VueWrapper | null = null

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    document.body.innerHTML = ''
  })

  it('disables encrypted export when no passwords are saved and validates matching passphrase', async () => {
    wrapper = mount(BackupExportDialog, {
      attachTo: document.body,
      props: {
        open: true,
        savedPasswordCount: 0,
      },
    })
    await flushPromises()

    const withSecretsBtn = document.querySelector<HTMLButtonElement>(
      '[data-testid="backup-mode-with-secrets"]',
    )
    expect(withSecretsBtn?.disabled).toBe(true)

    await wrapper.setProps({ savedPasswordCount: 2 })
    await nextTick()
    expect(withSecretsBtn?.disabled).toBe(false)

    withSecretsBtn?.click()
    await nextTick()

    expect(document.querySelector('[data-testid="backup-secrets-warning"]')).not.toBeNull()
    const confirmBtn = document.querySelector<HTMLButtonElement>(
      '[data-testid="backup-export-confirm-btn"]',
    )
    expect(confirmBtn?.disabled).toBe(true)

    const passInput = document.querySelector<HTMLInputElement>(
      '[data-testid="backup-export-passphrase-input"]',
    )!
    const confirmInput = document.querySelector<HTMLInputElement>(
      '[data-testid="backup-export-passphrase-confirm-input"]',
    )!
    passInput.value = 'short'
    passInput.dispatchEvent(new Event('input'))
    passInput.dispatchEvent(new Event('blur'))
    await nextTick()
    expect(document.body.textContent).toContain('至少需要 8 个字符')
    expect(confirmBtn?.disabled).toBe(true)

    passInput.value = 'StrongPass#2026'
    passInput.dispatchEvent(new Event('input'))
    confirmInput.value = 'Mismatch#2026'
    confirmInput.dispatchEvent(new Event('input'))
    confirmInput.dispatchEvent(new Event('blur'))
    await nextTick()
    expect(document.body.textContent).toContain('不一致')
    expect(confirmBtn?.disabled).toBe(true)

    confirmInput.value = 'StrongPass#2026'
    confirmInput.dispatchEvent(new Event('input'))
    await nextTick()
    expect(confirmBtn?.disabled).toBe(false)

    confirmBtn?.click()
    await nextTick()
    expect(wrapper.emitted('export')?.[0]).toEqual([
      { includeSecrets: true, passphrase: 'StrongPass#2026' },
    ])
  })

  it('hides mode selector when local store is empty and switches to destructive styling for replace mode', async () => {
    wrapper = mount(BackupImportDialog, {
      attachTo: document.body,
      props: {
        open: true,
        summary: createInspectSummary({
          localProfileCount: 0,
          newProfileCount: 2,
          skippedProfileCount: 0,
          hasEncryptedSecrets: false,
          encryptedSecretCount: 0,
        }),
      },
    })
    await flushPromises()

    expect(document.querySelector('[data-testid="backup-import-mode-group"]')).toBeNull()
    const confirmBtn = document.querySelector<HTMLButtonElement>(
      '[data-testid="confirm-import-backup-btn"]',
    )!
    expect(confirmBtn.getAttribute('data-variant')).toBe('default')
    expect(confirmBtn.textContent).toContain('导入备份')

    // 切换为已有本地配置场景：显示合并（默认）与替换模式，且无新增配置时合并不可提交。
    await wrapper.setProps({
      summary: createInspectSummary({
        localProfileCount: 2,
        newProfileCount: 0,
        skippedProfileCount: 2,
        hasEncryptedSecrets: false,
        encryptedSecretCount: 0,
      }),
    })
    await nextTick()

    expect(document.querySelector('[data-testid="backup-import-mode-group"]')).not.toBeNull()
    expect(confirmBtn.disabled).toBe(true)
    const mergeCard = document.querySelector<HTMLButtonElement>(
      '[data-testid="backup-import-mode-merge"]',
    )!
    expect(mergeCard.textContent).toContain('无需合并')
    expect(mergeCard.textContent).not.toContain('推荐')

    const replaceCard = document.querySelector<HTMLButtonElement>(
      '[data-testid="backup-import-mode-replace"]',
    )!
    replaceCard.click()
    await nextTick()
    expect(document.querySelector('[data-testid="backup-import-overwrite-warning"]')).toBeNull()
    expect(replaceCard.textContent).toContain('覆盖现有 2 个连接')
    expect(confirmBtn.textContent).toContain('替换导入')
    expect(confirmBtn.getAttribute('data-variant')).toBe('destructive')
    expect(confirmBtn.disabled).toBe(false)

    // 0 连接（仅设置）备份在本地已有连接时：合并明确说明不动设置，替换明确警告将清空现有连接。
    await wrapper.setProps({
      summary: createInspectSummary({
        profileCount: 0,
        localProfileCount: 2,
        newProfileCount: 0,
        skippedProfileCount: 0,
        hasSettings: true,
        hasEncryptedSecrets: false,
        encryptedSecretCount: 0,
      }),
    })
    await nextTick()
    expect(mergeCard.textContent).toContain('备份不含连接，合并模式不改动设置')
    expect(replaceCard.textContent).toContain('清空现有 2 个连接并覆盖设置')

    // 切回有连接备份继续验证活跃连接态。
    await wrapper.setProps({
      summary: createInspectSummary({
        localProfileCount: 2,
        newProfileCount: 0,
        skippedProfileCount: 2,
        hasEncryptedSecrets: false,
        encryptedSecretCount: 0,
      }),
    })
    await nextTick()
    replaceCard.click()
    await nextTick()

    // 活跃连接态下替换卡片直接说明将先断开连接并切为「断开并替换」；提交期间断开事件到来时冻结文案防闪变。
    await wrapper.setProps({ activeVpnName: '总部网关' })
    await nextTick()
    expect(replaceCard.textContent).toContain('先断开「总部网关」')
    expect(confirmBtn.textContent).toContain('断开并替换')
    expect(confirmBtn.disabled).toBe(false)

    // 确认弹窗容器采用 flex-col + overflow-hidden，确保底部操作按钮始终吸底可见。
    const dialogContent = document.querySelector('[data-slot="dialog-content"]')
    expect(dialogContent?.className).toContain('flex-col')
    expect(dialogContent?.className).toContain('overflow-hidden')

    await wrapper.setProps({ busy: true })
    await nextTick()
    expect(confirmBtn.textContent).toContain('正在断开并替换…')
    await wrapper.setProps({ activeVpnName: '' })
    await nextTick()
    expect(confirmBtn.textContent).toContain('正在断开并替换…')
    await wrapper.setProps({ busy: false, activeVpnName: '总部网关' })
    await nextTick()

    await wrapper.setProps({ updateBlockedReason: '正在更新应用，请稍后再导入' })
    await nextTick()
    expect(
      document.querySelector('[data-testid="backup-import-busy-alert"]')?.textContent,
    ).toContain('更新应用')
    expect(confirmBtn.disabled).toBe(true)
  })

  it('keeps import trigger enabled on GeneralView when VPN is active without extra inline warning', async () => {
    const vpnStore = useVpnStore()
    wrapper = mount(GeneralView, { attachTo: document.body })
    await flushPromises()

    const importBtn = wrapper.get<HTMLButtonElement>('[data-testid="backup-import-trigger"]')
    expect(importBtn.element.disabled).toBe(false)

    vpnStore.state = {
      revision: 1,
      status: 'connected',
      phase: 'connected',
      profileId: 'p1',
      profileName: '总部网关',
      connectedAt: '2026-12-10T00:00:00Z',
      info: null,
      stats: null,
      prompt: null,
      error: null,
    }
    await nextTick()

    expect(importBtn.element.disabled).toBe(false)
  })

  it('keeps passphrase section mounted but disabled when merge has nothing to add and blocks Enter submit in replace mode', async () => {
    wrapper = mount(BackupImportDialog, {
      attachTo: document.body,
      props: {
        open: true,
        summary: createInspectSummary({
          localProfileCount: 2,
          newProfileCount: 0,
          skippedProfileCount: 2,
          hasEncryptedSecrets: true,
          encryptedSecretCount: 2,
        }),
      },
    })
    await flushPromises()

    // 合并模式 0 新增时保持密码区占位防高度跳动，但置灰禁用输入框与开关。
    expect(document.querySelector('[data-testid="backup-import-secrets-section"]')).not.toBeNull()
    const passInput = document.querySelector<HTMLInputElement>(
      '[data-testid="backup-import-passphrase-input"]',
    )!
    expect(passInput.disabled).toBe(true)

    // 切换至替换模式后立即恢复可输入，且口令框回车不直接触发高风险替换提交。
    document.querySelector<HTMLButtonElement>('[data-testid="backup-import-mode-replace"]')?.click()
    await nextTick()
    expect(passInput.disabled).toBe(false)
    passInput.value = 'StrongPass#2026'
    passInput.dispatchEvent(new Event('input'))
    await nextTick()

    passInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()
    expect(wrapper.emitted('confirm')).toBeUndefined()

    // 显式点击红色确认按钮后才提交替换导入。
    document.querySelector<HTMLButtonElement>('[data-testid="confirm-import-backup-btn"]')?.click()
    await nextTick()
    expect(wrapper.emitted('confirm')?.[0]).toEqual([
      { mode: 'replace', restoreSecrets: true, passphrase: 'StrongPass#2026' },
    ])
  })
})
