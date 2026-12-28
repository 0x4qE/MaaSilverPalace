//go:build !windows

package platform

// FindWindowPID 在非 Windows 平台返回未找到。
func FindWindowPID(_, _ string) (uint32, bool) { return 0, false }
