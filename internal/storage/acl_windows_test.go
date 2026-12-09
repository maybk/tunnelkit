//go:build windows

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsProtectedDACLAndBroadPermissionDetection(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secrets.json")

	if err := WritePrivateFile(target, []byte(`{"schemaVersion":1,"data":{}}`+"\n")); err != nil {
		t.Fatalf("WritePrivateFile failed: %v", err)
	}
	h, err := openRegularHandleNoFollow(target, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatalf("openRegularHandleNoFollow failed: %v", err)
	}
	supportsACL := volumeSupportsPersistentACLs(h)
	_ = windows.CloseHandle(h)
	if !supportsACL {
		t.Skip("temporary volume does not support persistent NTFS ACLs")
	}

	if HasBroadPermissions(target) {
		t.Fatal("expected newly created private file not to have broad Windows ACLs")
	}
	if err := RestrictPrivateFile(dir); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateFile(dir) err = %v, want os.ErrInvalid", err)
	}

	// 向目标文件注入 BUILTIN\Users 读权限，验证宽权限检测能够精确捕获。
	grantUsersReadACE(t, target)
	if !HasBroadPermissions(target) {
		t.Fatal("expected file with BUILTIN\\Users read ACE to report broad permissions")
	}

	// 若当前环境支持创建符号链接，验证重解析点被拒绝且不篡改目标文件 ACL。
	linkPath := filepath.Join(dir, "link-secrets.json")
	if err := os.Symlink(target, linkPath); err == nil {
		if HasBroadPermissions(linkPath) {
			t.Fatal("expected symlink not to report broad Windows ACLs")
		}
		if err := RestrictPrivateFile(linkPath); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("RestrictPrivateFile(symlink) err = %v, want os.ErrInvalid", err)
		}
		if !HasBroadPermissions(target) {
			t.Fatal("RestrictPrivateFile(symlink) must not mutate symlink target ACL")
		}
	}

	// 直接调用 RestrictPrivateFile 必须设置 SE_DACL_PROTECTED 并消除宽权限暴露。
	if err := RestrictPrivateFile(target); err != nil {
		t.Fatalf("RestrictPrivateFile failed: %v", err)
	}
	if HasBroadPermissions(target) {
		t.Fatal("expected HasBroadPermissions=false after RestrictPrivateFile")
	}
	sdAfter, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo after restrict: %v", err)
	}
	ctrl, _, err := sdAfter.Control()
	if err != nil {
		t.Fatalf("sd.Control: %v", err)
	}
	if (ctrl & windows.SE_DACL_PROTECTED) == 0 {
		t.Fatal("expected SE_DACL_PROTECTED to be set on restricted file")
	}

	// 模拟从只读介质复制后带有只读属性与宽权限的目标文件，验证再次原子写入能覆盖并重新收紧 ACL。
	grantUsersReadACE(t, target)
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatalf("Chmod readonly: %v", err)
	}
	if err := WritePrivateFile(target, []byte(`{"schemaVersion":1,"data":{"ok":"1"}}`+"\n")); err != nil {
		t.Fatalf("WritePrivateFile over readonly target failed: %v", err)
	}
	if HasBroadPermissions(target) {
		t.Fatal("expected re-saved private file ACL to be tightened back to trusted SIDs only")
	}
}

func TestWindowsRestrictPrivateDirInheritanceAndIdempotency(t *testing.T) {
	base := t.TempDir()
	privateDir := filepath.Join(base, "vault")
	if err := ensurePrivateDir(privateDir); err != nil {
		t.Fatalf("ensurePrivateDir failed: %v", err)
	}

	h, err := openRegularDirHandleNoFollow(privateDir, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
	if err != nil {
		t.Fatalf("openRegularDirHandleNoFollow: %v", err)
	}
	supportsACL := volumeSupportsPersistentACLs(h)
	trusted, trustedErr := trustedPrivateSIDs()
	isProtected := supportsACL && trustedErr == nil && isPrivateProtectedDir(h, trusted)
	_ = windows.CloseHandle(h)
	if !supportsACL {
		t.Skip("temporary volume does not support persistent NTFS ACLs")
	}
	if !isProtected {
		t.Fatal("expected EnsurePrivateDir to set protected inheritable DACL")
	}

	// 新建子文件应直接继承目录 Protected DACL，无宽权限暴露窗口。
	child := filepath.Join(privateDir, "secret.key")
	if err := os.WriteFile(child, []byte("secret\n"), 0o600); err != nil {
		t.Fatalf("WriteFile child: %v", err)
	}
	if HasBroadPermissions(child) {
		t.Fatal("child file created inside private dir must inherit restricted ACL immediately")
	}
	if err := RestrictPrivateDir(privateDir); err != nil {
		t.Fatalf("idempotent RestrictPrivateDir failed: %v", err)
	}
	if err := RestrictPrivateDir(child); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("RestrictPrivateDir(file) = %v, want os.ErrInvalid", err)
	}
}

