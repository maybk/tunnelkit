package migration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"tunnelkit/internal/storage"
)

type layoutMoveItem struct {
	label string
	src   string
	dst   string
}

func migrateLegacyLayout(rootDir string) (moved, conflicts []string, err error) {
	var errs []error

	credMoved, credConflicts, credErr := migrateLegacyCredentialPair(rootDir)
	moved = append(moved, credMoved...)
	conflicts = append(conflicts, credConflicts...)
	if credErr != nil {
		errs = append(errs, credErr)
	}

	singles := []layoutMoveItem{
		{
			label: "profiles.json",
			src:   filepath.Join(rootDir, "profiles.json"),
			dst:   storage.ProfilesPath(rootDir),
		},
		{
			label: "settings.json",
			src:   filepath.Join(rootDir, "settings.json"),
			dst:   storage.SettingsPath(rootDir),
		},
		{
			label: "run/session.json",
			src:   filepath.Join(rootDir, "run", "session.json"),
			dst:   storage.SessionPath(rootDir),
		},
	}
	for _, item := range singles {
		m, c, moveErr := migrateSingleFile(rootDir, item)
		if m != "" {
			moved = append(moved, m)
		}
		if c != "" {
			conflicts = append(conflicts, c)
		}
		if moveErr != nil {
			errs = append(errs, moveErr)
		}
	}

	removeEmptyLegacyRunDir(rootDir)
	return moved, conflicts, errors.Join(errs...)
}

// migrateLegacyCredentialPair 将旧根目录 secret.key 与 secrets.json 视为不可分割的凭据对：
// 只要任一文件在旧路径与新路径同时存在，两者整体跳过迁移，彻底杜绝新旧密钥与密文错配；
// 若上次迁移在搬完 secret.key 后、搬 secrets.json 前中断（新 secret.key 存在、旧 secret.key 已移除、
// 旧 secrets.json 仍在且新 secrets.json 尚不存在），则允许断点幂等续迁。
func migrateLegacyCredentialPair(rootDir string) (moved, conflicts []string, err error) {
	keyItem := layoutMoveItem{
		label: "secret.key",
		src:   filepath.Join(rootDir, "secret.key"),
		dst:   storage.SecretKeyPath(rootDir),
	}
	secretsItem := layoutMoveItem{
		label: "secrets.json",
		src:   filepath.Join(rootDir, "secrets.json"),
		dst:   storage.SecretsPath(rootDir),
	}

	keySrcExists, keySrcErr := probeRegularFile(keyItem.src)
	keyDstExists, keyDstErr := probeManagedTarget(keyItem.dst)
	secSrcExists, secSrcErr := probeRegularFile(secretsItem.src)
	secDstExists, secDstErr := probeManagedTarget(secretsItem.dst)

	if !keySrcExists && !secSrcExists && keySrcErr == nil && secSrcErr == nil {
		return nil, nil, nil
	}
	if pairErr := errors.Join(keySrcErr, keyDstErr, secSrcErr, secDstErr); pairErr != nil {
		return nil, nil, pairErr
	}

	keyConflict := keySrcExists && keyDstExists
	secConflict := secSrcExists && secDstExists
	if keyConflict || secConflict {
		if keySrcExists {
			conflicts = append(conflicts, keyItem.label)
		}
		if secSrcExists {
			conflicts = append(conflicts, secretsItem.label)
		}
		return nil, conflicts, nil
	}

	if keySrcExists {
		if err := moveManagedFile(rootDir, keyItem.src, keyItem.dst); err != nil {
			return moved, nil, err
		}
		moved = append(moved, keyItem.label)
	}
	if secSrcExists {
		if err := moveManagedFile(rootDir, secretsItem.src, secretsItem.dst); err != nil {
			return moved, nil, err
		}
		moved = append(moved, secretsItem.label)
	}
	return moved, nil, nil
}

func migrateSingleFile(rootDir string, item layoutMoveItem) (movedLabel, conflictLabel string, err error) {
	// 若旧文件位于根目录下的子目录（如 run/session.json），先校验源父目录自身非符号链接/重解析点。
	if srcDir := filepath.Dir(item.src); srcDir != filepath.Clean(rootDir) {
		if _, dirErr := storage.StatDirNoFollow(srcDir); errors.Is(dirErr, fs.ErrNotExist) {
			return "", "", nil
		} else if dirErr != nil {
			return "", "", dirErr
		}
	}
	srcExists, srcErr := probeRegularFile(item.src)
	if srcErr != nil {
		return "", "", srcErr
	}
	if !srcExists {
		return "", "", nil
	}
	dstExists, dstErr := probeManagedTarget(item.dst)
	if dstErr != nil {
		return "", "", dstErr
	}
	if dstExists {
		return "", item.label, nil
	}
	if err := moveManagedFile(rootDir, item.src, item.dst); err != nil {
		return "", "", err
	}
	return item.label, "", nil
}

// probeManagedTarget 先校验目标子域目录自身非符号链接/重解析点，再探测目标常规文件是否存在，
// 防止符号链接子域目录把外部文件误判为普通目标冲突。
func probeManagedTarget(dst string) (exists bool, err error) {
	if _, dirErr := storage.StatDirNoFollow(filepath.Dir(dst)); errors.Is(dirErr, fs.ErrNotExist) {
		return false, nil
	} else if dirErr != nil {
		return false, dirErr
	}
	return probeRegularFile(dst)
}

func probeRegularFile(path string) (exists bool, err error) {
	_, err = storage.StatRegularNoFollow(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func moveManagedFile(rootDir, src, dst string) error {
	targetDir := filepath.Dir(dst)
	if err := storage.EnsureManagedDir(rootDir, targetDir); err != nil {
		return err
	}
	if err := storage.RenameWithRetry(src, dst); err != nil {
		return err
	}
	_ = storage.SyncDir(targetDir)
	_ = storage.SyncDir(filepath.Dir(src))
	return nil
}

func removeEmptyLegacyRunDir(rootDir string) {
	runDir := filepath.Join(rootDir, "run")
	if _, err := storage.StatDirNoFollow(runDir); err != nil {
		return
	}
	entries, err := os.ReadDir(runDir)
	if err != nil || len(entries) != 0 {
		return
	}
	if err := os.Remove(runDir); err == nil {
		_ = storage.SyncDir(rootDir)
	}
}
