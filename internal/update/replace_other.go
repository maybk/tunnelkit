//go:build !windows

package update

func isWindowsTransientReplaceErr(error) bool { return false }