func TestWindowsEnsureManagedDirHardensRootAndSubdir(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".tunnelkit")
	configDir := ConfigDir(root)
	if err := EnsureManagedDir(root, configDir); err != nil {
		t.Fatalf("EnsureManagedDir failed: %v", err)
	}

	trusted, trustedErr := trustedPrivateSIDs()
	if trustedErr != nil {
		t.Fatalf("trustedPrivateSIDs: %v", trustedErr)
	}
	for _, dir := range []string{root, configDir} {
		h, err := openRegularDirHandleNoFollow(dir, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
		if err != nil {
			t.Fatalf("openRegularDirHandleNoFollow(%s): %v", dir, err)
		}
		supportsACL := volumeSupportsPersistentACLs(h)
		isProtected := supportsACL && isPrivateProtectedDir(h, trusted)
		_ = windows.CloseHandle(h)
		if !supportsACL {
			t.Skip("temporary volume does not support persistent NTFS ACLs")
		}
		if !isProtected {
			t.Fatalf("expected %s to have protected inheritable DACL", dir)
		}

		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			t.Fatal(err)
		}
		attrs, err := windows.GetFileAttributes(p)
		if err != nil {
			t.Fatalf("GetFileAttributes(%s): %v", dir, err)
		}
		if attrs&windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED == 0 {
			t.Fatalf("expected %s to carry FILE_ATTRIBUTE_NOT_CONTENT_INDEXED", dir)
		}
	}
}

func TestWindowsOpenAppendAndResetPrivatePermissions(t *testing.T) {
	base := t.TempDir()
	logPath := filepath.Join(base, "logs", "work.log")

	f, err := OpenManagedAppendFile(base, logPath)
	if err != nil {
		t.Fatalf("OpenManagedAppendFile failed: %v", err)
	}
	_, writeErr := f.WriteString("first\n")
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("write/close failed: write=%v close=%v", writeErr, closeErr)
	}

	h, err := openRegularHandleNoFollow(logPath, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatalf("openRegularHandleNoFollow: %v", err)
	}
	supportsACL := volumeSupportsPersistentACLs(h)
	_ = windows.CloseHandle(h)
	if !supportsACL {
		t.Skip("temporary volume does not support persistent NTFS ACLs")
	}

	if HasBroadPermissions(logPath) {
		t.Fatal("new log file created by OpenManagedAppendFile must inherit restricted ACL")
	}

	grantUsersReadACE(t, logPath)
	if !HasBroadPermissions(logPath) {
		t.Fatal("expected broad permissions after granting BUILTIN\\Users read ACE")
	}
	f2, err := OpenManagedAppendFile(base, logPath)
	if err != nil {
		t.Fatalf("OpenManagedAppendFile(reopen broad) failed: %v", err)
	}
	_ = f2.Close()
	if HasBroadPermissions(logPath) {
		t.Fatal("OpenManagedAppendFile must tighten pre-existing broad Windows ACL")
	}

	grantUsersReadACE(t, logPath)
	if err := ResetManagedFile(base, logPath); err != nil {
		t.Fatalf("ResetManagedFile(broad) failed: %v", err)
	}
	if HasBroadPermissions(logPath) {
		t.Fatal("ResetManagedFile must tighten pre-existing broad Windows ACL")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile after ResetManagedFile: %v", err)
	}
	if len(data) != 0 {
		t.Fatalf("expected empty file after ResetManagedFile, got %q", string(data))
	}
}

func grantUsersReadACE(t *testing.T, target string) {
	t.Helper()
	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(Users): %v", err)
	}
	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(usersSID)

	sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	oldDACL, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("sd.DACL: %v", err)
	}
	broadDACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_ALIAS,
			TrusteeValue: windows.TrusteeValueFromSID(usersSID),
		},
	}}, oldDACL)
	if err != nil {
		t.Fatalf("ACLFromEntries: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(
		target,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, broadDACL, nil,
	); err != nil {
		t.Fatalf("SetNamedSecurityInfo(broad): %v", err)
	}
}
