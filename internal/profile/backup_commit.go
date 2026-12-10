package profile

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tunnelkit/internal/storage"
)

const (
	backupCommitFileName      = "commit.json"
	backupCommitStagePrefix   = "stage-"
	backupCommitSchemaVersion = 1
	maxBackupCommitSize       = 64 << 10 // 64 KiB

	backupTargetSecrets  = "secrets"
	backupTargetSettings = "settings"
	backupTargetProfiles = "profiles"
)

type backupCommitRecord struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Entries       []backupCommitEntry `json:"entries"`
}

type backupCommitEntry struct {
	Target    string `json:"target"`
	StageName string `json:"stageName"`
}

type backupStagedWrite struct {
	target string
	data   []byte
}

// RecoverPendingBackup 显式检查并完成上次异常中断遗留的跨子域备份提交事务，
// 同时清理未提交的孤儿暂存文件；供应用启动早期与恢复测试调用。
func (s *Store) RecoverPendingBackup() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.backupCommitChecked = false
	return s.ensureBackupCommitRecoveredLocked()
}

func (s *Store) ensureBackupCommitRecoveredLocked() error {
	if s.backupCommitChecked {
		return nil
	}
	restoreDir := storage.BackupRestoreDir(s.rootDir)
	if _, err := storage.StatDirNoFollow(restoreDir); errors.Is(err, fs.ErrNotExist) {
		s.backupCommitChecked = true
		return nil
	} else if err != nil {
		return fmt.Errorf("检查备份恢复事务目录失败: %w", err)
	}

	commitPath := filepath.Join(restoreDir, backupCommitFileName)
	raw, _, err := storage.ReadRegularFileBounded(commitPath, maxBackupCommitSize)
	if errors.Is(err, fs.ErrNotExist) {
		// commit.json 未落盘说明崩溃发生在提交点之前，直接清理孤儿暂存文件并保留原状态。
		sweepOrphanBackupStagesLocked(restoreDir)
		_ = os.Remove(restoreDir)
		s.backupCommitChecked = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取备份提交记录失败: %w", err)
	}

	var record backupCommitRecord
	if err := json.Unmarshal(bytes.TrimSpace(storage.StripUTF8BOM(raw)), &record); err != nil {
		return fmt.Errorf("解析备份提交记录失败: %w", err)
	}
	if record.SchemaVersion != backupCommitSchemaVersion || len(record.Entries) == 0 {
		return errors.New("备份提交记录格式无效")
	}
	if err := s.applyBackupCommitRecordLocked(restoreDir, commitPath, record); err != nil {
		return err
	}
	s.backupCommitChecked = true
	return nil
}

// commitBackupWritesLocked 使用前滚 WAL 在 config/ 与 secrets/ 之间原子提交多个受管文件：
// 所有暂存文件落盘刷盘并写入 commit.json 后即进入不可逆前滚阶段，崩溃重启后可幂等补完剩余重命名。
func (s *Store) commitBackupWritesLocked(writes []backupStagedWrite) error {
	if len(writes) == 0 {
		return nil
	}
	restoreDir := storage.BackupRestoreDir(s.rootDir)
	if err := storage.EnsureManagedDir(s.rootDir, restoreDir); err != nil {
		return fmt.Errorf("准备备份提交目录失败: %w", err)
	}

	// 预先校验全部目标父目录和目标节点，避免写完 commit.json 后才暴露路径非法或符号链接目标。
	for _, w := range writes {
		targetPath, err := s.resolveBackupCommitTarget(w.target)
		if err != nil {
			return err
		}
		if err := storage.EnsureManagedDir(s.rootDir, filepath.Dir(targetPath)); err != nil {
			return fmt.Errorf("准备配置目标目录失败: %w", err)
		}
		if err := verifyCommitTargetRegularOrAbsent(targetPath); err != nil {
			return fmt.Errorf("校验备份提交目标失败: %w", err)
		}
	}

	stagedPaths := make([]string, 0, len(writes))
	entries := make([]backupCommitEntry, 0, len(writes))
	cleanupStages := func() {
		for _, p := range stagedPaths {
			_ = os.Remove(p)
		}
		_ = os.Remove(restoreDir)
	}

	for _, w := range writes {
		stagePath, err := storage.WritePrivateStagedFile(restoreDir, backupCommitStagePrefix+w.target+"-*", w.data)
		if err != nil {
			cleanupStages()
			return fmt.Errorf("写入备份暂存文件失败: %w", err)
		}
		stagedPaths = append(stagedPaths, stagePath)
		entries = append(entries, backupCommitEntry{
			Target:    w.target,
			StageName: filepath.Base(stagePath),
		})
	}
	if err := s.runBackupCommitHook("after_stage"); err != nil {
		cleanupStages()
		return err
	}
	_ = storage.SyncDir(restoreDir)

	record := backupCommitRecord{
		SchemaVersion: backupCommitSchemaVersion,
		Entries:       entries,
	}
	commitBytes, err := marshalIndentedJSON(record)
	if err != nil {
		cleanupStages()
		return fmt.Errorf("编码备份提交记录失败: %w", err)
	}
	commitPath := filepath.Join(restoreDir, backupCommitFileName)
	// 一旦 commit.json 落盘，事务即提交，若后续任意一步失败都应保持未完成状态等待下次前滚。
	s.backupCommitChecked = false
	if err := storage.WriteManagedFile(s.rootDir, commitPath, commitBytes); err != nil {
		cleanupStages()
		return fmt.Errorf("写入备份提交记录失败: %w", err)
	}
	if err := s.runBackupCommitHook("after_commit_record"); err != nil {
		return err
	}
	if err := s.applyBackupCommitRecordLocked(restoreDir, commitPath, record); err != nil {
		return err
	}
	s.backupCommitChecked = true
	return nil
}

