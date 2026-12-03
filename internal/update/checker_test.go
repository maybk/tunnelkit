package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckerFallbackAndValidation(t *testing.T) {
	var proxyCalls, directCalls atomic.Int32

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := proxyCalls.Add(1)
		if n == 1 {
			// 第一次模拟加速源返回恶意钓鱼跳转地址，应被拒绝并触发回退。
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tag_name":"v0.2.0","html_url":"https://evil.example.com/maybk/tunnelkit/releases/tag/v0.2.0"}`))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxySrv.Close()

	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.1.1","html_url":"https://github.com/maybk/tunnelkit/releases/tag/v0.1.1"}`))
	}))
	defer directSrv.Close()

	checker := NewChecker(
		"0.1.0",
		WithHTTPClient(directSrv.Client()),
		WithReleaseURLs(proxySrv.URL, directSrv.URL),
	)

	got, err := checker.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !got.HasUpdate || got.CurrentVersion != "0.1.0" || got.LatestVersion != "0.1.1" {
		t.Fatalf("unexpected Info: %+v", got)
	}
	if got.ReleaseURL != "https://github.com/maybk/tunnelkit/releases/tag/v0.1.1" {
		t.Fatalf("unexpected ReleaseURL: %q", got.ReleaseURL)
	}
	if proxyCalls.Load() != 1 || directCalls.Load() != 1 {
		t.Fatalf("expected proxy=1 and direct=1 calls, got proxy=%d direct=%d", proxyCalls.Load(), directCalls.Load())
	}

	// 当前版本已是最新时，HasUpdate 应为 false。
	checkerUpToDate := NewChecker(
		"0.1.1",
		WithHTTPClient(directSrv.Client()),
		WithReleaseURLs(directSrv.URL),
	)
	upToDate, err := checkerUpToDate.Check(context.Background())
	if err != nil {
		t.Fatalf("Check up-to-date failed: %v", err)
	}
	if upToDate.HasUpdate || upToDate.LatestVersion != "0.1.1" {
		t.Fatalf("expected HasUpdate=false, got %+v", upToDate)
	}
}

