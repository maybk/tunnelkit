package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestCheckerStateCheckTransitionsAndRevisionMonotonicity(t *testing.T) {
	var failReq atomic.Bool
	var latestTag atomic.Value
	latestTag.Store("v1.0.0")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failReq.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		tag := latestTag.Load().(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": %q,
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/%s",
			"assets": []
		}`, tag, tag)
	}))
	defer srv.Close()

	var (
		mu       sync.Mutex
		observed []State
	)
	var checker *Checker
	checker = NewChecker(
		"1.0.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithProxyPrefix(""),
		WithStateListener(func(st State) {
			// 验证监听器回调时不持有内部锁：此处直接调用 State() 不应死锁。
			_ = checker.State()
			mu.Lock()
			observed = append(observed, st)
			mu.Unlock()
		}),
	)

	if st := checker.State(); st.Phase != PhaseIdle || st.Revision != 0 {
		t.Fatalf("initial state = %+v, want idle rev=0", st)
	}

	// 1) 无更新 -> checking -> upToDate
	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("Check up-to-date failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseUpToDate || st.Error != "" || st.Info == nil || st.Info.HasUpdate {
		t.Fatalf("state after up-to-date check = %+v", st)
	}

	// 2) 检查失败 -> checking -> failed
	failReq.Store(true)
	if _, err := checker.Check(context.Background()); !errors.Is(err, ErrCheckUpdateFailed) {
		t.Fatalf("Check failure err = %v, want ErrCheckUpdateFailed", err)
	}
	if st := checker.State(); st.Phase != PhaseFailed || st.Error == "" {
		t.Fatalf("state after failed check = %+v", st)
	}

	// 3) 发现新版本 -> checking -> available
	failReq.Store(false)
	latestTag.Store("v1.1.0")
	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("Check available failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseAvailable || st.Info == nil || st.Info.LatestVersion != "1.1.0" {
		t.Fatalf("state after available check = %+v", st)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(observed) < 6 {
		t.Fatalf("expected >= 6 state notifications, got %d", len(observed))
	}
	for i := 1; i < len(observed); i++ {
		if observed[i].Revision <= observed[i-1].Revision {
			t.Fatalf("revisions not strictly increasing at %d: prev=%d curr=%d", i, observed[i-1].Revision, observed[i].Revision)
		}
	}
}

func TestCheckerStateCheckDoesNotDowngradeDownloadingOrReady(t *testing.T) {
	payload := []byte("state-machine-archive-bytes")
	sumBytes := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sumBytes[:])

	downloadStarted := make(chan struct{})
	releaseDownload := make(chan struct{})
	checkDuringReadyStarted := make(chan struct{})
	releaseCheckDuringReady := make(chan struct{})
	var blockCheck atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:8])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-downloadStarted:
			default:
				close(downloadStarted)
			}
			<-releaseDownload
			_, _ = w.Write(payload[8:])
			return
		}
		if blockCheck.Load() {
			select {
			case <-checkDuringReadyStarted:
			default:
				close(checkDuringReadyStarted)
			}
			<-releaseCheckDuringReady
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": "v2.0.0",
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v2.0.0",
			"assets": [{
				"name": "tunnelkit-2.0.0-windows-amd64.zip",
				"browser_download_url": "%s/maybk/tunnelkit/releases/download/v2.0.0/tunnelkit-2.0.0-windows-amd64.zip",
				"size": %d,
				"digest": "sha256:%s"
			}]
		}`, srv.URL, len(payload), expectedSHA)
	}))
	defer srv.Close()

	checker := NewChecker(
		"1.0.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithProxyPrefix(""),
		WithPlatform("windows", "amd64"),
		WithAssetURLValidator(func(rawURL, _, _ string) bool {
			return strings.HasPrefix(rawURL, srv.URL+"/")
		}),
	)

	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("initial Check failed: %v", err)
	}

	dlErrCh := make(chan error, 1)
	go func() {
		_, err := checker.Download(context.Background(), nil)
		dlErrCh <- err
	}()
	<-downloadStarted

	// 下载进行中发起 Check，状态不得回退到 checking。
	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("Check during Download failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseDownloading {
		t.Fatalf("phase during Download after Check = %q, want downloading", st.Phase)
	}

	close(releaseDownload)
	if err := <-dlErrCh; err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseReady || st.Progress == nil || st.Progress.Stage != StageReady {
		t.Fatalf("state after Download = %+v, want phase=ready", st)
	}

	// 已就绪阶段发起 Check，检查进行中阶段必须维持 ready 不回退到 checking。
	blockCheck.Store(true)
	checkDone := make(chan error, 1)
	go func() {
		_, err := checker.Check(context.Background())
		checkDone <- err
	}()
	<-checkDuringReadyStarted
	if st := checker.State(); st.Phase != PhaseReady {
		t.Fatalf("phase during Check while ready = %q, want ready", st.Phase)
	}
	close(releaseCheckDuringReady)
	if err := <-checkDone; err != nil {
		t.Fatalf("Check while ready failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseReady {
		t.Fatalf("phase after Check matched same version = %q, want ready", st.Phase)
	}
}

