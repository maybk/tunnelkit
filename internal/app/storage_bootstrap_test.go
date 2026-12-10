package app

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/helperclient"
	"tunnelkit/internal/migration"
	"tunnelkit/internal/profile"
	"tunnelkit/internal/storage"
	"tunnelkit/internal/vpn"
)

type stubSessionConn struct {
	events   chan helperclient.Message
	stopOnce sync.Once
}

func (c *stubSessionConn) Events() <-chan helperclient.Message { return c.events }
func (c *stubSessionConn) Answer(context.Context, string, string, bool) error {
	return nil
}
func (c *stubSessionConn) Stop(context.Context) error {
	c.stopOnce.Do(func() {
		c.events <- helperclient.Message{
			Event: &fortivpn.Event{Phase: fortivpn.PhaseDisconnected},
		}
		close(c.events)
	})
	return nil
}
func (c *stubSessionConn) Close() error {
	return nil
}

type stubBootstrapLauncher struct {
	attachFn func(context.Context, helperclient.Ticket) (vpn.Conn, *fortivpn.Event, error)
}

func (l *stubBootstrapLauncher) Launch(context.Context, helperclient.LaunchRequest) (vpn.Conn, helperclient.Ticket, error) {
	return nil, helperclient.Ticket{}, errors.New("unexpected Launch during adopt test")
}

func (l *stubBootstrapLauncher) Attach(ctx context.Context, t helperclient.Ticket) (vpn.Conn, *fortivpn.Event, error) {
	return l.attachFn(ctx, t)
}

func TestLegacyV11BootstrapMigrationEndToEnd(t *testing.T) {
	// 先用当前仓库在临时目录生成合法加密密文、主密钥与会话票据，再组装成真实 v1.1.x 扁平布局目录。
	seedRoot := t.TempDir()
	seedStore := profile.NewStore(seedRoot)
	saved, err := seedStore.Save(profile.Input{
		Name:     "总部网关",
		Host:     "vpn.example.com",
		Username: "alice",
		Password: "migrated-password-123",
	})
	if err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	if _, err := seedStore.PatchSettings(profile.SettingsPatch{Theme: new("dark")}); err != nil {
		t.Fatalf("seed PatchSettings: %v", err)
	}
	seedTickets := helperclient.NewTicketStore(seedRoot)
	wantTicket := helperclient.Ticket{
		Endpoint:    "/tmp/tunnelkit-legacy-adopt.sock",
		Token:       "migrated-ipc-token",
		PID:         4321,
		ProfileID:   saved.ID,
		ProfileName: saved.Name,
		StartedAt:   "2026-12-09T09:00:00Z",
	}
	if err := seedTickets.Save(wantTicket); err != nil {
		t.Fatalf("seed TicketStore.Save: %v", err)
	}

	// 将生成的数据拆成 v1.1.x 旧路径，且把 profiles.json / secrets.json 降成旧无封套格式模拟跨多版本升级。
	legacyRoot := t.TempDir()
	copyFileBytes(t, storage.SecretKeyPath(seedRoot), filepath.Join(legacyRoot, "secret.key"))
	copyFileBytes(t, storage.SettingsPath(seedRoot), filepath.Join(legacyRoot, "settings.json"))
	copyFileBytes(t, storage.SessionPath(seedRoot), filepath.Join(legacyRoot, "run", "session.json"))
	writeUnversionedPayload(t, storage.ProfilesPath(seedRoot), filepath.Join(legacyRoot, "profiles.json"))
	writeUnversionedPayload(t, storage.SecretsPath(seedRoot), filepath.Join(legacyRoot, "secrets.json"))
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(legacyRoot, "secret.key"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 执行与 app.Run 完全一致的同步启动流水线。
	if err := storage.PrepareRoot(legacyRoot); err != nil {
		t.Fatalf("PrepareRoot: %v", err)
	}
	report, err := migration.Run(legacyRoot)
	if err != nil {
		t.Fatalf("migration.Run: %v", err)
	}
	if len(report.Moved) != 5 || len(report.UpgradedEnvelopes) != 2 {
		t.Fatalf("unexpected migration report: %+v", report)
	}
	if err := storage.HardenExistingLayout(legacyRoot); err != nil {
		t.Fatalf("HardenExistingLayout: %v", err)
	}
	if storage.HasBroadPermissions(storage.SecretKeyPath(legacyRoot)) {
		t.Fatal("expected HardenExistingLayout to tighten migrated secret.key permissions")
	}

	store := profile.NewStore(legacyRoot)

	conn := &stubSessionConn{events: make(chan helperclient.Message, 1)}
	var attachedTicket helperclient.Ticket
	vpnSvc := vpn.NewService(legacyRoot, store, &stubBootstrapLauncher{
		attachFn: func(_ context.Context, ticket helperclient.Ticket) (vpn.Conn, *fortivpn.Event, error) {
			attachedTicket = ticket
			return conn, &fortivpn.Event{Phase: fortivpn.PhaseConnected}, nil
		},
	})

	// 验证配置、密码、应用设置均无缝可用。
	list, err := store.List()
	if err != nil || len(list) != 1 || !list[0].HasPassword {
		t.Fatalf("List after migration = (%+v, %v)", list, err)
	}
	gotProf, gotPwd, err := store.GetWithPassword(saved.ID)
	if err != nil || gotProf.Name != saved.Name || gotPwd != "migrated-password-123" {
		t.Fatalf("GetWithPassword after migration = (%+v, %q, %v)", gotProf, gotPwd, err)
	}
	gotSettings, err := store.GetSettings()
	if err != nil || gotSettings.Theme != "dark" {
		t.Fatalf("GetSettings after migration = (%+v, %v)", gotSettings, err)
	}

	// 在接入会话打开日志流之前，验证 ClearLog 对尚不存在日志走快路径不建 logs/ 目录。
	if err := vpnSvc.ClearLog(saved.ID); err != nil {
		t.Fatalf("ClearLog(missing) err = %v", err)
	}
	if _, err := os.Lstat(storage.LogsDir(legacyRoot)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ClearLog on missing log must not create logs/, stat err = %v", err)
	}

	// 验证旧 run/session.json 迁至 state/session.json 后可被 vpn.Service.Recover 无缝解密接管，
	// 并通过 Shutdown 等待事件流协程与日志句柄完整退出，避免与 Windows TempDir 清理竞态。
	st := vpnSvc.Recover(context.Background())
	if st.Status != vpn.StatusConnected || attachedTicket.Token != wantTicket.Token {
		t.Fatalf("Recover after migration = (%+v, attached=%+v)", st, attachedTicket)
	}
	if err := vpnSvc.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown after Recover err = %v", err)
	}
}