func TestVersionAndReleaseURLHelpers(t *testing.T) {
	if !IsNewerVersion("0.1.0", "0.1.1") {
		t.Fatal("expected 0.1.1 > 0.1.0")
	}
	if !IsNewerVersion("0.1.0-rc.1", "0.1.0") {
		t.Fatal("expected stable 0.1.0 > prerelease 0.1.0-rc.1")
	}
	if IsNewerVersion("0.1.0", "0.1.0-rc.1") {
		t.Fatal("expected prerelease 0.1.0-rc.1 not newer than stable 0.1.0")
	}
	if IsNewerVersion("0.2.0", "0.1.9") {
		t.Fatal("expected 0.1.9 not newer than 0.2.0")
	}

	if !IsValidReleaseURL("https://github.com/maybk/tunnelkit/releases/tag/v0.1.1", "v0.1.1") {
		t.Fatal("expected valid release URL to pass")
	}
	invalidURLs := []string{
		"http://github.com/maybk/tunnelkit/releases/tag/v0.1.1",
		"https://github.com/other/tunnelkit/releases/tag/v0.1.1",
		"https://github.com/maybk/tunnelkit/releases/tag/v0.1.2",
		"https://github.com/maybk/tunnelkit/releases/tag/v0.1.1?redirect=1",
		"https://github.com/maybk/tunnelkit/releases/tag/v0.1.1#frag",
	}
	for _, u := range invalidURLs {
		if IsValidReleaseURL(u, "v0.1.1") {
			t.Fatalf("expected invalid release URL %q to be rejected", u)
		}
	}

	validAssetURL := "https://github.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-macos-arm64.dmg"
	if !IsValidAssetDownloadURL(validAssetURL, "v0.2.1", "tunnelkit-0.2.1-macos-arm64.dmg") {
		t.Fatal("expected valid asset download URL to pass")
	}
	invalidAssetURLs := []string{
		"http://github.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-macos-arm64.dmg",
		"https://evil.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-macos-arm64.dmg",
		"https://github.com/maybk/tunnelkit/releases/download/v0.2.0/tunnelkit-0.2.1-macos-arm64.dmg",
		"https://github.com/maybk/tunnelkit/releases/download/v0.2.1/other.dmg",
		validAssetURL + "?token=1",
	}
	for _, u := range invalidAssetURLs {
		if IsValidAssetDownloadURL(u, "v0.2.1", "tunnelkit-0.2.1-macos-arm64.dmg") {
			t.Fatalf("expected invalid asset download URL %q to be rejected", u)
		}
	}

	if got := ExpectedAssetNames("0.2.1", "darwin", "amd64"); len(got) != 2 || got[0] != "tunnelkit-0.2.1-macos-amd64.dmg" {
		t.Fatalf("unexpected darwin amd64 asset names: %v", got)
	}
	if got := ExpectedAssetNames("0.2.1", "windows", "arm64"); len(got) != 1 || got[0] != "tunnelkit-0.2.1-windows-arm64.zip" {
		t.Fatalf("unexpected windows arm64 asset names: %v", got)
	}
	if got := ExpectedAssetNamesForMode("0.2.1", "windows", "amd64", InstallModeWindowsInstaller); len(got) != 1 || got[0] != "tunnelkit-0.2.1-windows-amd64-setup.exe" {
		t.Fatalf("unexpected windows amd64 installer asset names: %v", got)
	}
	if got := ExpectedAssetNamesForMode("0.2.1", "windows", "arm64", InstallModeWindowsInstaller); len(got) != 1 || got[0] != "tunnelkit-0.2.1-windows-arm64-setup.exe" {
		t.Fatalf("unexpected windows arm64 installer asset names: %v", got)
	}
	if got := ExpectedAssetNamesForMode("0.2.1", "windows", "amd64", InstallModeUnsupported); got != nil {
		t.Fatalf("expected nil asset names for unsupported install mode, got %v", got)
	}
	if got := ExpectedAssetNames("0.2.1", "linux", "arm64"); len(got) != 1 || got[0] != "tunnelkit-0.2.1-linux-arm64.tar.gz" {
		t.Fatalf("unexpected linux arm64 asset names: %v", got)
	}
	if got := ExpectedAssetNames("0.2.1", "freebsd", "amd64"); got != nil {
		t.Fatalf("expected nil for unsupported platform, got %v", got)
	}

	sum := strings.Repeat("d", 64)
	if got, ok := ParseSHA256Digest("SHA256:" + strings.ToUpper(sum)); !ok || got != sum {
		t.Fatalf("unexpected ParseSHA256Digest: %q (ok=%v)", got, ok)
	}
	if got, ok := ParseSHA256Digest("invalid"); ok || got != "" {
		t.Fatalf("expected empty digest for invalid input, got %q (ok=%v)", got, ok)
	}
	if got, ok := ParseSHA256Sums("# comment\n"+sum+" *pkg.zip\n", "pkg.zip"); !ok || got != sum {
		t.Fatalf("unexpected ParseSHA256Sums: %q (ok=%v)", got, ok)
	}
}

