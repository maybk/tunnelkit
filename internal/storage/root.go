package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PrepareRoot 在数据根目录已存在时校验其非符号链接/重解析点，并幂等加固私有权限与 Windows 免索引属性；
// 根目录尚不存在时不做任何创建（严格懒创建，不使用 sync.Once 以支持运行期自愈）。
func PrepareRoot(rootDir string) error {
	if strings.TrimSpace(rootDir) == "" {
		return &os.PathError{Op: "stat", Path: rootDir, Err: os.ErrInvalid}
	}
	return restrictExistingDir(rootDir)
}

// HardenExistingLayout 在启动期统一对已存在的数据根目录、四域子目录、受管私有文件及既有日志做双层权限收紧；
// 对尚未初始化的目录或文件不做任何创建，遇到符号链接/重解析点拒绝穿越并返回聚合错误。
func HardenExistingLayout(rootDir string) error {
	if strings.TrimSpace(rootDir) == "" {
		return &os.PathError{Op: "stat", Path: rootDir, Err: os.ErrInvalid}
	}
	if _, err := StatDirNoFollow(rootDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}

	var errs []error
	if err := RestrictPrivateDir(rootDir); err != nil {
		errs = append(errs, err)
	}

	domains := []struct {
		dir   string
		files []string
	}{
		{
			dir:   ConfigDir(rootDir),
			files: []string{ProfilesPath(rootDir), SettingsPath(rootDir)},
		},
		{
			dir:   SecretsDir(rootDir),
			files: []string{SecretKeyPath(rootDir), SecretsPath(rootDir)},
		},
		{
			dir:   StateDir(rootDir),
			files: []string{SessionPath(rootDir)},
		},
	}
	for _, domain := range domains {
		if _, err := StatDirNoFollow(domain.dir); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := RestrictPrivateDir(domain.dir); err != nil {
			errs = append(errs, err)
		}
		for _, path := range domain.files {
			if err := tightenPrivateFileIfBroad(path); err != nil {
				errs = append(errs, err)
			}
		}
	}

	if err := hardenExistingLogs(LogsDir(rootDir)); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// EnsureManagedDir 确保受管目录 dir（位于 rootDir 内）存在且逐级防符号链接与收紧私有权限：
// 先加固 rootDir（使 Windows 新建子目录从创建瞬间即继承 Protected DACL 与免索引属性），
// 再从 rootDir 逐级向下创建并加固每一级目录。
func EnsureManagedDir(rootDir, dir string) error {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(dir) == "" {
		return &os.PathError{Op: "mkdir", Path: dir, Err: os.ErrInvalid}
	}
	cleanRoot := filepath.Clean(rootDir)
	cleanDir := filepath.Clean(dir)
	rel, err := filepath.Rel(cleanRoot, cleanDir)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: dir, Err: os.ErrInvalid}
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return &os.PathError{Op: "mkdir", Path: dir, Err: os.ErrInvalid}
	}

	if err := ensurePrivateDir(cleanRoot); err != nil {
		return err
	}
	if rel == "." {
		return nil
	}

	cur := cleanRoot
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if _, err := StatDirNoFollow(cur); errors.Is(err, fs.ErrNotExist) {
			if mkErr := os.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
				return mkErr
			}
		} else if err != nil {
			return err
		}
		if err := RestrictPrivateDir(cur); err != nil {
			return err
		}
	}
	return nil
}

func ensurePrivateDir(path string) error {
	if _, err := StatDirNoFollow(path); err == nil {
		return RestrictPrivateDir(path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return RestrictPrivateDir(path)
}

func restrictExistingDir(path string) error {
	if _, err := StatDirNoFollow(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return RestrictPrivateDir(path)
}

func tightenPrivateFileIfBroad(path string) error {
	if !HasBroadPermissions(path) {
		return nil
	}
	return RestrictPrivateFile(path)
}

func hardenExistingLogs(logsDir string) error {
	if _, err := StatDirNoFollow(logsDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var errs []error
	if err := RestrictPrivateDir(logsDir); err != nil {
		errs = append(errs, err)
	}
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log") || entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			continue
		}
		if err := tightenPrivateFileIfBroad(filepath.Join(logsDir, entry.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
