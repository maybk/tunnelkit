package update

import "strings"

// Phase 表示更新状态机当前所处阶段。
type Phase string

const (
	PhaseIdle        Phase = "idle"
	PhaseChecking    Phase = "checking"
	PhaseUpToDate    Phase = "upToDate"
	PhaseFailed      Phase = "failed"
	PhaseAvailable   Phase = "available"
	PhaseDownloading Phase = "downloading"
	PhaseVerifying   Phase = "verifying"
	PhaseReady       Phase = "ready"
	PhaseInstalling  Phase = "installing"
)

// IsLocked 返回该阶段是否处于不可中断/不可关闭更新窗口的关键操作期。
func (p Phase) IsLocked() bool {
	return p == PhaseDownloading || p == PhaseVerifying || p == PhaseInstalling
}

// State 表示应用版本检查与自更新流程的单一真相源快照。
type State struct {
	Revision uint64    `json:"revision"`
	Phase    Phase     `json:"phase"`
	Info     *Info     `json:"info,omitempty"`
	Progress *Progress `json:"progress,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// StateFunc 用于接收更新状态快照变更通知。
type StateFunc func(State)

// WithStateListener 注册更新状态快照监听器（每次状态变更在释放内部锁后回调）。
func WithStateListener(fn StateFunc) Option {
	return func(c *Checker) {
		if fn != nil {
			c.stateListener = fn
		}
	}
}

// SetStateListener 在运行期替换更新状态快照监听器。
func (c *Checker) SetStateListener(fn StateFunc) {
	c.mu.Lock()
	c.stateListener = fn
	c.mu.Unlock()
}

// State 返回当前更新状态机的只读快照。
func (c *Checker) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deriveStateLocked()
}

func (c *Checker) stagedMatchesLocked(info Info) bool {
	if c.staged == nil || !info.HasUpdate {
		return false
	}
	return c.staged.info.LatestVersion == info.LatestVersion &&
		c.staged.info.AssetName == info.AssetName &&
		strings.EqualFold(c.staged.expectedSHA, info.AssetSHA256)
}

func readyProgress(size int64) Progress {
	return Progress{
		Stage:           StageReady,
		DownloadedBytes: size,
		TotalBytes:      size,
		Percent:         100,
		Message:         "可以开始安装了",
	}
}

func (c *Checker) deriveStateLocked() State {
	state := State{Revision: c.revision}

	if c.activeInfo != nil {
		copied := *c.activeInfo
		state.Info = &copied
	} else if c.cachedInfo != nil {
		copied := *c.cachedInfo
		state.Info = &copied
	} else if c.staged != nil {
		copied := c.staged.info
		state.Info = &copied
	}

	switch {
	case c.installing || c.restarting:
		state.Phase = PhaseInstalling
		if c.lastProgress != nil {
			copied := *c.lastProgress
			state.Progress = &copied
		} else {
			size := int64(0)
			if c.staged != nil {
				size = c.staged.size
			} else if state.Info != nil {
				size = state.Info.AssetSize
			}
			state.Progress = &Progress{
				Stage:           StageInstalling,
				DownloadedBytes: size,
				TotalBytes:      size,
				Percent:         100,
				Message:         "正在安装更新…",
			}
		}
	case c.updateDone != nil:
		if c.lastProgress != nil && c.lastProgress.Stage == StageVerifying {
			state.Phase = PhaseVerifying
		} else {
			state.Phase = PhaseDownloading
		}
		if c.lastProgress != nil {
			copied := *c.lastProgress
			state.Progress = &copied
		} else {
			total := int64(0)
			if state.Info != nil {
				total = state.Info.AssetSize
			}
			state.Progress = &Progress{
				Stage:      StageDownloading,
				TotalBytes: total,
				Message:    "正在下载更新…",
			}
		}
	case c.staged != nil && (c.cachedInfo == nil || c.stagedMatchesLocked(*c.cachedInfo)):
		state.Phase = PhaseReady
		progress := readyProgress(c.staged.size)
		state.Progress = &progress
	case c.inFlightCheck != nil:
		state.Phase = PhaseChecking
	case c.cachedInfo != nil && c.cachedInfo.HasUpdate:
		state.Phase = PhaseAvailable
	case c.lastCheckErr != "":
		state.Phase = PhaseFailed
		state.Error = c.lastCheckErr
	case c.hasChecked:
		state.Phase = PhaseUpToDate
	default:
		state.Phase = PhaseIdle
	}

	return state
}

func (c *Checker) commitStateLocked() (State, StateFunc) {
	c.revision++
	return c.deriveStateLocked(), c.stateListener
}

func dispatchState(state State, listener StateFunc) {
	if listener != nil {
		listener(state)
	}
}

func (c *Checker) setActiveRelease(info Info) {
	c.mu.Lock()
	if c.activeInfo != nil && *c.activeInfo == info {
		c.mu.Unlock()
		return
	}
	c.activeInfo = &info
	snap, listener := c.commitStateLocked()
	c.mu.Unlock()
	dispatchState(snap, listener)
}

func (c *Checker) makeReporter(onProgress ProgressFunc) ProgressFunc {
	return func(p Progress) {
		c.mu.Lock()
		copied := p
		c.lastProgress = &copied
		snap, listener := c.commitStateLocked()
		c.mu.Unlock()

		dispatchState(snap, listener)
		if c.progressListener != nil {
			c.progressListener(p)
		}
		if onProgress != nil {
			onProgress(p)
		}
	}
}
