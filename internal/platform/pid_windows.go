//go:build windows

package platform

import "unsafe"

// FindWindowPID 查询匹配窗口所属的进程 PID，供 sp_native 进程级 WASAPI 音频采集使用。
func FindWindowPID(classRe, titleRe string) (uint32, bool) {
	win, ok := FindMatchingWindow(classRe, titleRe)
	if !ok || win.HWND == 0 {
		return 0, false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(win.HWND, uintptr(unsafe.Pointer(&pid)))
	return pid, pid != 0
}
