package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"tunnelkit/internal/profile"
	"tunnelkit/internal/update"
)

func TestUpdaterWindowOptionsAcrossPlatforms(t *testing.T) {
	for _, platform := range []string{"darwin", "windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			opts := UpdaterWindowOptionsForPlatform(platform, true)
			if opts.Name != UpdaterWindowName || opts.URL != UpdaterWindowURL {
				t.Fatalf("unexpected identity: name=%q url=%q", opts.Name, opts.URL)
			}
			if opts.Width != UpdaterWindowWidth || opts.Height != UpdaterWindowHeight {
				t.Fatalf("unexpected size: %dx%d", opts.Width, opts.Height)
			}
			if !opts.DisableResize || !opts.Frameless || !opts.Hidden {
				t.Fatalf("expected DisableResize=true Frameless=true Hidden=true, got %+v", opts)
			}
			if opts.InitialPosition != application.WindowCentered {
				t.Fatalf("InitialPosition = %v, want WindowCentered", opts.InitialPosition)
			}
			if opts.MinimiseButtonState != application.ButtonHidden ||
				opts.MaximiseButtonState != application.ButtonHidden ||
				opts.CloseButtonState != application.ButtonHidden ||
				opts.FullscreenButtonState != application.ButtonHidden {
				t.Fatalf("all native titlebar buttons must be hidden, got %+v", opts)
			}
			if platform == "windows" {
				if !opts.Windows.NonClientRegionSupport || !opts.Windows.WebView2CompositionHosting {
					t.Fatal("Windows updater window must enable NonClientRegionSupport and WebView2CompositionHosting")
				}
			}
			if opts.BackgroundColour != application.NewRGB(29, 34, 45) {
				t.Fatalf("dark BackgroundColour = %+v", opts.BackgroundColour)
			}
		})
	}

	lightOpts := UpdaterWindowOptionsForPlatform("darwin", false)
	if lightOpts.BackgroundColour != application.NewRGB(255, 255, 255) {
		t.Fatalf("light BackgroundColour = %+v, want white", lightOpts.BackgroundColour)
	}
}

