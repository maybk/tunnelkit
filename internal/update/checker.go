// Package update 提供官方 GitHub 版本元数据与 SHA-256 校验检查、镜像加速下载回退、发布地址白名单校验、三端原地自更新与语义化版本比较。
package update

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	releaseRepoOwner           = "maybk"
	releaseRepoName            = "tunnelkit"
	defaultProxyPrefix         = "https://gh-proxy.com/"
	defaultReleaseDirectAPIURL = "https://api.github.com/repos/" + releaseRepoOwner + "/" + releaseRepoName + "/releases/latest"
	perSourceCheckTimeout      = 10 * time.Second
	maxReleaseResponseBytes    = 1 << 20 // 1 MiB
	sha256SumsAssetName        = "SHA256SUMS.txt"
)

var (
	ErrEmptyCurrentVersion = errors.New("无法读取当前应用版本")
	ErrNoPublishedRelease  = errors.New("更新源暂无已发布版本")
	ErrInvalidReleaseInfo  = errors.New("版本信息格式无效")
	ErrCheckUpdateFailed   = errors.New("检查版本更新失败，请稍后重试")
	ErrUpdateInProgress    = errors.New("正在执行版本更新，请勿重复操作")
	ErrSelfUpdateNotReady  = errors.New("当前平台或版本暂不支持应用内自动更新，请前往下载页手动更新")
	ErrDownloadUpdate      = errors.New("下载更新安装包失败，请稍后重试或前往下载页手动下载")
	ErrChecksumMismatch    = errors.New("更新安装包校验失败，已中止更新")
	ErrElevationCancelled  = errors.New("已取消管理员授权，更新未安装")
	ErrUpdateCancelled     = errors.New("已取消下载更新")
	ErrUpdateNotReady      = errors.New("更新包尚未下载就绪，请重新下载")
)

// Info 表示版本更新检查结果。
type Info struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	HasUpdate      bool   `json:"hasUpdate"`
	ReleaseURL     string `json:"releaseUrl,omitempty"`
	AssetName      string `json:"assetName,omitempty"`
	AssetURL       string `json:"assetUrl,omitempty"`
	AssetSize      int64  `json:"assetSize,omitempty"`
	AssetSHA256    string `json:"assetSha256,omitempty"`
	CanSelfUpdate  bool   `json:"canSelfUpdate"`
}

// Option 定义 Checker 的可选配置项。
type Option func(*Checker)

