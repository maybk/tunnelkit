package app

import (
	"fmt"
	"strings"

	"tunnelkit/internal/update"
)

type trayCheckNotice uint8

const (
	trayNoticeNone trayCheckNotice = iota
	trayNoticeUpToDate
	trayNoticeFailed
)

type trayUpdateAction uint8

const (
	trayActionNone trayUpdateAction = iota
	trayActionCheck
	trayActionOpen
)

type trayUpdateMenuItem struct {
	label   string
	enabled bool
	action  trayUpdateAction
}

func normalizeVersionTag(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 1 && (trimmed[0] == 'v' || trimmed[0] == 'V') {
		return trimmed[1:]
	}
	return trimmed
}

func isVersionSkipped(latestVersion, skippedVersion string) bool {
	latest := normalizeVersionTag(latestVersion)
	skipped := normalizeVersionTag(skippedVersion)
	return latest != "" && skipped != "" && strings.EqualFold(latest, skipped)
}

func idleTrayUpdateMenuItem(notice trayCheckNotice) trayUpdateMenuItem {
	switch notice {
	case trayNoticeUpToDate:
		return trayUpdateMenuItem{
			label:   "已是最新版本",
			enabled: false,
			action:  trayActionNone,
		}
	case trayNoticeFailed:
		return trayUpdateMenuItem{
			label:   "检查更新失败",
			enabled: false,
			action:  trayActionNone,
		}
	default:
		return trayUpdateMenuItem{
			label:   "检查更新…",
			enabled: true,
			action:  trayActionCheck,
		}
	}
}

// buildTrayUpdateMenuItem 将更新状态快照、已忽略版本与瞬态回执映射为系统托盘菜单项。
func buildTrayUpdateMenuItem(
	state update.State,
	skippedVersion string,
	notice trayCheckNotice,
) trayUpdateMenuItem {
	version := ""
	if state.Info != nil {
		version = normalizeVersionTag(state.Info.LatestVersion)
	}

	switch state.Phase {
	case update.PhaseAvailable:
		if isVersionSkipped(version, skippedVersion) {
			return idleTrayUpdateMenuItem(notice)
		}
		if version != "" {
			return trayUpdateMenuItem{
				label:   fmt.Sprintf("更新至 v%s…", version),
				enabled: true,
				action:  trayActionOpen,
			}
		}
		return trayUpdateMenuItem{
			label:   "发现新版本…",
			enabled: true,
			action:  trayActionOpen,
		}
	case update.PhaseDownloading, update.PhaseVerifying:
		return trayUpdateMenuItem{
			label:   "正在下载更新…",
			enabled: true,
			action:  trayActionOpen,
		}
	case update.PhaseReady:
		if version != "" {
			return trayUpdateMenuItem{
				label:   fmt.Sprintf("安装更新 v%s…", version),
				enabled: true,
				action:  trayActionOpen,
			}
		}
		return trayUpdateMenuItem{
			label:   "安装更新…",
			enabled: true,
			action:  trayActionOpen,
		}
	case update.PhaseInstalling:
		return trayUpdateMenuItem{
			label:   "正在安装更新…",
			enabled: false,
			action:  trayActionNone,
		}
	case update.PhaseChecking:
		return trayUpdateMenuItem{
			label:   "正在检查更新…",
			enabled: false,
			action:  trayActionNone,
		}
	default:
		return idleTrayUpdateMenuItem(notice)
	}
}