func TestTrayUpdateItemMappingAndBridgeDedup(t *testing.T) {
	cases := []struct {
		name           string
		state          update.State
		skippedVersion string
		notice         trayCheckNotice
		want           trayUpdateMenuItem
	}{
		{
			name:  "idle",
			state: update.State{Phase: update.PhaseIdle},
			want:  trayUpdateMenuItem{label: "检查更新…", enabled: true, action: trayActionCheck},
		},
		{
			name:  "upToDate without notice stays idle check item",
			state: update.State{Phase: update.PhaseUpToDate},
			want:  trayUpdateMenuItem{label: "检查更新…", enabled: true, action: trayActionCheck},
		},
		{
			name:   "upToDate with notice shows quiet feedback",
			state:  update.State{Phase: update.PhaseUpToDate},
			notice: trayNoticeUpToDate,
			want:   trayUpdateMenuItem{label: "已是最新版本", enabled: false, action: trayActionNone},
		},
		{
			name:   "failed with notice shows quiet failure feedback",
			state:  update.State{Phase: update.PhaseFailed, Error: "timeout"},
			notice: trayNoticeFailed,
			want:   trayUpdateMenuItem{label: "检查更新失败", enabled: false, action: trayActionNone},
		},
		{
			name:  "checking disables menu item to prevent duplicate checks",
			state: update.State{Phase: update.PhaseChecking},
			want:  trayUpdateMenuItem{label: "正在检查更新…", enabled: false, action: trayActionNone},
		},
		{
			name:  "available",
			state: update.State{Phase: update.PhaseAvailable, Info: &update.Info{LatestVersion: "1.2.0"}},
			want:  trayUpdateMenuItem{label: "更新至 v1.2.0…", enabled: true, action: trayActionOpen},
		},
		{
			name:           "available skipped returns quiet check item",
			state:          update.State{Phase: update.PhaseAvailable, Info: &update.Info{LatestVersion: "1.2.0"}},
			skippedVersion: "V1.2.0",
			want:           trayUpdateMenuItem{label: "检查更新…", enabled: true, action: trayActionCheck},
		},
		{
			name:           "available newer than skipped highlights update",
			state:          update.State{Phase: update.PhaseAvailable, Info: &update.Info{LatestVersion: "1.3.0"}},
			skippedVersion: "1.2.0",
			want:           trayUpdateMenuItem{label: "更新至 v1.3.0…", enabled: true, action: trayActionOpen},
		},
		{
			name:           "downloading ignores skippedVersion",
			state:          update.State{Phase: update.PhaseDownloading, Info: &update.Info{LatestVersion: "1.2.0"}},
			skippedVersion: "1.2.0",
			want:           trayUpdateMenuItem{label: "正在下载更新…", enabled: true, action: trayActionOpen},
		},
		{
			name:  "verifying",
			state: update.State{Phase: update.PhaseVerifying, Info: &update.Info{LatestVersion: "1.2.0"}},
			want:  trayUpdateMenuItem{label: "正在下载更新…", enabled: true, action: trayActionOpen},
		},
		{
			name:           "ready ignores skippedVersion",
			state:          update.State{Phase: update.PhaseReady, Info: &update.Info{LatestVersion: "1.2.0"}},
			skippedVersion: "1.2.0",
			want:           trayUpdateMenuItem{label: "安装更新 v1.2.0…", enabled: true, action: trayActionOpen},
		},
		{
			name:  "installing",
			state: update.State{Phase: update.PhaseInstalling, Info: &update.Info{LatestVersion: "1.2.0"}},
			want:  trayUpdateMenuItem{label: "正在安装更新…", enabled: false, action: trayActionNone},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildTrayUpdateMenuItem(tc.state, tc.skippedVersion, tc.notice)
			if got != tc.want {
				t.Fatalf("buildTrayUpdateMenuItem(%+v, %q, %v) = %+v, want %+v",
					tc.state, tc.skippedVersion, tc.notice, got, tc.want)
			}
		})
	}

	// 验证状态桥：下载百分比连续更新和 verifying 阶段不重复重建托盘，乱序旧 revision 被忽略，
	// 且 SyncSkipped 仅在托盘展示变化时触发刷新，瞬态回执到期自动清除。
	var (
		mu            sync.Mutex
		emitted       []update.State
		trayRefreshes atomic.Int32
	)
	bridge := newUpdateStateBridge(
		update.State{Revision: 0, Phase: update.PhaseIdle},
		"",
		0,
		func(s update.State) {
			mu.Lock()
			emitted = append(emitted, s)
			mu.Unlock()
		},
		func() { trayRefreshes.Add(1) },
	)
	defer bridge.Stop()

	info := &update.Info{LatestVersion: "1.2.0", HasUpdate: true}
	bridge.HandleState(update.State{Revision: 1, Phase: update.PhaseAvailable, Info: info})
	bridge.SyncSkipped("1.2.0", 1)
	bridge.SyncSkipped("1.2.0", 2)
	bridge.SyncSkipped("", 3)
	bridge.SyncSkipped("1.2.0", 2) // 旧设置事件不得改变托盘
	bridge.HandleState(update.State{Revision: 2, Phase: update.PhaseDownloading, Info: info, Progress: &update.Progress{Percent: 10}})
	bridge.HandleState(update.State{Revision: 3, Phase: update.PhaseDownloading, Info: info, Progress: &update.Progress{Percent: 50}})
	bridge.SyncSkipped("1.2.0", 4)
	bridge.HandleState(update.State{Revision: 4, Phase: update.PhaseVerifying, Info: info, Progress: &update.Progress{Percent: 100}})
	// 乱序旧事件应直接忽略
	bridge.HandleState(update.State{Revision: 2, Phase: update.PhaseAvailable, Info: info})
	bridge.HandleState(update.State{Revision: 5, Phase: update.PhaseReady, Info: info})

	mu.Lock()
	emittedLen := len(emitted)
	mu.Unlock()
	if emittedLen != 5 {
		t.Fatalf("emitted count = %d, want 5", emittedLen)
	}
	// 仅在 available(1), skip(1.2.0), unskip(""), downloading(2), ready(5) 触发 5 次托盘刷新。
	if got := trayRefreshes.Load(); got != 5 {
		t.Fatalf("trayRefreshes = %d, want 5", got)
	}

	// 处于就绪/下载等活跃更新阶段时，过期的检查回执不得写入。
	bridge.ShowTrayNotice(trayNoticeFailed, time.Second)
	if bridge.Notice() != trayNoticeNone {
		t.Fatalf("expected ShowTrayNotice ignored during ready phase, got %v", bridge.Notice())
	}

	// 验证瞬态回执在真实 5 秒倒计时到期后自动恢复，且无残留定时器泄漏。
	t.Run("transient tray notice expires cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var refreshes atomic.Int32
			noticeBridge := newUpdateStateBridge(
				update.State{Revision: 6, Phase: update.PhaseUpToDate},
				"",
				4,
				nil,
				func() { refreshes.Add(1) },
			)
			defer noticeBridge.Stop()

			// 不高于初始 settingsRev 的跳过事件应被忽略。
			noticeBridge.SyncSkipped("1.2.0", 4)
			if refreshes.Load() != 0 {
				t.Fatalf("stale settings revision triggered tray refresh: %d", refreshes.Load())
			}

			noticeBridge.ShowTrayNotice(trayNoticeUpToDate, trayCheckNoticeDuration)
			if noticeBridge.Notice() != trayNoticeUpToDate {
				t.Fatalf("Notice = %v, want trayNoticeUpToDate", noticeBridge.Notice())
			}
			if refreshes.Load() != 1 {
				t.Fatalf("expected immediate tray refresh when notice shown, got %d", refreshes.Load())
			}

			time.Sleep(trayCheckNoticeDuration - time.Millisecond)
			synctest.Wait()
			if noticeBridge.Notice() != trayNoticeUpToDate {
				t.Fatalf("notice expired early: got %v", noticeBridge.Notice())
			}

			time.Sleep(time.Millisecond)
			synctest.Wait()
			if noticeBridge.Notice() != trayNoticeNone {
				t.Fatalf("expected notice to expire back to none, got %v", noticeBridge.Notice())
			}
			if refreshes.Load() != 2 {
				t.Fatalf("expected tray refresh after notice expiry, got %d want 2", refreshes.Load())
			}
		})
	})
}