// WithHTTPClient 自定义更新检查所使用的 HTTP 客户端。
func WithHTTPClient(client *http.Client) Option {
	return func(c *Checker) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithReleaseURLs 自定义更新检查的候选接口列表（按优先级顺序尝试；测试中显式设置时默认禁用对真实 GitHub 的 302 降级，除非另行指定 WithReleaseLatestURL）。
func WithReleaseURLs(urls ...string) Option {
	return func(c *Checker) {
		if len(urls) > 0 {
			c.releaseURLs = slices.Clone(urls)
			c.customReleaseURLs = true
		}
	}
}

// WithReleaseLatestURL 自定义 302 重定向降级所用的 releases/latest 地址与资产下载基地址（主要用于测试）。
func WithReleaseLatestURL(latestURL, downloadBaseURL string) Option {
	return func(c *Checker) {
		c.releaseLatestURL = strings.TrimSpace(latestURL)
		if strings.TrimSpace(downloadBaseURL) != "" {
			c.downloadBaseURL = strings.TrimSpace(downloadBaseURL)
		}
	}
}

// WithReleaseURLValidator 自定义发布页跳转 URL 校验器（仅用于本地 httptest 测试覆盖）。
func WithReleaseURLValidator(validator func(rawURL, tag string) bool) Option {
	return func(c *Checker) {
		if validator != nil {
			c.releaseURLValidator = validator
		}
	}
}

// WithPlatform 自定义更新检查与资产匹配所使用的目标操作系统和架构（主要用于测试）。
func WithPlatform(goos, goarch string) Option {
	return func(c *Checker) {
		if goos != "" {
			c.goos = goos
		}
		if goarch != "" {
			c.goarch = goarch
		}
	}
}

// WithProxyPrefix 自定义下载加速源前缀（传空字符串可禁用加速前缀）。
func WithProxyPrefix(prefix string) Option {
	return func(c *Checker) {
		c.proxyPrefix = prefix
	}
}

// WithApplier 自定义安装包落盘后的平台安装器（主要用于测试）。
func WithApplier(applier ApplierFunc) Option {
	return func(c *Checker) {
		if applier != nil {
			c.applier = applier
		}
	}
}

// WithAssetURLValidator 自定义资产下载 URL 校验器（仅用于本地 httptest 测试覆盖）。
func WithAssetURLValidator(validator func(rawURL, tag, assetName string) bool) Option {
	return func(c *Checker) {
		if validator != nil {
			c.assetURLValidator = validator
		}
	}
}

// WithPreUpdateHook 注册执行应用内更新前的准备钩子（如自动断开当前 VPN 连接）。
func WithPreUpdateHook(fn func(context.Context) error) Option {
	return func(c *Checker) {
		if fn != nil {
			c.preUpdateHook = fn
		}
	}
}

// WithProgressListener 注册自更新进度广播监听器（如向前端发送事件）。
func WithProgressListener(fn ProgressFunc) Option {
	return func(c *Checker) {
		if fn != nil {
			c.progressListener = fn
		}
	}
}

// WithRestartHandler 自定义自更新完成后的进程重启处理器。
func WithRestartHandler(fn func(restartFn func() error) error) Option {
	return func(c *Checker) {
		if fn != nil {
			c.restartHandler = fn
		}
	}
}

// WithUpdateFinishedHook 注册自更新收尾回调；restarting=true 表示新进程已拉起并即将退出当前进程。
func WithUpdateFinishedHook(fn func(restarting bool)) Option {
	return func(c *Checker) {
		if fn != nil {
			c.updateFinishedHook = fn
		}
	}
}

// WithInstallMode 指定当前进程所属的安装形态（原地替换、Windows NSIS 安装版或不支持自更新的托管/只读形态）。
func WithInstallMode(mode InstallMode) Option {
	return func(c *Checker) {
		switch mode {
		case InstallModeInPlace, InstallModeWindowsInstaller, InstallModeUnsupported:
			c.installMode = mode
		}
	}
}

type inFlightCheck struct {
	done chan struct{}
	info Info
	err  error
}

// Checker 负责向 GitHub Releases 查询最新正式版本、判断是否存在更新并驱动应用内自更新。
type Checker struct {
	version             string
	goos                string
	goarch              string
	installMode         InstallMode
	proxyPrefix         string
	httpClient          *http.Client
	releaseURLs         []string
	customReleaseURLs   bool
	releaseLatestURL    string
	downloadBaseURL     string
	applier             ApplierFunc
	releaseURLValidator func(rawURL, tag string) bool
	assetURLValidator   func(rawURL, tag, assetName string) bool
	preUpdateHook       func(context.Context) error
	progressListener    ProgressFunc
	restartHandler      func(restartFn func() error) error
	updateFinishedHook  func(restarting bool)

	mu             sync.Mutex
	revision       uint64
	stateListener  StateFunc
	inFlightCheck  *inFlightCheck
	updateDone     chan struct{}
	closing        bool
	installing     bool
	restarting     bool
	downloadCancel context.CancelFunc
	staged         *stagedUpdate
	cachedInfo     *Info
	activeInfo     *Info
	lastProgress   *Progress
	lastCheckErr   string
	hasChecked     bool
}

func safeRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("stopped after 5 redirects")
	}
	if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return errors.New("refused insecure https to http redirect")
	}
	return nil
}