func TestCheckerResolvesPlatformAssetsAndSHA256SumsFallback(t *testing.T) {
	dmgSum := strings.Repeat("a", 64)
	winSum := strings.Repeat("b", 64)
	linuxSum := strings.Repeat("c", 64)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/maybk/tunnelkit/releases/download/v0.2.1/SHA256SUMS.txt" {
			_, _ = fmt.Fprintf(w, "%s  tunnelkit-0.2.1-linux-amd64.tar.gz\n", linuxSum)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": "v0.2.1",
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v0.2.1",
			"assets": [
				{
					"name": "tunnelkit-0.2.1-macos-arm64.dmg",
					"browser_download_url": "https://github.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-macos-arm64.dmg",
					"size": 9175575,
					"digest": "sha256:%s"
				},
				{
					"name": "tunnelkit-0.2.1-windows-amd64.zip",
					"browser_download_url": "https://github.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-windows-amd64.zip",
					"size": 7824646,
					"digest": "sha256:%s"
				},
				{
					"name": "tunnelkit-0.2.1-linux-amd64.tar.gz",
					"browser_download_url": "https://github.com/maybk/tunnelkit/releases/download/v0.2.1/tunnelkit-0.2.1-linux-amd64.tar.gz",
					"size": 7683232,
					"digest": ""
				},
				{
					"name": "SHA256SUMS.txt",
					"browser_download_url": "%s/maybk/tunnelkit/releases/download/v0.2.1/SHA256SUMS.txt",
					"size": 128
				}
			]
		}`, dmgSum, winSum, srv.URL)
	}))
	defer srv.Close()

	allowTestAssets := WithAssetURLValidator(func(rawURL, _, _ string) bool {
		return strings.HasPrefix(rawURL, "https://github.com/maybk/tunnelkit/releases/download/") ||
			strings.HasPrefix(rawURL, srv.URL+"/")
	})

	macChecker := NewChecker(
		"0.2.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithPlatform("darwin", "arm64"),
		allowTestAssets,
	)
	macInfo, err := macChecker.Check(context.Background())
	if err != nil {
		t.Fatalf("mac Check failed: %v", err)
	}
	if !macInfo.CanSelfUpdate || macInfo.AssetName != "tunnelkit-0.2.1-macos-arm64.dmg" || macInfo.AssetSHA256 != dmgSum {
		t.Fatalf("unexpected macInfo: %+v", macInfo)
	}

	winChecker := NewChecker(
		"0.2.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithPlatform("windows", "amd64"),
		allowTestAssets,
	)
	winInfo, err := winChecker.Check(context.Background())
	if err != nil {
		t.Fatalf("win Check failed: %v", err)
	}
	if !winInfo.CanSelfUpdate || winInfo.AssetName != "tunnelkit-0.2.1-windows-amd64.zip" || winInfo.AssetSHA256 != winSum {
		t.Fatalf("unexpected winInfo: %+v", winInfo)
	}

	linuxChecker := NewChecker(
		"0.2.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithPlatform("linux", "amd64"),
		allowTestAssets,
	)
	linuxInfo, err := linuxChecker.Check(context.Background())
	if err != nil {
		t.Fatalf("linux Check failed: %v", err)
	}
	if !linuxInfo.CanSelfUpdate || linuxInfo.AssetName != "tunnelkit-0.2.1-linux-amd64.tar.gz" || linuxInfo.AssetSHA256 != linuxSum {
		t.Fatalf("unexpected linuxInfo (SHA256SUMS fallback): %+v", linuxInfo)
	}
}

func TestSafeRedirectPolicyBlocksHTTPSDowngradeAndExcessHops(t *testing.T) {
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.9.9","html_url":"https://github.com/maybk/tunnelkit/releases/tag/v0.9.9"}`))
	}))
	defer httpTarget.Close()

	httpsRedirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpTarget.URL, http.StatusFound)
	}))
	defer httpsRedirect.Close()

	checker := NewChecker(
		"0.1.0",
		WithHTTPClient(httpsRedirect.Client()),
		WithReleaseURLs(httpsRedirect.URL),
	)
	if _, err := checker.Check(context.Background()); err == nil {
		t.Fatal("expected https -> http redirect downgrade to be rejected")
	}

	req, _ := http.NewRequest(http.MethodGet, "https://example.com/6", nil)
	via := make([]*http.Request, 5)
	for i := range via {
		via[i], _ = http.NewRequest(http.MethodGet, fmt.Sprintf("https://example.com/%d", i), nil)
	}
	if err := safeRedirectPolicy(req, via); err == nil {
		t.Fatal("expected >5 redirects to be rejected")
	}
}

