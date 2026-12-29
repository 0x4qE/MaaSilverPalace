//go:build windows

package platform

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	maa "github.com/MaaXYZ/maa-framework-go/v4"
	"github.com/MaaXYZ/maa-framework-go/v4/controller/win32"
	"golang.org/x/sys/windows"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procEnumWindows                   = modUser32.NewProc("EnumWindows")
	procGetClassNameW                 = modUser32.NewProc("GetClassNameW")
	procGetWindowTextW                = modUser32.NewProc("GetWindowTextW")
	procIsWindow                      = modUser32.NewProc("IsWindow")
	procIsWindowVisible               = modUser32.NewProc("IsWindowVisible")
	procIsIconic                      = modUser32.NewProc("IsIconic")
	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procGetForegroundWindow           = modUser32.NewProc("GetForegroundWindow")
	procSetForegroundWindow           = modUser32.NewProc("SetForegroundWindow")
	procGetWindowThreadProcessId      = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput             = modUser32.NewProc("AttachThreadInput")
	procSetWindowPos                  = modUser32.NewProc("SetWindowPos")
	procGetClientRect                 = modUser32.NewProc("GetClientRect")
	procClientToScreen                = modUser32.NewProc("ClientToScreen")
	procWindowFromPoint               = modUser32.NewProc("WindowFromPoint")
	procMapVirtualKeyW                = modUser32.NewProc("MapVirtualKeyW")
	procSendInput                     = modUser32.NewProc("SendInput")
	procPostMessageW                  = modUser32.NewProc("PostMessageW")
	procIsHungAppWindow               = modUser32.NewProc("IsHungAppWindow")
	procSetCursorPos                  = modUser32.NewProc("SetCursorPos")
	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")

	procSetThreadExecutionState = modKernel32.NewProc("SetThreadExecutionState")
	procIsUserAnAdmin           = modShell32.NewProc("IsUserAnAdmin")
	procShellExecuteW           = modShell32.NewProc("ShellExecuteW")

	dpiInitOnce sync.Once
)

func ensurePerMonitorDPIAware() {
	dpiInitOnce.Do(func() {
		if procSetProcessDpiAwarenessContext.Find() == nil {
			// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
			_, _, _ = procSetProcessDpiAwarenessContext.Call(^uintptr(3))
		}
	})
}

const (
	swRestore           = 9
	wmClose             = 0x0010
	hwndNoTopMost       = ^uintptr(1) // (HWND)-2
	swpNoMove           = 0x0002
	swpNoSize           = 0x0001
	swpNoActivate       = 0x0010
	inputMouse          = 0
	inputKeyboard       = 1
	keyeventfKeyUp      = 0x0002
	keyeventfScancode   = 0x0008
	mouseeventfMove     = 0x0001
	mouseeventfLeftDn   = 0x0002
	mouseeventfLeftUp   = 0x0004
	mouseeventfRightDn  = 0x0008
	mouseeventfRightUp  = 0x0010
	mouseeventfMiddleDn = 0x0020
	mouseeventfMiddleUp = 0x0040
	mouseeventfWheel    = 0x0800
	mouseStepQuantumPx  = 60
	esContinuous        = 0x80000000
	esSystemRequired    = 0x00000001
	esDisplayRequired   = 0x00000002
)

type winRect struct{ Left, Top, Right, Bottom int32 }
type winPoint struct{ X, Y int32 }

func defaultOSControllerKind() contract.ControllerKind {
	return contract.ControllerWin32
}

// NewWin32GameController 为指定游戏窗口句柄创建并连接 MaaFramework Win32 控制器（FramePool）。
func NewWin32GameController(hwnd uintptr, shortSide int32, foreground ...bool) (*maa.Controller, error) {
	if hwnd == 0 {
		return nil, contract.NewFault(contract.ErrControllerFailed, "invalid zero hwnd")
	}
	scMethod, err := win32.ParseScreencapMethod("FramePool")
	if err != nil {
		return nil, contract.WrapFault(contract.ErrControllerFailed, "parse win32 screencap method", err)
	}
	method := "SendMessageWithWindowPos"
	if len(foreground) > 0 && foreground[0] {
		method = "Seize"
	}
	inMethod, err := win32.ParseInputMethod(method)
	if err != nil {
		return nil, contract.WrapFault(contract.ErrControllerFailed, "parse win32 input method", err)
	}
	var hwndPtr unsafe.Pointer
	*(*uintptr)(unsafe.Pointer(&hwndPtr)) = hwnd
	ctrl, err := maa.NewWin32Controller(hwndPtr, scMethod, inMethod, inMethod)
	if err != nil {
		return nil, contract.WrapFault(contract.ErrControllerFailed, "create win32 controller", err)
	}
	if shortSide > 0 {
		if err := ctrl.SetScreenshot(maa.WithScreenshotTargetShortSide(shortSide)); err != nil {
			_ = ctrl.Destroy()
			return nil, contract.WrapFault(contract.ErrControllerFailed, "set screenshot target short side", err)
		}
	}
	job, err := ctrl.PostConnect()
	if err != nil {
		_ = ctrl.Destroy()
		return nil, contract.WrapFault(contract.ErrControllerFailed, fmt.Sprintf("post connect hwnd 0x%x", hwnd), err)
	}
	if !job.Wait().Success() {
		_ = ctrl.Destroy()
		return nil, contract.NewFault(contract.ErrControllerFailed, fmt.Sprintf("win32 connect failed for hwnd 0x%x", hwnd))
	}
	return ctrl, nil
}

