//go:build windows

package platform

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// PreventSystemSleep 在任务执行期间阻止 Windows 自动休眠与息屏，并返回恢复闭包。
func PreventSystemSleep() func() {
	_, _, _ = procSetThreadExecutionState.Call(esContinuous | esSystemRequired | esDisplayRequired)
	return func() {
		_, _, _ = procSetThreadExecutionState.Call(esContinuous)
	}
}

// CheckAutoHDR 检查 DirectXUserGlobalSettings 的 AutoHDREnable 位掩码（0x1==0 表示关闭；0x1 与 0x1000 均置位表示开启）。
func CheckAutoHDR(exeName string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\DirectX\UserGpuPreferences`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return false
	}
	for _, n := range names {
		if exeName != "" && !strings.EqualFold(filepath.Base(n), exeName) {
			continue
		}
		val, _, vErr := k.GetStringValue(n)
		if vErr != nil {
			continue
		}
		for part := range strings.SplitSeq(val, ";") {
			if after, ok := strings.CutPrefix(strings.TrimSpace(part), "AutoHDREnable="); ok {
				var mask int
				for _, ch := range after {
					if ch >= '0' && ch <= '9' {
						mask = mask*10 + int(ch-'0')
					}
				}
				if (mask&0x1) != 0 && (mask&0x1000) != 0 {
					return true
				}
				if (mask & 0x1) == 0 {
					return false
				}
			}
		}
	}
	return false
}

// MeasureWindowOcclusion 以 cols x rows 网格调用 WindowFromPoint（自动忽略 WS_EX_TRANSPARENT 穿透桌宠），返回遮挡比例 [0, 1]。
func MeasureWindowOcclusion(hwnd uintptr, cols, rows int) float64 {
	if hwnd == 0 || cols <= 0 || rows <= 0 {
		return 0
	}
	var rc winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	if w <= 0 || h <= 0 {
		return 0
	}
	var origin winPoint
	_, _, _ = procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin)))
	occluded := 0
	total := cols * rows
	for r := range rows {
		sy := int(origin.Y) + (r*h+h/2)/rows
		for c := range cols {
			sx := int(origin.X) + (c*w+w/2)/cols
			packed := uintptr(uint32(int32(sx))) | (uintptr(uint32(int32(sy))) << 32)
			hit, _, _ := procWindowFromPoint.Call(packed)
			if hit != 0 && hit != hwnd {
				occluded++
			}
		}
	}
	return float64(occluded) / float64(total)
}
