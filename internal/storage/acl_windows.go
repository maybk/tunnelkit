//go:build windows

package storage

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess 等价于 Win32 FILE_ALL_ACCESS（STANDARD_RIGHTS_REQUIRED | SYNCHRONIZE | 0x1FF），
// 显式授予文件对象全部标准与特定权限。
const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF

// broadAccessMask 表示向非受信任主体暴露文件内容或允许篡改/接管权限的访问位。
const broadAccessMask = windows.FILE_READ_DATA |
	windows.FILE_WRITE_DATA |
	windows.FILE_APPEND_DATA |
	windows.DELETE |
	windows.WRITE_DAC |
	windows.WRITE_OWNER |
	windows.GENERIC_READ |
	windows.GENERIC_WRITE |
	windows.GENERIC_ALL

type trustedSIDEntry struct {
	sid         *windows.SID
	trusteeType windows.TRUSTEE_TYPE
}

// RestrictPrivateFile 在支持持久 ACL 的 Windows 卷（如 NTFS）上，通过不跟随重解析点的句柄
// 将常规文件收紧为 Protected DACL，阻断父目录继承并仅授权当前用户、SYSTEM 与 Administrators 完全控制。
func RestrictPrivateFile(path string) error {
	// SetSecurityInfo 处理 SE_FILE_OBJECT 的 DACL 继承保护时会在内部查询安全描述符，
	// 句柄必须同时具备 READ_CONTROL 与 WRITE_DAC，否则固定返回 ERROR_ACCESS_DENIED。
	h, err := openRegularHandleNoFollow(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		if isUnsupportedACLError(err) {
			return nil
		}
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return applyPrivateDACL(h, path, windows.NO_INHERITANCE)
}

// RestrictPrivateDir 在支持持久 ACL 的 Windows 卷（如 NTFS）上，通过不跟随重解析点的目录句柄
// 为目录设置可继承的 Protected DACL（仅授权当前用户、SYSTEM 与 Administrators），
// 并设置 FILE_ATTRIBUTE_NOT_CONTENT_INDEXED 阻止 Windows Search 索引内部文件；
// 若目录已具备受保护私有 DACL 则幂等跳过 SetSecurityInfo，避免反复重写子项 ACL。
func RestrictPrivateDir(path string) error {
	_ = MarkDataDirNoIndex(path)
	h, err := openRegularDirHandleNoFollow(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC)
	if err != nil {
		if isUnsupportedACLError(err) {
			return nil
		}
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if !volumeSupportsPersistentACLs(h) {
		return nil
	}
	trusted, err := trustedPrivateSIDs()
	if err != nil {
		return err
	}
	if isPrivateProtectedDir(h, trusted) {
		return nil
	}
	return applyPrivateDACLWithTrusted(h, path, windows.CONTAINER_INHERIT_ACE|windows.OBJECT_INHERIT_ACE, trusted)
}

func applyPrivateDACL(h windows.Handle, path string, inheritance uint32) error {
	if !volumeSupportsPersistentACLs(h) {
		return nil
	}
	trusted, err := trustedPrivateSIDs()
	if err != nil {
		return err
	}
	return applyPrivateDACLWithTrusted(h, path, inheritance, trusted)
}

func applyPrivateDACLWithTrusted(h windows.Handle, path string, inheritance uint32, trusted []trustedSIDEntry) error {
	var pinner runtime.Pinner
	defer pinner.Unpin()
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(trusted))
	for _, item := range trusted {
		pinner.Pin(item.sid)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  item.trusteeType,
				TrusteeValue: windows.TrusteeValueFromSID(item.sid),
			},
		})
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}

	// 仅更新受保护 DACL（不修改 OWNER/GROUP），避免普通账户因缺少 SeRestorePrivilege 失败。
	const secInfo = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	err = windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, secInfo, nil, nil, dacl, nil)
	if isUnsupportedACLError(err) {
		return nil
	}
	if err != nil {
		return mapWindowsPathError("chmod", path, err)
	}
	return nil
}

// isPrivateProtectedDir 仅读取目录自身安全描述符，判断是否已设置 SE_DACL_PROTECTED 且所有允许 ACE 均受信任并可继承。
func isPrivateProtectedDir(h windows.Handle, trusted []trustedSIDEntry) bool {
	if len(trusted) == 0 {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || (control&windows.SE_DACL_PROTECTED) == 0 {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return false
	}
	const requiredInherit = uint8(windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE)
	hasCurrentUser := false
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			return false
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		if (ace.Header.AceFlags & requiredInherit) != requiredInherit {
			return false
		}
		if (ace.Mask & fileAllAccess) != fileAllAccess {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: Win32 ACCESS_ALLOWED_ACE 尾部紧跟变长 SID 结构
		if !sid.IsValid() || !isTrustedSID(sid, trusted) {
			return false
		}
		if trusted[0].sid.Equals(sid) {
			hasCurrentUser = true
		}
	}
	return hasCurrentUser
}

// HasBroadPermissions 检查常规私有文件在 Windows 上是否存在宽权限暴露
// （NULL DACL 或向非受信任主体授予读写、删除或权限修改权限）。
func HasBroadPermissions(path string) bool {
	h, err := openRegularHandleNoFollow(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return hasBroadPermissionsHandle(h)
}

// StatRegularNoFollow 以不跟随重解析点的方式检查 Windows 常规文件，拒绝目录、符号链接、联接点与挂载点。
func StatRegularNoFollow(path string) (os.FileInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, mapWindowsPathError("stat", path, err)
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return nil, mapWindowsPathError("stat", path, err)
	}
	if attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	return info, nil
}

// StatDirNoFollow 以不跟随重解析点的方式检查 Windows 常规目录，拒绝文件、符号链接、联接点与挂载点。
func StatDirNoFollow(path string) (os.FileInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, mapWindowsPathError("stat", path, err)
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return nil, mapWindowsPathError("stat", path, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrInvalid}
	}
	return info, nil
}

