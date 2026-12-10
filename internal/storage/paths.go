// Package storage 负责应用本地数据目录四域布局、权限加固、私有文件原子写入与脱敏日志读写。
package storage

import (
	"fmt"
	"os"
	"path/filepath"
)

const defaultDirName = ".tunnelkit"

// DefaultRoot 返回默认数据根目录（~/.tunnelkit）。
func DefaultRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("获取用户主目录失败: %w", err)
	}
	return filepath.Join(home, defaultDirName), nil
}

// ConfigDir 返回配置目录路径（~/.tunnelkit/config）。
func ConfigDir(rootDir string) string {
	return filepath.Join(rootDir, "config")
}

// ProfilesPath 返回服务配置列表文件路径（~/.tunnelkit/config/profiles.json）。
func ProfilesPath(rootDir string) string {
	return filepath.Join(ConfigDir(rootDir), "profiles.json")
}

// SettingsPath 返回应用通用设置文件路径（~/.tunnelkit/config/settings.json）。
func SettingsPath(rootDir string) string {
	return filepath.Join(ConfigDir(rootDir), "settings.json")
}

// SecretsDir 返回凭据目录路径（~/.tunnelkit/secrets）。
func SecretsDir(rootDir string) string {
	return filepath.Join(rootDir, "secrets")
}

// SecretsPath 返回加密密码存储文件路径（~/.tunnelkit/secrets/secrets.json）。
func SecretsPath(rootDir string) string {
	return filepath.Join(SecretsDir(rootDir), "secrets.json")
}

// SecretKeyPath 返回本机随机主密钥文件路径（~/.tunnelkit/secrets/secret.key）。
func SecretKeyPath(rootDir string) string {
	return filepath.Join(SecretsDir(rootDir), "secret.key")
}

// StateDir 返回运行态目录路径（~/.tunnelkit/state）。
func StateDir(rootDir string) string {
	return filepath.Join(rootDir, "state")
}

// SessionPath 返回当前连接会话凭据文件路径（~/.tunnelkit/state/session.json）。
func SessionPath(rootDir string) string {
	return filepath.Join(StateDir(rootDir), "session.json")
}

// TicketPath 是 SessionPath 的别名，用于保存 helper IPC 会话凭据。
func TicketPath(rootDir string) string {
	return SessionPath(rootDir)
}

// BackupRestoreDir 返回跨子域备份恢复提交事务目录路径（~/.tunnelkit/state/backup-restore）。
func BackupRestoreDir(rootDir string) string {
	return filepath.Join(StateDir(rootDir), "backup-restore")
}

// LogsDir 返回日志目录路径（~/.tunnelkit/logs）。
func LogsDir(rootDir string) string {
	return filepath.Join(rootDir, "logs")
}

// LogPath 返回指定配置的连接日志文件路径（~/.tunnelkit/logs/<profile-id>.log）。
func LogPath(rootDir, profileID string) string {
	return filepath.Join(LogsDir(rootDir), profileID+".log")
}
