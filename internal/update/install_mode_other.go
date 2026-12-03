//go:build !windows

package update

import (
	"os"
	"runtime"
)

// CurrentInstallMode 识别当前进程所属的安装形态与自更新能力。
func CurrentInstallMode() InstallMode {
	selfExe, err := ResolveExecutablePath()
	if err != nil {
		return InstallModeUnsupported
	}
	if !CanInstallInPlace(runtime.GOOS, selfExe, os.Getenv("APPIMAGE"), os.Getenv("FLATPAK_ID")) {
		return InstallModeUnsupported
	}
	return InstallModeInPlace
}