func TestCheckerStateCancelDownloadAndInstallFailureRecovery(t *testing.T) {
	payload := []byte("cancel-and-install-failure-payload")
	sumBytes := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sumBytes[:])

	var blockDownload atomic.Bool
	blockDownload.Store(true)
	started := make(chan struct{})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			if blockDownload.Load() {
				w.Header().Set("Content-Length", "1048576")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("chunk"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				close(started)
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"tag_name": "v2.1.0",
			"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v2.1.0",
			"assets": [{
				"name": "tunnelkit-2.1.0-windows-amd64.zip",
				"browser_download_url": "%s/maybk/tunnelkit/releases/download/v2.1.0/tunnelkit-2.1.0-windows-amd64.zip",
				"size": %d,
				"digest": "sha256:%s"
			}]
		}`, srv.URL, len(payload), expectedSHA)
	}))
	defer srv.Close()

	checker := NewChecker(
		"2.0.0",
		WithHTTPClient(srv.Client()),
		WithReleaseURLs(srv.URL),
		WithProxyPrefix(""),
		WithPlatform("windows", "amd64"),
		WithAssetURLValidator(func(rawURL, _, _ string) bool {
			return strings.HasPrefix(rawURL, srv.URL+"/")
		}),
		WithApplier(func(_ context.Context, _ string, _ ProgressFunc) (func() error, error) {
			return nil, ErrElevationCancelled
		}),
	)

	if _, err := checker.Check(context.Background()); err != nil {
		t.Fatalf("Check failed: %v", err)
	}

	// 取消下载应回到 available。
	dlErrCh := make(chan error, 1)
	go func() {
		_, err := checker.Download(context.Background(), nil)
		dlErrCh <- err
	}()
	<-started
	if !checker.CancelDownload() {
		t.Fatal("expected CancelDownload to return true")
	}
	if err := <-dlErrCh; !errors.Is(err, ErrUpdateCancelled) {
		t.Fatalf("Download after cancel = %v, want ErrUpdateCancelled", err)
	}
	if st := checker.State(); st.Phase != PhaseAvailable || st.Progress != nil {
		t.Fatalf("state after cancelled download = %+v, want phase=available progress=nil", st)
	}

	// 重新下载至 ready，安装因取消授权失败后应回到 ready。
	blockDownload.Store(false)
	if _, err := checker.Download(context.Background(), nil); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if st := checker.State(); st.Phase != PhaseReady {
		t.Fatalf("state after download = %q, want ready", st.Phase)
	}
	if err := checker.InstallAndRestart(context.Background()); !errors.Is(err, ErrElevationCancelled) {
		t.Fatalf("InstallAndRestart = %v, want ErrElevationCancelled", err)
	}
	if st := checker.State(); st.Phase != PhaseReady || !checker.HasStagedUpdate() {
		t.Fatalf("state after failed install = %+v (staged=%v), want ready with staged preserved", st, checker.HasStagedUpdate())
	}
	if !PhaseDownloading.IsLocked() || !PhaseVerifying.IsLocked() || !PhaseInstalling.IsLocked() || PhaseReady.IsLocked() || PhaseAvailable.IsLocked() {
		t.Fatal("Phase.IsLocked returned unexpected values")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCheckerCheckDeduplicatesConcurrentRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hits atomic.Int32
		entered := make(chan struct{})
		release := make(chan struct{})

		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if hits.Add(1) == 1 {
					close(entered)
				}
				<-release
				body := `{
					"tag_name": "v1.2.0",
					"html_url": "https://github.com/maybk/tunnelkit/releases/tag/v1.2.0",
					"assets": []
				}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			}),
		}

		checker := NewChecker(
			"1.1.0",
			WithHTTPClient(client),
			WithReleaseURLs("https://api.github.com/repos/maybk/tunnelkit/releases/latest"),
			WithProxyPrefix(""),
		)

		const workers = 4
		results := make(chan Info, workers)
		errs := make(chan error, workers)

		go func() {
			info, err := checker.Check(t.Context())
			results <- info
			errs <- err
		}()
		<-entered

		for range workers - 1 {
			go func() {
				info, err := checker.Check(t.Context())
				results <- info
				errs <- err
			}()
		}

		// 等待其余并发调用全部进入 Check 并挂载到同一在途请求后再放行响应，消除调度竞态。
		synctest.Wait()
		select {
		case err := <-errs:
			t.Fatalf("concurrent Check returned before in-flight response was released: %v", err)
		default:
		}

		close(release)
		for range workers {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent Check failed: %v", err)
			}
			if info := <-results; info.LatestVersion != "1.2.0" || !info.HasUpdate {
				t.Fatalf("unexpected concurrent Check info: %+v", info)
			}
		}
		if got := hits.Load(); got != 1 {
			t.Fatalf("HTTP hits = %d, want 1 (singleflight)", got)
		}
	})
}
