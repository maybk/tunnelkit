package profile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tunnelkit/internal/storage"
)

func TestBackupCommitCrashBeforeCommitRecordPreservesOriginalState(t *testing.T) {
	srcRoot := t.TempDir()
	srcStore := NewStore(srcRoot)
	incoming, err := srcStore.Save(Input{
		Name:     "新配置",
		Host:     "new.example.com",
		Port:     443,
		Username: "alice",
		Password: "new-secret-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.PatchSettings(SettingsPatch{Theme: new("dark")}); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "backup.zip")
	if _, err := srcStore.ExportBackupArchive(zipPath, BackupExportOptions{
		IncludeSecrets: true,
		Passphrase:     "CrashTestPass#2026",
	}); err != nil {
		t.Fatal(err)
	}

	dstRoot := t.TempDir()
	dstStore := NewStore(dstRoot)
	orig, err := dstStore.Save(Input{
		Name:     "旧配置",
		Host:     "old.example.com",
		Port:     443,
		Username: "olduser",
		Password: "old-secret-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dstStore.PatchSettings(SettingsPatch{Theme: new("light")}); err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("injected crash after stage")
	dstStore.backupCommitHook = func(stage string) error {
		if stage == "after_stage" {
			return sentinel
		}
		return nil
	}

	_, err = dstStore.ImportBackupArchive(zipPath, BackupImportOptions{
		Mode:           BackupImportModeReplace,
		RestoreSecrets: true,
		Passphrase:     "CrashTestPass#2026",
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("应返回注入错误，实际: %v", err)
	}
	dstStore.backupCommitHook = nil

	// 原状态应毫发无损，且不残留未提交暂存目录。
	reopened := NewStore(dstRoot)
	if err := reopened.RecoverPendingBackup(); err != nil {
		t.Fatalf("启动恢复失败: %v", err)
	}
	list, err := reopened.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != orig.ID || list[0].ID == incoming.ID {
		t.Fatalf("提交点前崩溃不应改变原配置列表: %+v", list)
	}
	if _, pwd, err := reopened.GetWithPassword(orig.ID); err != nil || pwd != "old-secret-password" {
		t.Fatalf("提交点前崩溃不应改变原密码: pwd=%q err=%v", pwd, err)
	}
	if settings, err := reopened.GetSettings(); err != nil || settings.Theme != "light" {
		t.Fatalf("提交点前崩溃不应改变原设置: %+v err=%v", settings, err)
	}
	if _, err := os.Stat(storage.BackupRestoreDir(dstRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("清理后不应残留 backup-restore 目录，实际 stat err=%v", err)
	}
}

func TestBackupCommitCrashAfterCommitRecordRollsForwardIdempotently(t *testing.T) {
	stages := []string{
		"after_commit_record",
		"after_apply_secrets",
		"after_apply_settings",
	}

	srcRoot := t.TempDir()
	srcStore := NewStore(srcRoot)
	incoming, err := srcStore.Save(Input{
		Name:     "恢复配置",
		Host:     "restore.example.com",
		Port:     10443,
		Username: "bob",
		Password: "restored-password-xyz",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.PatchSettings(SettingsPatch{Theme: new("dark"), AutoCheckUpdate: new(false)}); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "rollforward.zip")
	if _, err := srcStore.ExportBackupArchive(zipPath, BackupExportOptions{
		IncludeSecrets: true,
		Passphrase:     "RollForward#2026",
	}); err != nil {
		t.Fatal(err)
	}

	for _, crashStage := range stages {
		t.Run(crashStage, func(t *testing.T) {
			dstRoot := t.TempDir()
			dstStore := NewStore(dstRoot)
			if _, err := dstStore.Save(Input{
				Name:     "原配置",
				Host:     "legacy.example.com",
				Port:     443,
				Username: "legacy",
				Password: "legacy-password",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := dstStore.PatchSettings(SettingsPatch{Theme: new("light"), AutoCheckUpdate: new(true)}); err != nil {
				t.Fatal(err)
			}

			crashErr := errors.New("simulated power loss at " + crashStage)
			dstStore.backupCommitHook = func(stage string) error {
				if stage == crashStage {
					return crashErr
				}
				return nil
			}
			_, err := dstStore.ImportBackupArchive(zipPath, BackupImportOptions{
				Mode:           BackupImportModeReplace,
				RestoreSecrets: true,
				Passphrase:     "RollForward#2026",
			})
			if !errors.Is(err, crashErr) {
				t.Fatalf("应触发注入崩溃 %q，实际: %v", crashStage, err)
			}

			// 模拟进程重启：新建 Store 实例并通过 List() 懒触发或 RecoverPendingBackup() 主动前滚。
			restarted := NewStore(dstRoot)
			if err := restarted.RecoverPendingBackup(); err != nil {
				t.Fatalf("前滚恢复失败 (%s): %v", crashStage, err)
			}

			list, err := restarted.List()
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 || list[0].ID != incoming.ID || !list[0].HasPassword {
				t.Fatalf("前滚恢复后配置不完整 (%s): %+v", crashStage, list)
			}
			if _, pwd, err := restarted.GetWithPassword(incoming.ID); err != nil || pwd != "restored-password-xyz" {
				t.Fatalf("前滚恢复后密码不匹配 (%s): pwd=%q err=%v", crashStage, pwd, err)
			}
			settings, err := restarted.GetSettings()
			if err != nil {
				t.Fatal(err)
			}
			if settings.Theme != "dark" || settings.AutoCheckUpdate {
				t.Fatalf("前滚恢复后设置未同步 (%s): %+v", crashStage, settings)
			}
			if _, err := os.Stat(storage.BackupRestoreDir(dstRoot)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("前滚完成后应清理事务目录 (%s)，stat err=%v", crashStage, err)
			}
		})
	}
}

func TestBackupCommitSweepsOrphanStageFilesOnStartup(t *testing.T) {
	root := t.TempDir()
	restoreDir := storage.BackupRestoreDir(root)
	if err := storage.EnsureManagedDir(root, restoreDir); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(restoreDir, "stage-profiles-orphan")
	if err := os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewStore(root)
	// 不显式调用 RecoverPendingBackup，验证任意常规读取也能自动清扫孤儿暂存。
	if _, err := store.List(); err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("孤儿暂存文件应被清理，stat err=%v", err)
	}
	if _, err := os.Stat(restoreDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("空事务目录应被移除，stat err=%v", err)
	}
}