func TestBootstrapRecoversPendingBackupCommitBeforeReadingSettings(t *testing.T) {
	// 构造一份已经提交 commit.json 但尚未把暂存设置与配置落位的崩溃现场。
	root := t.TempDir()
	seedRoot := t.TempDir()
	seedStore := profile.NewStore(seedRoot)
	saved, err := seedStore.Save(profile.Input{
		Name:     "恢复测试网关",
		Host:     "recover.example.com",
		Username: "alice",
		Password: "recover-password",
	})
	if err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	if _, err := seedStore.PatchSettings(profile.SettingsPatch{Theme: new("dark")}); err != nil {
		t.Fatalf("seed PatchSettings: %v", err)
	}

	restoreDir := storage.BackupRestoreDir(root)
	if err := storage.EnsureManagedDir(root, restoreDir); err != nil {
		t.Fatalf("EnsureManagedDir: %v", err)
	}
	copyFileBytes(t, storage.ProfilesPath(seedRoot), filepath.Join(restoreDir, "stage-profiles-boot"))
	copyFileBytes(t, storage.SettingsPath(seedRoot), filepath.Join(restoreDir, "stage-settings-boot"))
	commitJSON := []byte(`{"schemaVersion":1,"entries":[{"target":"settings","stageName":"stage-settings-boot"},{"target":"profiles","stageName":"stage-profiles-boot"}]}`)
	if err := storage.WriteManagedFile(root, filepath.Join(restoreDir, "commit.json"), commitJSON); err != nil {
		t.Fatalf("write commit.json: %v", err)
	}

	// 模拟 app.Run 启动早期顺序：HardenExistingLayout -> NewStore -> RecoverPendingBackup -> GetSettings。
	if err := storage.HardenExistingLayout(root); err != nil {
		t.Fatalf("HardenExistingLayout: %v", err)
	}
	store := profile.NewStore(root)
	if err := store.RecoverPendingBackup(); err != nil {
		t.Fatalf("RecoverPendingBackup: %v", err)
	}
	settings, err := store.GetSettings()
	if err != nil || settings.Theme != "dark" {
		t.Fatalf("GetSettings after RecoverPendingBackup = (%+v, %v)", settings, err)
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].ID != saved.ID {
		t.Fatalf("List after RecoverPendingBackup = (%+v, %v)", list, err)
	}
	if _, err := os.Lstat(restoreDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected backup-restore dir cleaned after recovery, stat err = %v", err)
	}
}

func copyFileBytes(t *testing.T, src, dst string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dst, err)
	}
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", dst, err)
	}
}

func writeUnversionedPayload(t *testing.T, versionedSrc, legacyDst string) {
	t.Helper()
	raw, err := os.ReadFile(versionedSrc)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", versionedSrc, err)
	}
	payload, err := storage.DecodeDocument(raw, 1)
	if err != nil {
		t.Fatalf("DecodeDocument(%s): %v", versionedSrc, err)
	}
	if err := os.WriteFile(legacyDst, append(payload, '\n'), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", legacyDst, err)
	}
	if err := json.Unmarshal(payload, new(any)); err != nil {
		t.Fatalf("invalid payload extracted from %s: %v", versionedSrc, err)
	}
}