func TestCheckerOfficialOnlyMetadataAndSumsNeverUseProxy(t *testing.T) {
	defaultChecker := NewChecker("1.0.0")
	urls := defaultChecker.effectiveReleaseURLs()
	if len(urls) != 1 || urls[0] != defaultReleaseDirectAPIURL {
		t.Fatalf("default release URLs must be official-only, got %v", urls)
	}

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer proxySrv.Close()

	linuxSum := strings.Repeat("e", 64)
	var officialSrv *httptest.Server
	officialSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/maybk/tunnelkit/releases/download/v1.2.0/SHA256SUMS.txt" {
			_, _ = fmt.Fprintf(w, "%s  tunnelkit-1.2.0-linux-amd64.tar.gz\n", linuxSum)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": "v1.2.0",
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v1.2.0",
			"assets": [
				{
					"name": "tunnelkit-1.2.0-linux-amd64.tar.gz",
					"browser_download_url": "%s/maybk/tunnelkit/releases/download/v1.2.0/tunnelkit-1.2.0-linux-amd64.tar.gz",
					"size": 1024
				},
				{
					"name": "SHA256SUMS.txt",
					"browser_download_url": "%s/maybk/tunnelkit/releases/download/v1.2.0/SHA256SUMS.txt",
					"size": 128
				}
			]
		}`, officialSrv.URL, officialSrv.URL)
	}))
	defer officialSrv.Close()

	checker := NewChecker(
		"1.1.0",
		WithHTTPClient(officialSrv.Client()),
		WithReleaseURLs(officialSrv.URL),
		WithProxyPrefix(proxySrv.URL+"/"),
		WithPlatform("linux", "amd64"),
		WithAssetURLValidator(func(rawURL, _, _ string) bool {
			return strings.HasPrefix(rawURL, officialSrv.URL+"/")
		}),
	)

	info, err := checker.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !info.CanSelfUpdate || info.AssetSHA256 != linuxSum {
		t.Fatalf("unexpected info: %+v", info)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy must never be contacted for release metadata or SHA256SUMS.txt, got %d hits", proxyHits.Load())
	}
}

func TestCheckerAPIRateLimitFallsBackToOfficialRedirectAnd404DoesNot(t *testing.T) {
	winSum := strings.Repeat("9", 64)
	var apiStatus atomic.Int32
	var redirectHits atomic.Int32
	var redirectTarget atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			w.WriteHeader(int(apiStatus.Load()))
		case "/releases/latest":
			redirectHits.Add(1)
			http.Redirect(w, r, redirectTarget.Load().(string), http.StatusFound)
		case "/releases/download/v1.3.0/SHA256SUMS.txt":
			_, _ = fmt.Fprintf(w, "%s  tunnelkit-1.3.0-windows-amd64.zip\n", winSum)
		default:
			t.Errorf("unexpected request path (redirect must not be followed): %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	newTestChecker := func() *Checker {
		return NewChecker(
			"1.2.0",
			WithHTTPClient(srv.Client()),
			WithReleaseURLs(srv.URL+"/api/latest"),
			WithReleaseLatestURL(srv.URL+"/releases/latest", srv.URL+"/releases/download"),
			WithPlatform("windows", "amd64"),
			WithReleaseURLValidator(func(rawURL, tag string) bool {
				return rawURL == srv.URL+"/maybk/tunnelkit/releases/tag/"+tag
			}),
			WithAssetURLValidator(func(rawURL, _, _ string) bool {
				return strings.HasPrefix(rawURL, srv.URL+"/releases/download/")
			}),
		)
	}

	// 1. API 返回 403 限流 -> 降级官方 302 重定向，且不跟随跳转到 HTML 页。
	apiStatus.Store(http.StatusForbidden)
	redirectTarget.Store(srv.URL + "/maybk/tunnelkit/releases/tag/v1.3.0")
	info, err := newTestChecker().Check(context.Background())
	if err != nil {
		t.Fatalf("expected 403 fallback to succeed, got %v", err)
	}
	if !info.HasUpdate || info.LatestVersion != "1.3.0" || !info.CanSelfUpdate || info.AssetSHA256 != winSum {
		t.Fatalf("unexpected fallback info: %+v", info)
	}
	if redirectHits.Load() != 1 {
		t.Fatalf("expected 1 redirect fallback hit, got %d", redirectHits.Load())
	}

	// 2. API 返回 404 -> 直接返回 ErrNoPublishedRelease，绝不触发 302 降级。
	apiStatus.Store(http.StatusNotFound)
	_, err = newTestChecker().Check(context.Background())
	if !errors.Is(err, ErrNoPublishedRelease) {
		t.Fatalf("expected ErrNoPublishedRelease on 404, got %v", err)
	}
	if redirectHits.Load() != 1 {
		t.Fatalf("404 must not trigger redirect fallback, got %d hits", redirectHits.Load())
	}

	// 3. API 返回 503 且 302 指向 /releases（尚无正式发布）-> ErrNoPublishedRelease。
	apiStatus.Store(http.StatusServiceUnavailable)
	redirectTarget.Store(srv.URL + "/maybk/tunnelkit/releases")
	_, err = newTestChecker().Check(context.Background())
	if !errors.Is(err, ErrNoPublishedRelease) {
		t.Fatalf("expected ErrNoPublishedRelease when latest redirects to /releases, got %v", err)
	}

	// 4. API 返回 503 且 302 指向非法域名 -> 拒绝。
	redirectTarget.Store("https://evil.example.com/maybk/tunnelkit/releases/tag/v9.9.9")
	if _, err = newTestChecker().Check(context.Background()); err == nil {
		t.Fatal("expected malicious 302 Location to be rejected")
	}
}

func TestCheckFetchesSHA256SumsAtMostOnceAcrossCandidates(t *testing.T) {
	const universalSum = "1111111111111111111111111111111111111111111111111111111111111111"
	var sumsHits atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"tag_name":"v1.4.0",
				"html_url":"` + srv.URL + `/maybk/tunnelkit/releases/tag/v1.4.0",
				"assets":[
					{"name":"tunnelkit-1.4.0-macos-arm64.dmg","browser_download_url":"` + srv.URL + `/releases/download/v1.4.0/tunnelkit-1.4.0-macos-arm64.dmg","size":1024},
					{"name":"tunnelkit-1.4.0-macos-universal.dmg","browser_download_url":"` + srv.URL + `/releases/download/v1.4.0/tunnelkit-1.4.0-macos-universal.dmg","size":2048},
					{"name":"SHA256SUMS.txt","browser_download_url":"` + srv.URL + `/releases/download/v1.4.0/SHA256SUMS.txt","size":128}
				]
			}`))
		case "/releases/download/v1.4.0/SHA256SUMS.txt":
			sumsHits.Add(1)
			_, _ = w.Write([]byte(universalSum + "  tunnelkit-1.4.0-macos-universal.dmg\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	checker := NewChecker(
		"1.3.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL+"/api/latest"),
		WithPlatform("darwin", "arm64"),
		WithReleaseURLValidator(func(rawURL, tag string) bool {
			return rawURL == srv.URL+"/maybk/tunnelkit/releases/tag/"+tag
		}),
		WithAssetURLValidator(func(rawURL, _, _ string) bool {
			return strings.HasPrefix(rawURL, srv.URL+"/releases/download/")
		}),
	)

	info, err := checker.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if info.AssetName != "tunnelkit-1.4.0-macos-universal.dmg" || info.AssetSHA256 != universalSum || !info.CanSelfUpdate {
		t.Fatalf("unexpected resolved asset: %+v", info)
	}
	if got := sumsHits.Load(); got != 1 {
		t.Fatalf("SHA256SUMS.txt fetched %d times, want 1", got)
	}
}

