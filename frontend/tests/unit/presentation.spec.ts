import { describe, expect, it } from 'vite-plus/test'
import { buildUpdateViewModel, getAboutUpdateActionLabel } from '@/presentation/update'
import type { UpdateInfo } from '@/types/update'

const sampleInfo: UpdateInfo = {
  currentVersion: '1.1.5',
  latestVersion: '1.2.0',
  hasUpdate: true,
  releaseUrl: 'https://github.com/maybk/tunnelkit/releases/tag/v1.2.0',
  assetName: 'tunnelkit-1.2.0.dmg',
  assetUrl: 'https://github.com/maybk/tunnelkit/releases/download/v1.2.0/tunnelkit-1.2.0.dmg',
  assetSize: 1024 * 1024,
  assetSha256: 'abc123',
  canSelfUpdate: true,
}

describe('update presentation helpers', () => {
  it('derives AboutView action labels for every update phase', () => {
    expect(getAboutUpdateActionLabel('installing', '1.2.0')).toBe('正在安装…')
    expect(getAboutUpdateActionLabel('downloading', '1.2.0')).toBe('正在下载…')
    expect(getAboutUpdateActionLabel('verifying', '1.2.0')).toBe('正在下载…')
    expect(getAboutUpdateActionLabel('checking', '1.2.0')).toBe('正在检查…')
    expect(getAboutUpdateActionLabel('ready', '1.2.0')).toBe('安装 v1.2.0')
    expect(getAboutUpdateActionLabel('available', '1.2.0')).toBe('新版本 v1.2.0')
    expect(getAboutUpdateActionLabel('available', '')).toBe('查看更新')
  })

  it('builds view models across available, download, verifying, ready, and installing phases', () => {
    expect(
      buildUpdateViewModel({
        phase: 'available',
        updateInfo: { ...sampleInfo, canSelfUpdate: false },
        progress: null,
        vpnActive: false,
      }),
    ).toMatchObject({
      title: '发现新版本',
      description: '请前往发布页下载安装包完成更新',
      metaText: '',
      isIndeterminate: false,
      isLocked: false,
    })

    expect(
      buildUpdateViewModel({
        phase: 'downloading',
        updateInfo: { ...sampleInfo, assetSize: 0 },
        progress: {
          stage: 'downloading',
          downloadedBytes: 512 * 1024,
          totalBytes: 0,
          percent: 0,
          message: '',
        },
        vpnActive: false,
      }),
    ).toMatchObject({
      title: '正在下载更新…',
      metaText: '已下载 512.0 KB',
      isIndeterminate: true,
      isLocked: true,
    })

    expect(
      buildUpdateViewModel({
        phase: 'verifying',
        updateInfo: sampleInfo,
        progress: null,
        vpnActive: false,
      }),
    ).toMatchObject({
      title: '正在校验更新…',
      metaText: '请稍候',
      progressPercent: 100,
      isIndeterminate: true,
      isLocked: true,
    })

    expect(
      buildUpdateViewModel({
        phase: 'ready',
        updateInfo: sampleInfo,
        progress: null,
        vpnActive: true,
      }),
    ).toMatchObject({
      title: '可以开始安装了',
      metaText: '将先断开当前 VPN',
      progressPercent: 100,
      isIndeterminate: false,
      isLocked: false,
    })

    expect(
      buildUpdateViewModel({
        phase: 'installing',
        updateInfo: sampleInfo,
        progress: {
          stage: 'restarting',
          downloadedBytes: sampleInfo.assetSize,
          totalBytes: sampleInfo.assetSize,
          percent: 100,
          message: '正在重启应用…',
        },
        vpnActive: false,
      }),
    ).toMatchObject({
      title: '正在重启应用…',
      metaText: '请稍候',
      isIndeterminate: true,
      isLocked: true,
    })
  })
})