// IsElevated 返回当前进程是否具备 Windows 管理员权限。
func IsElevated() bool {
	ret, _, _ := procIsUserAnAdmin.Call()
	return ret != 0
}

// WindowMatch 描述枚举到的可见桌面窗口属性。
type WindowMatch struct {
	HWND      uintptr
	PID       uint32
	ClassName string
	Title     string
	Visible   bool
	Iconic    bool
	Hung      bool
	Width     int
	Height    int
	ExePath   string
}

var (
	enumWinOnce    sync.Once
	enumWinCB      uintptr
	enumWinMu      sync.Mutex
	enumWinClassRe *regexp.Regexp
	enumWinTitleRe *regexp.Regexp
	enumWinHasCls  bool
	enumWinHasTtl  bool
	enumWinActive  []WindowMatch
)

func enumWindowsCallback(hwnd uintptr, _ uintptr) uintptr {
	cls := getWindowString(procGetClassNameW, hwnd)
	if enumWinHasCls && !enumWinClassRe.MatchString(cls) {
		return 1
	}
	title := getWindowString(procGetWindowTextW, hwnd)
	if enumWinHasTtl && !enumWinTitleRe.MatchString(title) {
		return 1
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	ico, _, _ := procIsIconic.Call(hwnd)
	hung, _, _ := procIsHungAppWindow.Call(hwnd)
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	var rc winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	enumWinActive = append(enumWinActive, WindowMatch{
		HWND:      hwnd,
		PID:       pid,
		ClassName: cls,
		Title:     title,
		Visible:   vis != 0,
		Iconic:    ico != 0,
		Hung:      hung != 0,
		Width:     int(rc.Right - rc.Left),
		Height:    int(rc.Bottom - rc.Top),
		ExePath:   queryProcessImagePath(pid),
	})
	return 1
}

// FindAllMatchingWindows 枚举所有匹配类名和标题正则的可见桌面窗口。
func FindAllMatchingWindows(classRegex, titleRegex string) []WindowMatch {
	ensurePerMonitorDPIAware()
	classRe, err1 := regexp.Compile(classRegex)
	titleRe, err2 := regexp.Compile(titleRegex)
	if err1 != nil || err2 != nil {
		return nil
	}
	enumWinOnce.Do(func() {
		enumWinCB = syscall.NewCallback(enumWindowsCallback)
	})
	enumWinMu.Lock()
	defer enumWinMu.Unlock()
	enumWinClassRe = classRe
	enumWinTitleRe = titleRe
	enumWinHasCls = classRegex != ""
	enumWinHasTtl = titleRegex != ""
	enumWinActive = nil
	_, _, _ = procEnumWindows.Call(enumWinCB, 0)
	matches := enumWinActive
	enumWinActive = nil
	enumWinClassRe = nil
	enumWinTitleRe = nil
	return matches
}

// FindMatchingWindow 返回首个匹配类名和标题正则的可见窗口。
func FindMatchingWindow(classRegex, titleRegex string) (WindowMatch, bool) {
	matches := FindAllMatchingWindows(classRegex, titleRegex)
	if len(matches) == 0 {
		return WindowMatch{}, false
	}
	return matches[0], true
}

// IsProcessNameRunning 检查进程快照中是否存在任意指定可执行文件名。
func IsProcessNameRunning(names ...string) bool {
	if len(names) == 0 {
		return false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return false
	}
	for {
		exeName := windows.UTF16ToString(pe.ExeFile[:])
		for _, want := range names {
			if strings.EqualFold(exeName, want) {
				return true
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return false
}

// RestoreAndMoveToPrimary 还原最小化窗口并将其移动至主屏可见区。
func RestoreAndMoveToPrimary(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ico, _, _ := procIsIconic.Call(hwnd)
	if ico != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	}
	_, _, _ = procSetWindowPos.Call(hwnd, hwndNoTopMost, 60, 60, 0, 0, swpNoSize|swpNoActivate)
}

// CloseWindowGracefully 向窗口投递 WM_CLOSE 并在超时前等待其关闭。
func CloseWindowGracefully(hwnd uintptr, timeout time.Duration) bool {
	if hwnd == 0 {
		return true
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		valid, _, _ := procIsWindow.Call(hwnd)
		if valid == 0 {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

func getWindowString(proc *windows.LazyProc, hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := proc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func queryProcessImagePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}
