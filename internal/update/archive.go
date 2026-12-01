package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const maxExtractedBinaryBytes = 250 << 20 // 250 MiB

// ExtractZipTargets 从 ZIP 归档中按文件名提取指定文件集到 destDir。
func ExtractZipTargets(zipPath, destDir string, requiredFiles map[string]os.FileMode) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开更新压缩包失败: %w", err)
	}
	defer r.Close()

	extracted := make(map[string]bool, len(requiredFiles))
	for _, f := range r.File {
		if !f.Mode().IsRegular() {
			continue
		}
		base := filepath.Base(filepath.Clean(filepath.FromSlash(f.Name)))
		mode, ok := requiredFiles[base]
		if !ok {
			continue
		}
		if err := extractSingleStream(destDir, base, mode, f.Open); err != nil {
			return err
		}
		extracted[base] = true
	}

	for name := range requiredFiles {
		if !extracted[name] {
			return fmt.Errorf("更新安装包缺少必要组件: %s", name)
		}
	}
	return nil
}

// ExtractTarGzTargets 从 .tar.gz 归档中按文件名提取指定文件集到 destDir。
func ExtractTarGzTargets(tarGzPath, destDir string, requiredFiles map[string]os.FileMode) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return fmt.Errorf("打开更新归档失败: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解析更新归档失败: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	extracted := make(map[string]bool, len(requiredFiles))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取更新归档条目失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(filepath.Clean(filepath.FromSlash(hdr.Name)))
		mode, ok := requiredFiles[base]
		if !ok {
			continue
		}
		if err := writeLimitedFile(filepath.Join(destDir, base), tr, mode); err != nil {
			return err
		}
		extracted[base] = true
	}

	for name := range requiredFiles {
		if !extracted[name] {
			return fmt.Errorf("更新归档缺少必要组件: %s", name)
		}
	}
	return nil
}

func extractSingleStream(destDir, baseName string, mode os.FileMode, openFn func() (io.ReadCloser, error)) error {
	rc, err := openFn()
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeLimitedFile(filepath.Join(destDir, baseName), rc, mode)
}

func writeLimitedFile(targetPath string, r io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	limited := io.LimitReader(r, maxExtractedBinaryBytes+1)
	n, copyErr := io.Copy(out, limited)
	var syncErr error
	if copyErr == nil {
		syncErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(targetPath)
		return copyErr
	}
	if syncErr != nil {
		_ = os.Remove(targetPath)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(targetPath)
		return closeErr
	}
	if n > maxExtractedBinaryBytes {
		_ = os.Remove(targetPath)
		return errors.New("更新组件体积超出安全上限")
	}
	return os.Chmod(targetPath, mode)
}

func fileSHA256Hex(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
