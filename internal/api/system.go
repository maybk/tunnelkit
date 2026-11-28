package api

import (
	"context"
	"runtime"

	"tunnelkit/internal/helperclient"
)

// SystemInfo 包含应用版本、运行平台、数据目录与内置 tunnelkit-helper 组件就绪状态。
type SystemInfo struct {
	AppVersion  string `json:"appVersion"`
	Platform    string `json:"platform"`
	HelperReady bool   `json:"helperReady"`
	HelperPath  string `json:"helperPath,omitempty"`
	DataDir     string `json:"dataDir,omitempty"`
}

// SystemAPI 暴露只读系统元信息与内置辅助组件就绪状态接口。
type SystemAPI struct {
	version string
	dataDir string
}

func NewSystemAPI(version, dataDir string) *SystemAPI {
	return &SystemAPI{
		version: version,
		dataDir: dataDir,
	}
}

func (a *SystemAPI) Info(_ context.Context) SystemInfo {
	helperPath, ready := helperclient.LocateHelper()
	return SystemInfo{
		AppVersion:  a.version,
		Platform:    runtime.GOOS,
		HelperReady: ready,
		HelperPath:  helperPath,
		DataDir:     a.dataDir,
	}
}