func (s *Store) applyBackupCommitRecordLocked(restoreDir, commitPath string, record backupCommitRecord) error {
	for _, entry := range record.Entries {
		if err := validateCommitStageName(entry.StageName); err != nil {
			return err
		}
		targetPath, err := s.resolveBackupCommitTarget(entry.Target)
		if err != nil {
			return err
		}
		if err := storage.EnsureManagedDir(s.rootDir, filepath.Dir(targetPath)); err != nil {
			return fmt.Errorf("恢复备份目标目录失败: %w", err)
		}
		if err := verifyCommitTargetRegularOrAbsent(targetPath); err != nil {
			return fmt.Errorf("恢复备份目标节点无效: %w", err)
		}

		stagePath := filepath.Join(restoreDir, entry.StageName)
		if _, err := storage.StatRegularNoFollow(stagePath); errors.Is(err, fs.ErrNotExist) {
			// 暂存文件已消失时，若目标文件已存在则视为上次崩前已完成该步原子重命名（幂等跳过）。
			if _, targetErr := storage.StatRegularNoFollow(targetPath); targetErr != nil {
				return fmt.Errorf("备份暂存文件缺失且目标未落位 (%s): %w", entry.Target, targetErr)
			}
		} else if err != nil {
			return fmt.Errorf("校验备份暂存文件失败 (%s): %w", entry.Target, err)
		} else {
			if err := storage.RenameWithRetry(stagePath, targetPath); err != nil {
				return fmt.Errorf("提交备份目标文件失败 (%s): %w", entry.Target, err)
			}
			_ = storage.SyncDir(filepath.Dir(targetPath))
		}
		if err := s.runBackupCommitHook("after_apply_" + entry.Target); err != nil {
			return err
		}
	}

	if err := os.Remove(commitPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("清理备份提交记录失败: %w", err)
	}
	_ = storage.SyncDir(restoreDir)
	sweepOrphanBackupStagesLocked(restoreDir)
	_ = os.Remove(restoreDir)
	return nil
}

func (s *Store) resolveBackupCommitTarget(target string) (string, error) {
	switch target {
	case backupTargetSecrets:
		return storage.SecretsPath(s.rootDir), nil
	case backupTargetSettings:
		return s.settingsPath, nil
	case backupTargetProfiles:
		return s.path, nil
	default:
		return "", fmt.Errorf("未知的备份提交目标 %q", target)
	}
}

func validateCommitStageName(stageName string) error {
	if stageName == "" ||
		!strings.HasPrefix(stageName, backupCommitStagePrefix) ||
		strings.ContainsAny(stageName, `/\`) ||
		filepath.Base(stageName) != stageName {
		return fmt.Errorf("备份暂存文件名无效: %q", stageName)
	}
	return nil
}

func verifyCommitTargetRegularOrAbsent(targetPath string) error {
	if _, err := storage.StatDirNoFollow(filepath.Dir(targetPath)); err != nil {
		return err
	}
	_, err := storage.StatRegularNoFollow(targetPath)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func sweepOrphanBackupStagesLocked(restoreDir string) {
	entries, err := os.ReadDir(restoreDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, backupCommitStagePrefix) {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			continue
		}
		_ = os.Remove(filepath.Join(restoreDir, name))
	}
}

func (s *Store) runBackupCommitHook(stage string) error {
	if s.backupCommitHook == nil {
		return nil
	}
	return s.backupCommitHook(stage)
}
