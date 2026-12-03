//go:build !windows

package update

func isWindowsTransientReplaceErr(error) bool { return false }

func canCleanDirectoryBackups(string) bool { return true }

func cleanupPlatformTempArtifacts() {}