func TestCheckerInstallModeAssetSelectionAndUnsupported(t *testing.T) {
	setupSum := strings.Repeat("1", 64)
	zipSum := strings.Repeat("2", 64)
	var sumsHits atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{
				"tag_name": "v1.5.0",
				"html_url": "%s/maybk/tunnelkit/releases/tag/v1.5.0",
				"assets": [
					{
						"name": "tunnelkit-1.5.0-windows-amd64-setup.exe",
						"browser_download_url": "%s/releases/download/v1.5.0/tunnelkit-1.5.0-windows-amd64-setup.exe",
						"size": 12000000,
						"digest": "sha256:%s"
					},
					{
						"name": "tunnelkit-1.5.0-windows-amd64.zip",
						"browser_download_url": "%s/releases/download/v1.5.0/tunnelkit-1.5.0-windows-amd64.zip",
						"size": 8000000,
						"digest": "sha256:%s"
					},
					{
						"name": "SHA256SUMS.txt",
						"browser_download_url": "%s/releases/download/v1.5.0/SHA256SUMS.txt",
						"size": 256
					}
				]
			}`, srv.URL, srv.URL, setupSum, srv.URL, zipSum, srv.URL)
		case "/api/fail":
			w.WriteHeader(http.StatusForbidden)
		case "/releases/latest":
			http.Redirect(w, r, srv.URL+"/maybk/tunnelkit/releases/tag/v1.5.0", http.StatusFound)
		case "/releases/download/v1.5.0/SHA256SUMS.txt":
			sumsHits.Add(1)
			_, _ = fmt.Fprintf(w, "%s  tunnelkit-1.5.0-windows-amd64-setup.exe\n%s  tunnelkit-1.5.0-windows-amd64.zip\n", setupSum, zipSum)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	baseOpts := func(apiPath string, mode InstallMode) []Option {
		return []Option{
			WithHTTPClient(srv.Client()),
			WithReleaseURLs(srv.URL + apiPath),
			WithReleaseLatestURL(srv.URL+"/releases/latest", srv.URL+"/releases/download"),
			WithPlatform("windows", "amd64"),
			WithInstallMode(mode),
			WithReleaseURLValidator(func(rawURL, tag string) bool {
				return rawURL == srv.URL+"/maybk/tunnelkit/releases/tag/"+tag
			}),
			WithAssetURLValidator(func(rawURL, _, _ string) bool {
				return strings.HasPrefix(rawURL, srv.URL+"/releases/download/")
			}),
		}
	}

	// 1. Windows 安装版在 API 与重定向降级下均匹配 *-setup.exe。
	for _, apiPath := range []string{"/api/latest", "/api/fail"} {
		info, err := NewChecker("1.4.0", baseOpts(apiPath, InstallModeWindowsInstaller)...).Check(context.Background())
		if err != nil {
			t.Fatalf("Check(%s, installer) failed: %v", apiPath, err)
		}
		if !info.HasUpdate || !info.CanSelfUpdate || info.AssetName != "tunnelkit-1.5.0-windows-amd64-setup.exe" || info.AssetSHA256 != setupSum {
			t.Fatalf("unexpected installer info (%s): %+v", apiPath, info)
		}
	}

	// 2. Windows 便携版匹配 *.zip。
	portableInfo, err := NewChecker("1.4.0", baseOpts("/api/latest", InstallModeInPlace)...).Check(context.Background())
	if err != nil {
		t.Fatalf("Check(portable) failed: %v", err)
	}
	if !portableInfo.HasUpdate || !portableInfo.CanSelfUpdate || portableInfo.AssetName != "tunnelkit-1.5.0-windows-amd64.zip" || portableInfo.AssetSHA256 != zipSum {
		t.Fatalf("unexpected portable info: %+v", portableInfo)
	}

	// 3. Scoop / 只读目录等不支持自更新形态：仍提示有新版本并保留发布页地址，但关闭 CanSelfUpdate 且不拉取 SHA256SUMS.txt。
	beforeSums := sumsHits.Load()
	for _, apiPath := range []string{"/api/latest", "/api/fail"} {
		info, err := NewChecker("1.4.0", baseOpts(apiPath, InstallModeUnsupported)...).Check(context.Background())
		if err != nil {
			t.Fatalf("Check(%s, unsupported) failed: %v", apiPath, err)
		}
		if !info.HasUpdate || info.CanSelfUpdate || info.ReleaseURL == "" {
			t.Fatalf("unexpected unsupported info (%s): %+v", apiPath, info)
		}
	}
	if sumsHits.Load() != beforeSums {
		t.Fatalf("unsupported mode must not fetch SHA256SUMS.txt, hits increased from %d to %d", beforeSums, sumsHits.Load())
	}
}
