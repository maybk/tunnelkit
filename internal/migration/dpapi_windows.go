//go:build windows

package migration

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dpapiBlobHeader 是 Windows DPAPI CryptProtectData 输出的标准 20 字节版本与提供程序魔数头。
var dpapiBlobHeader = [...]byte{
	0x01, 0x00, 0x00, 0x00,
	0xD0, 0x8C, 0x9D, 0xDF, 0x01, 0x15, 0xD1, 0x11,
	0x8C, 0x7A, 0x00, 0xC0, 0x4F, 0xC2, 0x97, 0xEB,
}

func hasDPAPIMagic(raw []byte) bool {
	return len(raw) >= len(dpapiBlobHeader) && bytes.Equal(raw[:len(dpapiBlobHeader)], dpapiBlobHeader[:])
}

// unsealDPAPIKey 在 Windows 上解封旧版通过当前用户 DPAPI 封装的主密钥。
func unsealDPAPIKey(sealed []byte) ([]byte, error) {
	if !hasDPAPIMagic(sealed) {
		return nil, errNotLegacyDPAPI
	}
	if len(sealed) == 0 || len(sealed) > math.MaxUint32 {
		return nil, errors.New("旧版 Windows DPAPI 主密钥体积超出限制")
	}
	inBlob := windows.DataBlob{
		Size: uint32(len(sealed)), //nolint:gosec // G115: 上方已校验 len(sealed) <= math.MaxUint32
		Data: &sealed[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return nil, fmt.Errorf("解封旧版 Windows DPAPI 主密钥失败: %w", err)
	}
	defer func() {
		if outBlob.Data != nil && outBlob.Size > 0 {
			clear(unsafe.Slice(outBlob.Data, outBlob.Size)) //nolint:gosec // G103: 归零 Win32 DPAPI 解封后的明文缓冲区
		}
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data))) //nolint:gosec // G103: 释放 Win32 DPAPI 输出缓冲区
	}()

	out := make([]byte, outBlob.Size)
	if outBlob.Size > 0 {
		copy(out, unsafe.Slice(outBlob.Data, outBlob.Size)) //nolint:gosec // G103: 复制 Win32 DPAPI 输出缓冲区
	}
	return out, nil
}