func hasBroadPermissionsHandle(h windows.Handle) bool {
	if !volumeSupportsPersistentACLs(h) {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false
	}
	// Win32 中 NULL DACL（dacl == nil 且无错误）表示对所有人完全开放。
	if dacl == nil {
		return true
	}

	trusted, err := trustedPrivateSIDs()
	if err != nil {
		return false
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if (ace.Header.AceFlags & windows.INHERIT_ONLY_ACE) != 0 {
			continue
		}
		if (ace.Mask & broadAccessMask) == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // G103: Win32 ACCESS_ALLOWED_ACE 尾部紧跟变长 SID 结构
		if !sid.IsValid() {
			continue
		}
		if !isTrustedSID(sid, trusted) {
			return true
		}
	}
	return false
}

// clearReadOnlyIfRegular 清除常规目标文件可能携带的只读属性（不跟随目录或重解析点），
// 以允许从外部介质复制后的文件在 Windows 上完成原子替换。
func clearReadOnlyIfRegular(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	if attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return
	}
	newAttrs := attrs &^ windows.FILE_ATTRIBUTE_READONLY
	if newAttrs == 0 {
		newAttrs = windows.FILE_ATTRIBUTE_NORMAL
	}
	_ = windows.SetFileAttributes(p, newAttrs)
}

func openRegularHandleNoFollow(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		p,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return 0, mapWindowsPathError("open", path, err)
	}
	if err := validateRegularDiskHandle(h, path); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

func validateRegularDiskHandle(h windows.Handle, path string) error {
	if ft, err := windows.GetFileType(h); err != nil || ft != windows.FILE_TYPE_DISK {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return mapWindowsPathError("stat", path, err)
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	return nil
}

// openRegularDirHandleNoFollow 以不跟随重解析点的方式打开常规目录句柄，拒绝文件与符号链接/挂载点。
func openRegularDirHandleNoFollow(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, mapWindowsPathError("open", path, err)
	}
	h, err := windows.CreateFile(
		p,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return 0, mapWindowsPathError("open", path, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return 0, mapWindowsPathError("stat", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return 0, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	return h, nil
}

func isUnsupportedACLError(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, syscall.Errno(windows.ERROR_NOT_SUPPORTED)) ||
		errors.Is(err, syscall.Errno(windows.ERROR_INVALID_FUNCTION))
}

func mapWindowsPathError(op, path string, err error) error {
	if errno, ok := errors.AsType[windows.Errno](err); ok {
		err = syscall.Errno(errno)
	}
	return &os.PathError{Op: op, Path: path, Err: err}
}

func volumeSupportsPersistentACLs(h windows.Handle) bool {
	var fsFlags uint32
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &fsFlags, nil, 0); err != nil {
		return false
	}
	return (fsFlags & windows.FILE_PERSISTENT_ACLS) != 0
}

var (
	trustedSIDsMu    sync.RWMutex
	trustedSIDsCache []trustedSIDEntry
)

func trustedPrivateSIDs() ([]trustedSIDEntry, error) {
	trustedSIDsMu.RLock()
	if len(trustedSIDsCache) > 0 {
		cached := trustedSIDsCache
		trustedSIDsMu.RUnlock()
		return cached, nil
	}
	trustedSIDsMu.RUnlock()

	computed, err := computeTrustedPrivateSIDs()
	if err != nil {
		return nil, err
	}

	trustedSIDsMu.Lock()
	if len(trustedSIDsCache) == 0 {
		trustedSIDsCache = computed
	}
	cached := trustedSIDsCache
	trustedSIDsMu.Unlock()
	return cached, nil
}

func computeTrustedPrivateSIDs() ([]trustedSIDEntry, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	userSID, err := tu.User.Sid.Copy()
	if err != nil {
		return nil, err
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	admSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}

	candidates := []trustedSIDEntry{
		{sid: userSID, trusteeType: windows.TRUSTEE_IS_USER},
		{sid: sysSID, trusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP},
		{sid: admSID, trusteeType: windows.TRUSTEE_IS_ALIAS},
	}
	unique := make([]trustedSIDEntry, 0, len(candidates))
	for _, c := range candidates {
		if !isTrustedSID(c.sid, unique) {
			unique = append(unique, c)
		}
	}
	return unique, nil
}

func isTrustedSID(target *windows.SID, trusted []trustedSIDEntry) bool {
	for _, item := range trusted {
		if target.Equals(item.sid) {
			return true
		}
	}
	return false
}
