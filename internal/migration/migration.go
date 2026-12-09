// Package migration 提供启动期一次性本地存储无感升级适配层，
// 仅由 internal/app 在启动最早期单点调用，不反向耦合任何领域业务包；
// 未来大版本停止支持旧版直升时，可直接移除本包与 app.go 中的单行调用。
package migration

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"tunnelkit/internal/storage"
)

// Report 记录本次启动期无感迁移的最终执行摘要。
type Report struct {
	Moved             []string
	Conflicts         []string
	KeyMigrated       bool
	UpgradedEnvelopes []string
}

// HasActivity 返回本次迁移是否产生了文件移动、格式升级或冲突告警。
func (r Report) HasActivity() bool {
	return len(r.Moved) > 0 ||
		len(r.Conflicts) > 0 ||
		r.KeyMigrated ||
		len(r.UpgradedEnvelopes) > 0
}

// Run 按固定顺序幂等执行全部启动期静态存储无感升级：
// 1. 旧版扁平目录布局迁移至精简四域（config/、secrets/、state/、logs/）；
// 2. Windows 旧版 DPAPI 主密钥无感转换为跨平台 32 字节 Base64 格式；
// 3. 历史无 schemaVersion 封套的合法配置文件主动补齐 schemaVersion: 1。
//
// 对全新空目录不做任何写入或目录创建；遇到符号链接/重解析点拒绝迁移。
func Run(rootDir string) (Report, error) {
	if strings.TrimSpace(rootDir) == "" {
		return Report{}, &os.PathError{Op: "migrate", Path: rootDir, Err: os.ErrInvalid}
	}
	if _, err := storage.StatDirNoFollow(rootDir); errors.Is(err, fs.ErrNotExist) {
		return Report{}, nil
	} else if err != nil {
		return Report{}, err
	}

	var report Report
	moved, conflicts, layoutErr := migrateLegacyLayout(rootDir)
	report.Moved = moved
	report.Conflicts = conflicts

	keyMigrated, keyErr := migrateLegacyDPAPIKey(rootDir)
	report.KeyMigrated = keyMigrated

	upgraded, envErr := migrateLegacyEnvelopes(rootDir)
	report.UpgradedEnvelopes = upgraded

	return report, errors.Join(layoutErr, keyErr, envErr)
}