func TestRunTrayUpdateCheckBehavior(t *testing.T) {
	t.Run("opens updater window when update is available without setting notice", func(t *testing.T) {
		opened := 0
		var notices []trayCheckNotice
		runTrayUpdateCheck(
			context.Background(),
			func(context.Context) (update.Info, error) {
				return update.Info{HasUpdate: true, LatestVersion: "1.2.0"}, nil
			},
			func() { opened++ },
			func(n trayCheckNotice) { notices = append(notices, n) },
		)
		if opened != 1 || len(notices) != 0 {
			t.Fatalf("opened=%d notices=%v, want opened=1 notices=[]", opened, notices)
		}
	})

	t.Run("stays silent and shows tray up-to-date notice when no update is available", func(t *testing.T) {
		opened := 0
		var notices []trayCheckNotice
		runTrayUpdateCheck(
			context.Background(),
			func(context.Context) (update.Info, error) {
				return update.Info{HasUpdate: false, LatestVersion: "1.1.4"}, nil
			},
			func() { opened++ },
			func(n trayCheckNotice) { notices = append(notices, n) },
		)
		if opened != 0 || len(notices) != 1 || notices[0] != trayNoticeUpToDate {
			t.Fatalf("opened=%d notices=%v, want opened=0 notices=[upToDate]", opened, notices)
		}
	})

	t.Run("stays silent and shows tray failure notice on network error", func(t *testing.T) {
		opened := 0
		var notices []trayCheckNotice
		runTrayUpdateCheck(
			context.Background(),
			func(context.Context) (update.Info, error) {
				return update.Info{}, errors.New("timeout")
			},
			func() { opened++ },
			func(n trayCheckNotice) { notices = append(notices, n) },
		)
		if opened != 0 || len(notices) != 1 || notices[0] != trayNoticeFailed {
			t.Fatalf("opened=%d notices=%v, want opened=0 notices=[failed]", opened, notices)
		}
	})

	t.Run("ignores context cancellation silently", func(t *testing.T) {
		opened := 0
		var notices []trayCheckNotice
		runTrayUpdateCheck(
			context.Background(),
			func(context.Context) (update.Info, error) {
				return update.Info{}, context.Canceled
			},
			func() { opened++ },
			func(n trayCheckNotice) { notices = append(notices, n) },
		)
		if opened != 0 || len(notices) != 0 {
			t.Fatalf("opened=%d notices=%v, want both empty", opened, notices)
		}
	})
}

