//go:build windows

package update

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const windowsUninstallRegPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\maybkTunnelKit`

// CurrentInstallMode 识别当前 Windows 进程的安装形态（NSIS 安装版、可写便携版或不支持自更新的托管/只读形态）。
// 探测按 Scoop -> uninstall.exe/注册表 -> 目录写权限惰性短路，避免安装版向 Program Files 发起多余写探测。
func CurrentInstallMode() InstallMode {
	selfExe, err := ResolveExecutablePath()
	if err != nil {
		return InstallModeUnsupported
	}
	exeDir := filepath.Dir(selfExe)
	env := WindowsInstallEnv{
		ScoopEnv:       os.Getenv("SCOOP"),
		ScoopGlobalEnv: os.Getenv("SCOOP_GLOBAL"),
		HasScoopMarkerFiles: regularOrLinkedFileExists(filepath.Join(exeDir, "manifest.json")) &&
			regularOrLinkedFileExists(filepath.Join(exeDir, "install.json")),
	}
	if isScoopManagedDir(exeDir, env.ScoopEnv, env.ScoopGlobalEnv, env.HasScoopMarkerFiles) {
		return InstallModeUnsupported
	}
	env.UninstallExeRegular = isRegularNonReparseFile(filepath.Join(exeDir, "uninstall.exe"))
	if env.UninstallExeRegular {
		env.RegInstallLocations = readWindowsUninstallLocations()
		if matchesRegisteredWindowsDir(exeDir, env.RegInstallLocations) {
			return InstallModeWindowsInstaller
		}
	}
	env.DirWritable = isWindowsDirWritable(exeDir)
	return ResolveWindowsInstallMode(selfExe, env)
}

func regularOrLinkedFileExists(target string) bool {
	fi, err := os.Stat(target)
	return err == nil && !fi.IsDir()
}

func isRegularNonReparseFile(target string) bool {
	fi, err := os.Lstat(target)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	pathPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(pathPtr)
	if err != nil || attrs == windows.INVALID_FILE_ATTRIBUTES {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0
}

func readWindowsUninstallLocations() []string {
	var locations []string
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		if loc := readUninstallLocationFromKey(root, windowsUninstallRegPath); loc != "" {
			if resolved, err := filepath.EvalSymlinks(loc); err == nil {
				loc = resolved
			}
			locations = append(locations, loc)
		}
	}
	return locations
}

func readUninstallLocationFromKey(root registry.Key, subkey string) string {
	k, err := registry.OpenKey(root, subkey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()

	if loc, _, err := k.GetStringValue("InstallLocation"); err == nil {
		if trimmed := strings.TrimSpace(loc); trimmed != "" {
			return trimmed
		}
	}
	// 兼容早期 v1.0.x NSIS 安装器未写入 InstallLocation 的场景。
	if uninst, _, err := k.GetStringValue("UninstallString"); err == nil {
		return parseUninstallDir(uninst)
	}
	return ""
}

// isWindowsDirWritable 使用 FILE_FLAG_DELETE_ON_CLOSE 原子探测目录对当前用户是否可写，
// 关句柄即由内核销毁探测文件，避免杀毒软件短暂占用导致目录残留临时文件。
func isWindowsDirWritable(dir string) bool {
	return isWindowsDirWritableWithOp(dir, probeWindowsDeleteOnCloseFile)
}

func isWindowsDirWritableWithOp(dir string, createProbe func(path string) error) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return false
	}
	probePath := filepath.Join(dir, fmt.Sprintf(".tunnelkit-write-probe-%d-%x", os.Getpid(), suffix))
	return createProbe(probePath) == nil
}

func probeWindowsDeleteOnCloseFile(probePath string) error {
	pathPtr, err := windows.UTF16PtrFromString(probePath)
	if err != nil {
		return err
	}
	const (
		access = windows.GENERIC_WRITE | windows.DELETE
		share  = windows.FILE_SHARE_DELETE
		flags  = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_TEMPORARY | windows.FILE_FLAG_DELETE_ON_CLOSE
	)
	h, err := windows.CreateFile(pathPtr, access, share, nil, windows.CREATE_NEW, flags, 0)
	if err != nil {
		return err
	}
	_ = windows.CloseHandle(h)
	return nil
}
