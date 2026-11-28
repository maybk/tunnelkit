package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func checkerWithStagedUpdate(t *testing.T, applier ApplierFunc) *Checker {
	t.Helper()
	content := []byte("update test archive")
	archive := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(archive, content, 0o600); err != nil {
		t.Fatal(err)
	}
	info := Info{
		LatestVersion: "2.0.0", HasUpdate: true, CanSelfUpdate: true,
		AssetName: "test.zip", AssetURL: "https://example.test/test.zip",
		AssetSHA256: fmt.Sprintf("%x", sha256.Sum256(content)),
	}
	checker := NewChecker("1.1.4", WithApplier(applier),
		WithAssetURLValidator(func(rawURL, _, _ string) bool { return rawURL == info.AssetURL }),
	)
	checker.cachedInfo = &info
	checker.staged = &stagedUpdate{info: info, archivePath: archive, expectedSHA: info.AssetSHA256}
	t.Cleanup(checker.CleanupStaged)
	return checker
}

func TestDownloadCompletionDoesNotReleaseNewInstall(t *testing.T) {
	installing := make(chan struct{})
	release := make(chan struct{})
	checker := checkerWithStagedUpdate(t, func(context.Context, string, ProgressFunc) (func() error, error) {
		close(installing)
		<-release
		return nil, ErrElevationCancelled
	})
	installed := make(chan error, 1)
	defer func() {
		close(release)
		if err := <-installed; !errors.Is(err, ErrElevationCancelled) {
			t.Errorf("install error = %v", err)
		}
	}()

	_, err := checker.Download(t.Context(), func(p Progress) {
		if p.Stage == StageReady {
			go func() { installed <- checker.InstallAndRestart(t.Context()) }()
			<-installing
		}
	})
	if err != nil {
		t.Error(err)
	}
	if phase := checker.State().Phase; phase != PhaseInstalling {
		t.Errorf("phase while applier is active = %s, want %s", phase, PhaseInstalling)
	}
}

func TestInstallRejectsStagedReleaseAfterMetadataChanges(t *testing.T) {
	checker := checkerWithStagedUpdate(t, func(context.Context, string, ProgressFunc) (func() error, error) {
		t.Error("applier called for obsolete package")
		return nil, ErrElevationCancelled
	})
	newer := *checker.cachedInfo
	newer.LatestVersion = "3.0.0"
	checker.cachedInfo = &newer
	if err := checker.InstallAndRestart(t.Context()); !errors.Is(err, ErrUpdateNotReady) {
		t.Fatalf("install error = %v, want %v", err, ErrUpdateNotReady)
	}
}

func TestPrepareQuitCancelsDownloadAndWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := NewChecker("1.1.4")
		ctx, err := checker.beginUpdateWithDownloadCancel(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		wait := make(chan error, 1)
		go func() {
			_, err := checker.PrepareQuit(t.Context())
			wait <- err
		}()

		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("PrepareQuit did not cancel active download")
		}
		select {
		case err := <-wait:
			t.Fatalf("exit completed before download cleanup: %v", err)
		default:
		}

		checker.finishUpdate(false, false)
		if err := <-wait; err != nil {
			t.Fatal(err)
		}
		if _, err := checker.Download(t.Context(), nil); !errors.Is(err, ErrUpdateInProgress) {
			t.Fatalf("new download during exit = %v", err)
		}
	})
}

func TestPrepareQuitAndCancelWaitDuringVerifying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := NewChecker("1.1.4")
		ctx, err := checker.beginUpdateWithDownloadCancel(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		checker.mu.Lock()
		checker.lastProgress = &Progress{Stage: StageVerifying, Percent: 100}
		checker.mu.Unlock()

		if checker.CancelDownload() {
			t.Fatal("CancelDownload must reject cancellation during verifying stage")
		}

		wait := make(chan error, 1)
		go func() {
			_, err := checker.PrepareQuit(t.Context())
			wait <- err
		}()

		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatalf("PrepareQuit canceled download context during verifying: %v", ctx.Err())
		}
		select {
		case err := <-wait:
			t.Fatalf("PrepareQuit returned while verifying was active: %v", err)
		default:
		}

		checker.finishUpdate(false, false)
		if err := <-wait; err != nil {
			t.Fatal(err)
		}
	})
}

func TestPrepareQuitWaitsForInstallAndKeepsPackageOnFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		installing := make(chan struct{})
		release := make(chan struct{})
		checker := checkerWithStagedUpdate(t, func(ctx context.Context, _ string, _ ProgressFunc) (func() error, error) {
			close(installing)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, ErrElevationCancelled
			}
		})

		installed := make(chan error, 1)
		go func() { installed <- checker.InstallAndRestart(t.Context()) }()
		<-installing
		synctest.Wait()

		expired, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := checker.PrepareQuit(expired); !errors.Is(err, context.Canceled) {
			t.Fatalf("exit while installation is running = %v", err)
		}
		if phase := checker.State().Phase; phase != PhaseInstalling {
			t.Errorf("phase after failed exit = %q, want installing", phase)
		}

		close(release)
		if err := <-installed; !errors.Is(err, ErrElevationCancelled) {
			t.Fatal(err)
		}
		if phase := checker.State().Phase; phase != PhaseReady {
			t.Fatalf("phase after canceled authorization = %q, want ready", phase)
		}
		resume, err := checker.PrepareQuit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer resume()
		if err := checker.InstallAndRestart(t.Context()); !errors.Is(err, ErrUpdateInProgress) {
			t.Fatalf("new install during exit = %v", err)
		}
	})
}

func TestFinishUpdateRemovesObsoleteStagedDir(t *testing.T) {
	checker := checkerWithStagedUpdate(t, nil)
	stagedDir := filepath.Join(t.TempDir(), "obsolete-staged")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	checker.staged.tmpDir = stagedDir

	if _, err := checker.beginUpdateWithDownloadCancel(t.Context()); err != nil {
		t.Fatal(err)
	}
	newer := *checker.cachedInfo
	newer.LatestVersion = "3.0.0"
	checker.mu.Lock()
	checker.cachedInfo = &newer
	checker.mu.Unlock()

	finished := checker.finishUpdate(false, false)
	if finished.Phase != PhaseAvailable {
		t.Fatalf("finished phase = %q, want %q", finished.Phase, PhaseAvailable)
	}
	if checker.HasStagedUpdate() {
		t.Fatal("obsolete staged update was not cleared")
	}
	if _, err := os.Stat(stagedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("obsolete staged tmpDir still exists: err=%v", err)
	}
}