type fakeUpdaterWindow struct {
	mu           sync.Mutex
	centerCount  int
	showCount    int
	focusCount   int
	closingHook  func(*application.WindowEvent)
	runtimeReady func(*application.WindowEvent)
}

func (f *fakeUpdaterWindow) Center() {
	f.mu.Lock()
	f.centerCount++
	f.mu.Unlock()
}

func (f *fakeUpdaterWindow) Show() application.Window {
	f.mu.Lock()
	f.showCount++
	f.mu.Unlock()
	return nil
}

func (f *fakeUpdaterWindow) Focus() {
	f.mu.Lock()
	f.focusCount++
	f.mu.Unlock()
}

func (f *fakeUpdaterWindow) RegisterHook(eventType events.WindowEventType, cb func(*application.WindowEvent)) func() {
	f.mu.Lock()
	if eventType == events.Common.WindowClosing {
		f.closingHook = cb
	}
	f.mu.Unlock()
	return func() {}
}

func (f *fakeUpdaterWindow) OnWindowEvent(eventType events.WindowEventType, cb func(*application.WindowEvent)) func() {
	f.mu.Lock()
	if eventType == events.Common.WindowRuntimeReady {
		f.runtimeReady = cb
	}
	f.mu.Unlock()
	return func() {}
}

func (f *fakeUpdaterWindow) triggerRuntimeReady() {
	f.mu.Lock()
	cb := f.runtimeReady
	f.mu.Unlock()
	if cb != nil {
		cb(application.NewWindowEvent())
	}
}

func (f *fakeUpdaterWindow) triggerClosing() bool {
	f.mu.Lock()
	cb := f.closingHook
	f.mu.Unlock()
	ev := application.NewWindowEvent()
	if cb != nil {
		cb(ev)
	}
	return ev.IsCancelled()
}

