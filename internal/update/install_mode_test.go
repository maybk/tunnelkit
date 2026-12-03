package update

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveWindowsInstallMode(t *testing.T) {
	tests := []struct {
		name    string
		exePath string
		env     WindowsInstallEnv
		want    InstallMode
	}{
		{
			name:    "official NSIS machine install matches registry with trailing slash and mixed case",
			exePath: `C:\Program Files\maybk\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: true,
				RegInstallLocations: []string{`c:\program files\maybk\tunnelkit\`},
				DirWritable:         false,
			},
			want: InstallModeWindowsInstaller,
		},
		{
			name:    "official NSIS extended length path matches registry",
			exePath: `\\?\C:\Program Files\maybk\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: true,
				RegInstallLocations: []string{`C:\Program Files\maybk\TunnelKit`},
				DirWritable:         false,
			},
			want: InstallModeWindowsInstaller,
		},
		{
			name:    "legacy v1.0.x install resolved from UninstallString",
			exePath: `C:\Program Files\maybk\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: true,
				RegInstallLocations: []string{parseUninstallDir(`"C:\Program Files\maybk\TunnelKit\uninstall.exe"`)},
				DirWritable:         false,
			},
			want: InstallModeWindowsInstaller,
		},
		{
			name:    "copied directory containing uninstall.exe outside registered location falls back to writable portable",
			exePath: `D:\Tools\TunnelKit-Copy\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: true,
				RegInstallLocations: []string{`C:\Program Files\maybk\TunnelKit`},
				DirWritable:         true,
			},
			want: InstallModeInPlace,
		},
		{
			name:    "copied directory containing uninstall.exe in read-only path is unsupported",
			exePath: `C:\Program Files\Custom\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: true,
				RegInstallLocations: []string{`C:\Program Files\maybk\TunnelKit`},
				DirWritable:         false,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "registry matches but uninstall.exe is missing or reparse point",
			exePath: `C:\Program Files\maybk\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				UninstallExeRegular: false,
				RegInstallLocations: []string{`C:\Program Files\maybk\TunnelKit`},
				DirWritable:         false,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "Scoop default user install is unsupported even when writable",
			exePath: `C:\Users\alice\scoop\apps\tunnelkit\1.1.6\tunnelkit.exe`,
			env: WindowsInstallEnv{
				DirWritable: true,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "Scoop global install is unsupported",
			exePath: `C:\ProgramData\scoop\apps\tunnelkit\current\tunnelkit.exe`,
			env: WindowsInstallEnv{
				DirWritable: true,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "Scoop custom SCOOP env root is unsupported",
			exePath: `D:\PkgManagers\MyScoop\apps\tunnelkit\1.1.6\tunnelkit.exe`,
			env: WindowsInstallEnv{
				ScoopEnv:    `D:\PkgManagers\MyScoop`,
				DirWritable: true,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "Scoop custom SCOOP_GLOBAL env root is unsupported",
			exePath: `E:\GlobalScoop\apps\tunnelkit\1.1.6\tunnelkit.exe`,
			env: WindowsInstallEnv{
				ScoopGlobalEnv: `E:\GlobalScoop\`,
				DirWritable:    true,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "Scoop marker files manifest.json and install.json block self-update",
			exePath: `D:\CustomApps\tunnelkit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				HasScoopMarkerFiles: true,
				DirWritable:         true,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "writable portable directory supports in-place ZIP update",
			exePath: `D:\Portable\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				DirWritable: true,
			},
			want: InstallModeInPlace,
		},
		{
			name:    "read-only portable directory falls back to manual download",
			exePath: `C:\Program Files\Portable\TunnelKit\tunnelkit.exe`,
			env: WindowsInstallEnv{
				DirWritable: false,
			},
			want: InstallModeUnsupported,
		},
		{
			name:    "empty executable path is unsupported",
			exePath: "",
			env: WindowsInstallEnv{
				DirWritable: true,
			},
			want: InstallModeUnsupported,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveWindowsInstallMode(tc.exePath, tc.env); got != tc.want {
				t.Fatalf("ResolveWindowsInstallMode(%q) = %q, want %q", tc.exePath, got, tc.want)
			}
		})
	}
}

func TestParseUninstallDir(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: `"C:\Program Files\maybk\TunnelKit\uninstall.exe"`, want: "c:/program files/maybk/tunnelkit"},
		{raw: `"C:\Program Files\maybk\TunnelKit\uninstall.exe" /S`, want: "c:/program files/maybk/tunnelkit"},
		{raw: `C:\Program Files\maybk\TunnelKit\uninstall.exe`, want: "c:/program files/maybk/tunnelkit"},
		{raw: `C:\Program Files\maybk\TunnelKit\uninstall.exe /S`, want: "c:/program files/maybk/tunnelkit"},
		{raw: `C:\My.exe.dir\TunnelKit\UNINSTALL.EXE`, want: "c:/my.exe.dir/tunnelkit"},
		{raw: `"C:\Program Files\maybk\TunnelKit\other.exe"`, want: ""},
		{raw: `C:\Program Files\maybk\TunnelKit\my-uninstall.exe`, want: ""},
		{raw: `msiexec.exe /x {1234}`, want: ""},
		{raw: `"C:\unclosed\uninstall.exe`, want: ""},
		{raw: "", want: ""},
	}
	for _, tc := range tests {
		if got := parseUninstallDir(tc.raw); got != tc.want {
			t.Fatalf("parseUninstallDir(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestBuildWindowsInstallerArgs(t *testing.T) {
	got, err := buildWindowsInstallerArgs(4321, `C:\Program Files\maybk\TunnelKit\`)
	if err != nil {
		t.Fatalf("buildWindowsInstallerArgs failed: %v", err)
	}
	want := `/UPDATE /P /WAITPID=4321 /D=C:\Program Files\maybk\TunnelKit`
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if !strings.HasSuffix(got, `/D=C:\Program Files\maybk\TunnelKit`) || strings.Contains(got, `"`) {
		t.Fatalf("/D= must be last and unquoted: %q", got)
	}

	gotExt, err := buildWindowsInstallerArgs(99, `\\?\C:\Program Files\maybk\TunnelKit`)
	if err != nil || gotExt != `/UPDATE /P /WAITPID=99 /D=C:\Program Files\maybk\TunnelKit` {
		t.Fatalf("unexpected extended path args: %q (err=%v)", gotExt, err)
	}

	gotUNC, err := buildWindowsInstallerArgs(99, `\\?\UNC\fileserver\apps\TunnelKit\`)
	if err != nil || gotUNC != `/UPDATE /P /WAITPID=99 /D=\\fileserver\apps\TunnelKit` {
		t.Fatalf("unexpected UNC path args: %q (err=%v)", gotUNC, err)
	}

	for _, tc := range []struct {
		pid int
		dir string
	}{
		{0, `C:\Program Files\maybk\TunnelKit`},
		{-1, `C:\Program Files\maybk\TunnelKit`},
		{10, ""},
		{10, `TunnelKit`},
		{10, `C:\Program Files\"TunnelKit"`},
		{10, "C:\\TunnelKit\r\n/S"},
		{10, "C:\\TunnelKit\x00"},
	} {
		if args, err := buildWindowsInstallerArgs(tc.pid, tc.dir); err == nil {
			t.Fatalf("expected error for pid=%d dir=%q, got %q", tc.pid, tc.dir, args)
		}
	}
}

func TestCleanStaleInstallerDirs(t *testing.T) {
	tmp := t.TempDir()
	staleDir := filepath.Join(tmp, installerTempDirPrefix+"12345")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "tunnelkit-setup.exe"), []byte("exe"), 0o600); err != nil {
		t.Fatal(err)
	}

	regularFile := filepath.Join(tmp, installerTempDirPrefix+"not-a-dir")
	if err := os.WriteFile(regularFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	unrelatedDir := filepath.Join(tmp, "other-dir")
	if err := os.MkdirAll(unrelatedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	unrelatedFile := filepath.Join(unrelatedDir, "important.txt")
	if err := os.WriteFile(unrelatedFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(tmp, installerTempDirPrefix+"symlink")
	symlinkCreated := false
	if runtime.GOOS != "windows" {
		if err := os.Symlink(unrelatedDir, linkPath); err != nil {
			t.Fatal(err)
		}
		symlinkCreated = true
	}

	cleanStaleInstallerDirs(tmp)

	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale installer dir to be removed, err=%v", err)
	}
	if _, err := os.Stat(regularFile); err != nil {
		t.Fatalf("regular file with prefix must not be deleted: %v", err)
	}
	if _, err := os.Stat(unrelatedFile); err != nil {
		t.Fatalf("unrelated directory contents must remain intact: %v", err)
	}
	if symlinkCreated {
		if _, err := os.Lstat(linkPath); err != nil {
			t.Fatalf("symlink with prefix must not be followed or deleted: %v", err)
		}
	}
}
