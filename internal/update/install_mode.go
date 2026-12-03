package update

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// InstallMode 描述当前进程运行环境的自更新执行形态。
type InstallMode string

const (
	// InstallModeInPlace 表示可通过压缩包或镜像直接原地替换当前安装目录（macOS .app、Linux 可写目录、Windows 可写便携版）。
	InstallModeInPlace InstallMode = "in_place"
	// InstallModeWindowsInstaller 表示 Windows 官方 NSIS 安装版，应用内下载 setup.exe 后由安装程序被动升级。
	InstallModeWindowsInstaller InstallMode = "windows_installer"
	// InstallModeUnsupported 表示当前处于包管理器托管或只读受保护路径，仅提示更新并引导前往下载页。
	InstallModeUnsupported InstallMode = "unsupported"
)

// CanInstallInPlace 判断给定的平台、可执行文件路径与环境变量是否支持原地自更新替换。
func CanInstallInPlace(goos, exePath, appImageEnv, flatpakEnv string) bool {
	cleaned := strings.TrimSpace(exePath)
	if cleaned == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		bundlePath, ok := ResolveMacAppBundlePath(cleaned)
		if !ok {
			return false
		}
		norm := path.Clean(bundlePath)
		// 只读 DMG 挂载卷与 Gatekeeper App Translocation 路径不可原地覆盖。
		if strings.HasPrefix(norm, "/Volumes/") || strings.Contains(norm, "/AppTranslocation/") {
			return false
		}
		return true
	case "windows":
		dir := windowsPathDir(cleaned)
		if dir == "" {
			return false
		}
		return !isScoopManagedDir(dir, "", "", false)
	case "linux":
		// AppImage 与 Flatpak 运行在只读容器/FUSE 挂载中，不支持按 tar.gz 原地替换。
		if strings.TrimSpace(appImageEnv) != "" || strings.TrimSpace(flatpakEnv) != "" {
			return false
		}
		norm := path.Clean(strings.ReplaceAll(cleaned, "\\", "/"))
		for _, prefix := range []string{
			"/usr/bin/",
			"/bin/",
			"/sbin/",
			"/usr/sbin/",
			"/snap/",
			"/nix/store/",
			"/app/",
			"/home/linuxbrew/",
		} {
			if strings.HasPrefix(norm, prefix) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// WindowsInstallEnv 汇总 Windows 运行形态判定所需的环境探测结果，便于跨平台单测覆盖全部分支。
type WindowsInstallEnv struct {
	UninstallExeRegular bool
	RegInstallLocations []string
	ScoopEnv            string
	ScoopGlobalEnv      string
	HasScoopMarkerFiles bool
	DirWritable         bool
}

// ResolveWindowsInstallMode 根据当前可执行文件路径与系统探测结果判定 Windows 自更新形态：
// 1. Scoop 托管目录统一禁止应用内自更新；
// 2. 同目录存在常规文件 uninstall.exe 且与 64 位注册表卸载项安装目录一致，判定为 NSIS 安装版；
// 3. 其余场景若目录对当前用户可写，判定为便携版原地更新；否则降级为手动下载提示。
func ResolveWindowsInstallMode(exePath string, env WindowsInstallEnv) InstallMode {
	exeDir := windowsPathDir(exePath)
	if exeDir == "" {
		return InstallModeUnsupported
	}
	if isScoopManagedDir(exeDir, env.ScoopEnv, env.ScoopGlobalEnv, env.HasScoopMarkerFiles) {
		return InstallModeUnsupported
	}
	if env.UninstallExeRegular && matchesRegisteredWindowsDir(exeDir, env.RegInstallLocations) {
		return InstallModeWindowsInstaller
	}
	if env.DirWritable {
		return InstallModeInPlace
	}
	return InstallModeUnsupported
}

func matchesRegisteredWindowsDir(exeDir string, registered []string) bool {
	want := normalizeWindowsPath(exeDir)
	if want == "" {
		return false
	}
	for _, raw := range registered {
		if norm := normalizeWindowsPath(raw); norm != "" && norm == want {
			return true
		}
	}
	return false
}

func isScoopManagedDir(exeDir, scoopEnv, scoopGlobalEnv string, hasScoopFiles bool) bool {
	if hasScoopFiles {
		return true
	}
	dir := normalizeWindowsPath(exeDir)
	if dir == "" {
		return false
	}
	if strings.Contains(dir, "/scoop/apps/") {
		return true
	}
	for _, envRoot := range []string{scoopEnv, scoopGlobalEnv} {
		root := normalizeWindowsPath(envRoot)
		if root == "" {
			continue
		}
		appsPrefix := strings.TrimRight(root, "/") + "/apps/"
		if strings.HasPrefix(dir, appsPrefix) {
			return true
		}
	}
	return false
}

// parseUninstallDir 从 Windows 卸载注册表的 UninstallString 提取 uninstall.exe 所在目录。
// 用于兼容早期 v1.0.x 安装器未写入 InstallLocation 的场景。
func parseUninstallDir(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var exe string
	if strings.HasPrefix(s, `"`) {
		rest := s[1:]
		end := strings.IndexByte(rest, '"')
		if end <= 0 {
			return ""
		}
		exe = rest[:end]
	} else {
		lower := strings.ToLower(s)
		const target = "uninstall.exe"
		idx := strings.LastIndex(lower, target)
		if idx < 0 {
			return ""
		}
		end := idx + len(target)
		if end < len(s) && s[end] != ' ' && s[end] != '\t' {
			return ""
		}
		exe = s[:end]
	}

	norm := normalizeWindowsPath(exe)
	if norm == "" {
		return ""
	}
	slash := strings.LastIndexByte(norm, '/')
	if slash < 0 || norm[slash+1:] != "uninstall.exe" {
		return ""
	}
	return windowsPathDir(norm)
}

func windowsPathDir(raw string) string {
	norm := normalizeWindowsPath(raw)
	if norm == "" {
		return ""
	}
	idx := strings.LastIndexByte(norm, '/')
	if idx <= 0 {
		return ""
	}
	if idx == 2 && norm[1] == ':' {
		return norm[:3]
	}
	return norm[:idx]
}

// normalizeWindowsPath 将任意 Windows 路径规范化为小写正斜杠形式，去除包裹引号、\\?\ 前缀与尾部斜杠。
func normalizeWindowsPath(raw string) string {
	s := strings.Trim(strings.TrimSpace(raw), `"`)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "//?/unc/"):
		s = "//" + s[len("//?/unc/"):]
	case strings.HasPrefix(lower, "//?/"):
		s = s[len("//?/"):]
	}

	var cleaned string
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimLeft(s, "/")
		if rest == "" {
			return ""
		}
		cleaned = "//" + strings.TrimPrefix(path.Clean("/"+rest), "/")
	} else {
		cleaned = path.Clean(s)
	}
	if cleaned == "." {
		return ""
	}
	if len(cleaned) == 2 && cleaned[1] == ':' {
		cleaned += "/"
	} else if len(cleaned) > 3 || (len(cleaned) > 1 && cleaned[1] != ':') {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return strings.ToLower(cleaned)
}

