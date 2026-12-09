package storage

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tunnelkit/internal/redact"
)

const DefaultTailBytes int64 = 64 * 1024

// LogTail 是日志文件尾部的脱敏内容。
type LogTail struct {
	Content string
	Exists  bool
	ModTime time.Time
}

// TailFile 读取日志文件最后 maxBytes 字节并脱敏；文件不存在时返回 Exists=false。
func TailFile(path string, maxBytes int64) (LogTail, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultTailBytes
	}
	f, err := OpenRegularNoFollow(path)
	if errors.Is(err, fs.ErrNotExist) {
		return LogTail{}, nil
	}
	if err != nil {
		return LogTail{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return LogTail{}, err
	}
	if !info.Mode().IsRegular() {
		return LogTail{}, &os.PathError{Op: "read", Path: path, Err: os.ErrInvalid}
	}
	var start int64
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return LogTail{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return LogTail{}, err
	}
	if start > 0 {
		if nl := bytes.IndexByte(data, '\n'); nl >= 0 {
			data = data[nl+1:]
		} else {
			// 缺少字段名的截断行无法可靠脱敏，丢弃整个片段。
			data = nil
		}
	}
	content := strings.TrimRight(Redact(string(data)), "\n")
	if start > 0 {
		if content == "" {
			content = "... 已省略更早的日志"
		} else {
			content = "... 已省略更早的日志\n" + content
		}
	}
	return LogTail{Content: content, Exists: true, ModTime: info.ModTime()}, nil
}

// OpenManagedAppendFile 在受管目录 rootDir 内逐级防链接并加固目录权限后，
// 以不跟随符号链接与重解析点的方式打开或创建常规私有日志文件用于追加写入。
func OpenManagedAppendFile(rootDir, path string) (*os.File, error) {
	if err := EnsureManagedDir(rootDir, filepath.Dir(path)); err != nil {
		return nil, err
	}
	return openPrivateWriteNoFollow(path, true)
}

// ResetManagedFile 在受管目录 rootDir 内逐级防链接并加固目录权限后，
// 以不跟随符号链接与重解析点的方式创建或清空指定常规日志文件。
func ResetManagedFile(rootDir, path string) error {
	if err := EnsureManagedDir(rootDir, filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openPrivateWriteNoFollow(path, false)
	if err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Redact 遮蔽文本中的密码、令牌与会话 Cookie。
func Redact(text string) string {
	return redact.Text(text)
}
