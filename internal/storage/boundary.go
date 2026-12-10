package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const maxSymlinkResolveDepth = 40

// IsWithinDir 判断 targetPath（无论其是否已存在）是否等于或位于 rootDir 目录树内。
// 该函数会解析已有祖先路径及悬空符号链接以防止符号链接逃逸，
// 并在 macOS / Windows 上折叠大小写、在 Linux 上保持精确大小写匹配。
func IsWithinDir(rootDir, targetPath string) (bool, error) {
	normRoot, err := canonicalizePathForBoundary(rootDir)
	if err != nil {
		return false, err
	}
	normTarget, err := canonicalizePathForBoundary(targetPath)
	if err != nil {
		return false, err
	}
	caseInsensitive := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	return isWithinNormalizedDir(normRoot, normTarget, caseInsensitive), nil
}

func canonicalizePathForBoundary(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", &os.PathError{Op: "open", Path: rawPath, Err: os.ErrInvalid}
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	return resolveWithMissingTail(filepath.Clean(absPath), 0)
}

func resolveWithMissingTail(path string, depth int) (string, error) {
	if depth > maxSymlinkResolveDepth {
		return "", &os.PathError{Op: "evalsymlinks", Path: path, Err: os.ErrInvalid}
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved), nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	// 逐级向上寻找最近已存在的祖先或悬空符号链接节点，避免新建导出路径借符号链接目录绕过边界。
	cur := path
	var tail []string
	for {
		info, lstatErr := os.Lstat(cur)
		if lstatErr == nil {
			if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				if linkTarget, readErr := os.Readlink(cur); readErr == nil {
					if !filepath.IsAbs(linkTarget) {
						linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
					}
					rebuilt := rebuildPath(filepath.Clean(linkTarget), tail)
					return resolveWithMissingTail(rebuilt, depth+1)
				} else if info.Mode()&os.ModeSymlink != 0 {
					return "", readErr
				}
			}
			resolvedBase, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", evalErr
			}
			return rebuildPath(filepath.Clean(resolvedBase), tail), nil
		}
		if !errors.Is(lstatErr, fs.ErrNotExist) {
			return "", lstatErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return rebuildPath(cur, tail), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func rebuildPath(base string, reversedTail []string) string {
	parts := make([]string, 0, 1+len(reversedTail))
	parts = append(parts, base)
	for _, seg := range slices.Backward(reversedTail) {
		parts = append(parts, seg)
	}
	return filepath.Clean(filepath.Join(parts...))
}

func isWithinNormalizedDir(root, target string, caseInsensitive bool) bool {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)

	rootVol := filepath.VolumeName(cleanRoot)
	targetVol := filepath.VolumeName(cleanTarget)
	if caseInsensitive {
		if !strings.EqualFold(rootVol, targetVol) {
			return false
		}
	} else if rootVol != targetVol {
		return false
	}

	slashRoot := filepath.ToSlash(cleanRoot)
	slashTarget := filepath.ToSlash(cleanTarget)
	if caseInsensitive {
		slashRoot = strings.ToLower(slashRoot)
		slashTarget = strings.ToLower(slashTarget)
	}

	if slashTarget == slashRoot {
		return true
	}
	if strings.HasSuffix(slashRoot, "/") {
		return strings.HasPrefix(slashTarget, slashRoot)
	}
	return strings.HasPrefix(slashTarget, slashRoot+"/")
}