// buildWindowsInstallerArgs 构造官方 NSIS 安装器被动升级命令行参数。
// 遵循 NSIS 规范：/D= 必须位于参数末尾且不带引号，支持包含空格的绝对安装路径。
func buildWindowsInstallerArgs(parentPID int, targetDir string) (string, error) {
	if parentPID <= 0 {
		return "", errors.New("无效的父进程 PID")
	}
	dir := strings.TrimSpace(targetDir)
	if dir == "" || strings.ContainsAny(dir, "\"\r\n\x00") {
		return "", errors.New("无效的目标安装目录")
	}
	dir = strings.ReplaceAll(dir, "/", `\`)
	if len(dir) >= 8 && strings.EqualFold(dir[:8], `\\?\UNC\`) {
		dir = `\\` + dir[8:]
	} else if strings.HasPrefix(dir, `\\?\`) {
		dir = dir[4:]
	}
	for len(dir) > 3 && strings.HasSuffix(dir, `\`) {
		dir = strings.TrimSuffix(dir, `\`)
	}
	isDriveAbs := len(dir) >= 3 &&
		((dir[0] >= 'a' && dir[0] <= 'z') || (dir[0] >= 'A' && dir[0] <= 'Z')) &&
		dir[1] == ':' && dir[2] == '\\'
	isUNCAbs := strings.HasPrefix(dir, `\\`) && len(dir) > 2
	if !isDriveAbs && !isUNCAbs {
		return "", errors.New("目标安装目录必须为绝对路径")
	}
	return fmt.Sprintf("/UPDATE /P /WAITPID=%d /D=%s", parentPID, dir), nil
}