func TestUpdaterWindowLifecycleSingletonAndLockedClose(t *testing.T) {
	dlStarted := make(chan struct{})
	dlRelease := make(chan struct{})
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dl.zip" {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(dlStarted)
			select {
			case <-r.Context().Done():
			case <-dlRelease:
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": "v2.0.0",
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v2.0.0",
			"assets": [{
				"name": "tunnelkit-2.0.0-windows-amd64.zip",
				"browser_download_url": "%s/dl.zip",
				"size": 1048576,
				"digest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			}]
		}`, srv.URL)
	}))
	defer srv.Close()
	defer close(dlRelease)

	checker := update.NewChecker(
		"1.0.0",
		update.WithHTTPClient(srv.Client()),
		update.WithReleaseURLs(srv.URL),
		update.WithProxyPrefix(""),
		update.WithPlatform("windows", "amd64"),
		update.WithAssetURLValidator(func(string, string, string) bool { return true }),
	)
	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("Check failed: %v", err)
	}

	var (
		created      []*fakeUpdaterWindow
		activateHits int
	)
	ctrl := newUpdaterWindowWithConfig(updaterWindowConfig{
		checker: checker,
		createWindow: func(bool) updaterWindowView {
			w := &fakeUpdaterWindow{}
			created = append(created, w)
			return w
		},
		activate: func() { activateHits++ },
		runOnUI:  func(fn func()) { fn() },
	})

	// 首次打开创建窗口；未 ready 前不提前显示。
	ctrl.Open()
	if len(created) != 1 {
		t.Fatalf("created windows = %d, want 1", len(created))
	}
	w1 := created[0]
	if w1.showCount != 0 {
		t.Fatalf("window must stay hidden until WindowRuntimeReady, showCount=%d", w1.showCount)
	}

	// 运行时就绪后居中并激活显示。
	w1.triggerRuntimeReady()
	if w1.centerCount != 1 || w1.showCount != 1 || w1.focusCount != 1 || activateHits != 1 {
		t.Fatalf("after ready: center=%d show=%d focus=%d activate=%d", w1.centerCount, w1.showCount, w1.focusCount, activateHits)
	}

	// 重复打开只聚焦已有窗口，不重复创建、不重新居中。
	ctrl.Open()
	if len(created) != 1 || w1.centerCount != 1 || w1.focusCount != 2 || activateHits != 2 {
		t.Fatalf("second Open mutated unexpectedly: created=%d center=%d focus=%d activate=%d",
			len(created), w1.centerCount, w1.focusCount, activateHits)
	}

	// 下载锁定阶段拒绝关闭。
	dlDone := make(chan struct{})
	go func() {
		_, _ = checker.Download(context.Background(), nil)
		close(dlDone)
	}()
	<-dlStarted
	if !w1.triggerClosing() {
		t.Fatal("WindowClosing must be cancelled during downloading phase")
	}

	// 取消下载回到 available 后允许关闭并清空单例句柄。
	checker.CancelDownload()
	<-dlDone
	if w1.triggerClosing() {
		t.Fatal("WindowClosing should be allowed once back in available phase")
	}

	// 关闭后再次 Open 应重新创建新窗口。
	ctrl.Open()
	if len(created) != 2 {
		t.Fatalf("created windows after close + reopen = %d, want 2", len(created))
	}

	// AllowClose 放行退出时关闭。
	ctrl.AllowClose()
	if created[1].triggerClosing() {
		t.Fatal("WindowClosing must not cancel after AllowClose")
	}
}

func TestRunAutoUpdateCheckIsSilentAndRespectsToggle(t *testing.T) {
	t.Run("disabled autoCheckUpdate skips network check", func(t *testing.T) {
		checked := false
		runAutoUpdateCheck(
			context.Background(),
			0,
			func() (profile.AppSettings, error) {
				return profile.AppSettings{Theme: "system", AutoCheckUpdate: false}, nil
			},
			nil,
			func(context.Context) (update.Info, error) {
				checked = true
				return update.Info{HasUpdate: true, LatestVersion: "1.2.0"}, nil
			},
		)
		if checked {
			t.Fatal("expected no network check when autoCheckUpdate is disabled")
		}
	})

	t.Run("enabled autoCheckUpdate checks silently even when a newer version is available", func(t *testing.T) {
		checked := false
		runAutoUpdateCheck(
			context.Background(),
			0,
			func() (profile.AppSettings, error) {
				return profile.AppSettings{Theme: "system", AutoCheckUpdate: true}, nil
			},
			nil,
			func(context.Context) (update.Info, error) {
				checked = true
				return update.Info{HasUpdate: true, LatestVersion: "1.3.0"}, nil
			},
		)
		if !checked {
			t.Fatal("expected silent background check to run when autoCheckUpdate is enabled")
		}
	})

	t.Run("cancelled context aborts during delay", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		checked := false
		runAutoUpdateCheck(
			ctx,
			time.Hour,
			func() (profile.AppSettings, error) { return profile.DefaultSettings(), nil },
			nil,
			func(context.Context) (update.Info, error) {
				checked = true
				return update.Info{}, nil
			},
		)
		if checked {
			t.Fatal("cancelled context must not run check")
		}
	})
}
