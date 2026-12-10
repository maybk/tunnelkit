package api

import (
	"context"
	"errors"

	"tunnelkit/internal/profile"
	"tunnelkit/internal/vpn"
)

// ErrBackupImportMaintenance 表示应用正在执行自更新维护或正在关闭，暂不允许导入备份。
var ErrBackupImportMaintenance = errors.New("正在更新应用，请稍后再导入")

// ExportBackupArchive 将当前连接配置、应用设置与可选加密密码导出为 .zip 备份归档。
func (a *ProfileAPI) ExportBackupArchive(destPath string, opts profile.BackupExportOptions) (string, error) {
	return a.store.ExportBackupArchive(destPath, opts)
}

// InspectBackupArchive 预检备份归档摘要与差异计数，不修改任何本地文件。
func (a *ProfileAPI) InspectBackupArchive(srcPath string) (profile.BackupInspectResult, error) {
	return a.store.InspectBackupArchive(srcPath)
}

// ImportBackupArchive 从外部备份归档导入配置并同步通知托盘、VPN 状态与应用设置监听方：
// 先校验归档与口令（失败不中断现有连接）；合并模式不打断活跃 VPN；
// 替换模式在独占操作门闩内自动先安全断开活跃连接再落盘。
func (a *ProfileAPI) ImportBackupArchive(ctx context.Context, srcPath string, opts profile.BackupImportOptions) (profile.BackupImportResult, error) {
	if a.vpn != nil && a.vpn.MaintenanceOrClosing() {
		return profile.BackupImportResult{}, ErrBackupImportMaintenance
	}
	prepared, err := a.store.PrepareBackupImport(srcPath, opts)
	if err != nil {
		return profile.BackupImportResult{}, err
	}
	defer prepared.Close()

	var (
		res          profile.BackupImportResult
		disconnected bool
	)
	if a.vpn != nil && prepared.Mode() == profile.BackupImportModeReplace {
		disconnected, err = a.vpn.RunDisconnected(ctx, func() error {
			var applyErr error
			res, applyErr = a.store.ApplyBackupImport(prepared)
			return applyErr
		})
		if errors.Is(err, vpn.ErrMaintenance) || errors.Is(err, vpn.ErrClosed) {
			return profile.BackupImportResult{}, ErrBackupImportMaintenance
		}
	} else {
		res, err = a.store.ApplyBackupImport(prepared)
	}
	if err != nil {
		return profile.BackupImportResult{}, err
	}
	res.DisconnectedActiveVPN = disconnected

	if a.vpn != nil {
		a.vpn.SyncProfileList(res.Profiles)
	}
	a.notify()
	if res.SettingsRestored && a.onSettingsChanged != nil {
		a.onSettingsChanged(res.Settings)
	}
	return res, nil
}
