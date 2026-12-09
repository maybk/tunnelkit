//go:build !windows

package migration

// unsealDPAPIKey 在非 Windows 平台不做旧版 Windows DPAPI 解封。
func unsealDPAPIKey([]byte) ([]byte, error) {
	return nil, errNotLegacyDPAPI
}