// NewChecker 创建版本更新检查器：版本元数据与 SHA-256 校验和仅从官方 GitHub 获取，
// 仅在下载二进制安装包时优先尝试加速镜像并支持自动回退官方源。
func NewChecker(version string, opts ...Option) *Checker {
	c := &Checker{
		version:             version,
		goos:                runtime.GOOS,
		goarch:              runtime.GOARCH,
		installMode:         InstallModeInPlace,
		proxyPrefix:         defaultProxyPrefix,
		httpClient:          &http.Client{Timeout: 15 * time.Second, CheckRedirect: safeRedirectPolicy},
		applier:             applyPlatformUpdate,
		releaseURLValidator: IsValidReleaseURL,
		assetURLValidator:   IsValidAssetDownloadURL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *Checker) effectiveReleaseURLs() []string {
	if len(c.releaseURLs) > 0 {
		return c.releaseURLs
	}
	return []string{defaultReleaseDirectAPIURL}
}

func (c *Checker) effectiveReleaseLatestURL() string {
	if c.releaseLatestURL != "" {
		return c.releaseLatestURL
	}
	if c.customReleaseURLs {
		return ""
	}
	return defaultReleaseLatestURL
}

func (c *Checker) effectiveDownloadBaseURL() string {
	if c.downloadBaseURL != "" {
		return c.downloadBaseURL
	}
	return defaultDownloadBaseURL
}

func (c *Checker) effectiveReleaseURLValidator() func(rawURL, tag string) bool {
	if c.releaseURLValidator != nil {
		return c.releaseURLValidator
	}
	return IsValidReleaseURL
}

func (c *Checker) effectiveAssetURLValidator() func(rawURL, tag, assetName string) bool {
	if c.assetURLValidator != nil {
		return c.assetURLValidator
	}
	return IsValidAssetDownloadURL
}

func (c *Checker) safeHTTPClient(minTimeout time.Duration) *http.Client {
	base := c.httpClient
	if base == nil {
		base = http.DefaultClient
	}
	cloned := *base
	if cloned.CheckRedirect == nil {
		cloned.CheckRedirect = safeRedirectPolicy
	}
	if minTimeout > 0 && cloned.Timeout > 0 && cloned.Timeout < minTimeout {
		cloned.Timeout = minTimeout
	}
	return &cloned
}

// Check 检查最新正式版本并与当前版本比较；并发调用将复用同一次在途请求。
func (c *Checker) Check(ctx context.Context) (Info, error) {
	current := strings.TrimPrefix(strings.TrimSpace(c.version), "v")
	if current == "" {
		c.mu.Lock()
		c.lastCheckErr = ErrEmptyCurrentVersion.Error()
		snap, listener := c.commitStateLocked()
		c.mu.Unlock()
		dispatchState(snap, listener)
		return Info{}, ErrEmptyCurrentVersion
	}

	c.mu.Lock()
	if existing := c.inFlightCheck; existing != nil {
		c.mu.Unlock()
		select {
		case <-existing.done:
			return existing.info, existing.err
		case <-ctx.Done():
			return Info{}, ctx.Err()
		}
	}
	flight := &inFlightCheck{done: make(chan struct{})}
	c.inFlightCheck = flight
	c.lastCheckErr = ""
	startSnap, startListener := c.commitStateLocked()
	c.mu.Unlock()
	dispatchState(startSnap, startListener)

	urls := c.effectiveReleaseURLs()

	var (
		checkedInfo Info
		checkErr    error
	)
	for _, endpoint := range urls {
		if err := ctx.Err(); err != nil {
			checkErr = err
			break
		}
		info, err := c.fetchReleaseFrom(ctx, endpoint, current)
		if err == nil {
			checkedInfo = info
			checkErr = nil
			break
		}
		checkErr = err
	}
	// API 返回 404 明确表示尚无正式发布；其余限流/网络/解析异常自动降级至官方 releases/latest 302 重定向。
	if checkErr != nil && !errors.Is(checkErr, context.Canceled) && !errors.Is(checkErr, ErrNoPublishedRelease) && c.effectiveReleaseLatestURL() != "" {
		slog.Warn("官方版本接口检查失败，降级使用官方重定向解析", "error", checkErr)
		if redirInfo, redirErr := c.fetchLatestViaRedirect(ctx, current); redirErr == nil {
			checkedInfo = redirInfo
			checkErr = nil
		} else if errors.Is(redirErr, context.Canceled) || errors.Is(redirErr, ErrNoPublishedRelease) {
			checkErr = redirErr
		}
	}
	if checkErr == nil && checkedInfo.LatestVersion == "" {
		checkErr = ErrCheckUpdateFailed
	}

	var obsoleteTmpDir string
	c.mu.Lock()
	if c.inFlightCheck == flight {
		c.inFlightCheck = nil
	}
	if checkErr == nil {
		copied := checkedInfo
		c.cachedInfo = &copied
		c.hasChecked = true
		c.lastCheckErr = ""
		if c.updateDone == nil && c.staged != nil && !c.stagedMatchesLocked(checkedInfo) {
			obsoleteTmpDir = c.staged.tmpDir
			c.staged = nil
		}
	} else if !errors.Is(checkErr, context.Canceled) {
		c.lastCheckErr = checkErr.Error()
	}
	flight.info = checkedInfo
	flight.err = checkErr
	close(flight.done)
	endSnap, endListener := c.commitStateLocked()
	c.mu.Unlock()

	if obsoleteTmpDir != "" {
		_ = os.RemoveAll(obsoleteTmpDir)
	}
	dispatchState(endSnap, endListener)

	if checkErr != nil {
		return Info{}, checkErr
	}
	return checkedInfo, nil
}
