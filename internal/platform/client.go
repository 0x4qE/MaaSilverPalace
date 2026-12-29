package platform

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// LaunchMode 定义游戏客户端的附着或拉起策略。
type LaunchMode string

const (
	LaunchAttachExisting LaunchMode = "attach_existing"
	LaunchClientOrLaunch LaunchMode = "launch_if_needed"
	LaunchViaLauncher    LaunchMode = "via_launcher"
	LaunchCheckOnly      LaunchMode = "check_only"
)

// ClientInspection 描述目标渠道客户端的运行态、提权态与本地安装路径探测结果。
type ClientInspection struct {
	Channel        contract.ChannelID `json:"channel"`
	Running        bool               `json:"running"`
	Elevated       bool               `json:"elevated"`
	WindowTitle    string             `json:"window_title,omitempty"`
	WindowClass    string             `json:"window_class,omitempty"`
	ClientWidth    int                `json:"client_width,omitempty"`
	ClientHeight   int                `json:"client_height,omitempty"`
	ExecutablePath string             `json:"executable_path,omitempty"`
	LauncherPath   string             `json:"launcher_path,omitempty"`
	ClientPath     string             `json:"client_path,omitempty"`
	InstallDir     string             `json:"install_dir,omitempty"`
	HasBilibiliSDK bool               `json:"has_bilibili_sdk"`
}

// InspectClient 检测运行中的游戏窗口，自动区分 B 服 SDK、官服与国际服安装目录及可执行路径。
func InspectClient(cfg config.Snapshot, requested contract.ChannelID, explicitPath string) ClientInspection {
	spec, ok := cfg.ChannelByID(string(requested))
	if !ok && len(cfg.Channels) > 0 {
		spec = cfg.Channels[0]
	}
	res := ClientInspection{
		Channel:        contract.ChannelID(spec.ID),
		Elevated:       IsElevated(),
		HasBilibiliSDK: spec.HasBilibiliSDK,
	}

	if win, matched := FindMatchingWindow(spec.WindowClassRegex, spec.WindowTitleRegex); matched {
		res.Running = true
		res.WindowTitle = win.Title
		res.WindowClass = win.ClassName
		res.ClientWidth = win.Width
		res.ClientHeight = win.Height
		res.ExecutablePath = win.ExePath
		res.ClientPath = win.ExePath
		if win.ExePath != "" {
			res.InstallDir = filepath.Dir(win.ExePath)
			if detected, ok := DetectChannelBySDKFiles(cfg, res.InstallDir); ok {
				res.Channel = detected
				res.HasBilibiliSDK = detected == contract.ChannelBilibiliCN
			}
		}
		return res
	}

	return InspectInstallSpec(spec, cfg, res, explicitPath)
}

// InspectInstallSpec 在不枚举实时窗口的情况下解析本地目录对应的渠道、启动器与客户端路径。
func InspectInstallSpec(spec config.ChannelSpec, cfg config.Snapshot, res ClientInspection, explicitPath string) ClientInspection {
	installDir, launcherPath, clientPath := resolveChannelInstall(spec, explicitPath)
	res.InstallDir = installDir
	res.LauncherPath = launcherPath
	res.ClientPath = clientPath
	if res.HasBilibiliSDK {
		if launcherPath != "" {
			res.ExecutablePath = launcherPath
		} else {
			res.ExecutablePath = clientPath
		}
	} else {
		if clientPath != "" {
			res.ExecutablePath = clientPath
		} else {
			res.ExecutablePath = launcherPath
		}
	}

	if detected, ok := DetectChannelBySDKFiles(cfg, installDir, filepath.Dir(clientPath)); ok {
		res.Channel = detected
		res.HasBilibiliSDK = detected == contract.ChannelBilibiliCN
	}
	return res
}

// LaunchOrAttach 在 Windows 上校验管理员权限，并按模式附着或启动目标渠道客户端。
func LaunchOrAttach(cfg config.Snapshot, ch contract.ChannelID, mode LaunchMode, explicitPath string, dryRun bool) (ClientInspection, error) {
	info := InspectClient(cfg, ch, explicitPath)
	if !info.Elevated {
		return info, contract.NewFault(
			contract.ErrUIPIPermissionDenied,
			"administrator privileges are required on Windows to interact with UnrealWindow (UIPI)",
		)
	}
	if info.Running || dryRun || mode == LaunchCheckOnly {
		return info, nil
	}
	if mode == LaunchAttachExisting {
		return info, contract.NewFault(
			contract.ErrWindowNotFound,
			fmt.Sprintf("SilverPalace (%s) is not running and launch mode is attach_existing", ch),
		)
	}
	spec, ok := cfg.ChannelByID(string(ch))
	if !ok {
		return info, contract.NewFault(contract.ErrConfigInvalid, fmt.Sprintf("unknown channel %q", ch))
	}
	if spec.ProtocolURL != "" {
		if err := openProtocolURLMediumIntegrity(spec.ProtocolURL); err != nil {
			return info, contract.WrapFault(contract.ErrControllerFailed, "open channel protocol url", err)
		}
		return info, nil
	}
	// B 服需经启动器 IPC，且托盘最小化的官服/国际服启动器也须走启动器流程还原。
	if (ch == contract.ChannelBilibiliCN || info.HasBilibiliSDK || (info.LauncherPath != "" && isTrayLauncherRunning())) && mode == LaunchClientOrLaunch {
		mode = LaunchViaLauncher
	}
	if mode == LaunchViaLauncher {
		return launchViaLauncherAndWait(cfg, spec, info)
	}
	return launchClientAndWait(cfg, spec, info)
}

func launchViaLauncherAndWait(cfg config.Snapshot, spec config.ChannelSpec, info ClientInspection) (ClientInspection, error) {
	win, found := findChannelLauncherWindow(spec)
	if !found {
		launcherExe := info.LauncherPath
		if launcherExe == "" {
			launcherExe = info.ExecutablePath
		}
		if launcherExe == "" {
			return info, contract.NewFault(
				contract.ErrWindowNotFound,
				fmt.Sprintf("could not locate launcher executable for channel %s; specify path in local.toml or open launcher manually", spec.ID),
			)
		}
		if err := spawnDetachedExecutable(launcherExe, filepath.Dir(launcherExe)); err != nil {
			return info, contract.WrapFault(contract.ErrControllerFailed, fmt.Sprintf("spawn launcher %s", launcherExe), err)
		}
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			if w, ok := findChannelLauncherWindow(spec); ok {
				win = w
				found = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !found {
			return info, contract.NewFault(
				contract.ErrWindowNotFound,
				fmt.Sprintf("launcher window did not appear within 25s for channel %s (%s)", spec.ID, launcherExe),
			)
		}
		time.Sleep(2500 * time.Millisecond)
	} else {
		time.Sleep(300 * time.Millisecond)
	}

	startX := spec.LauncherStartX
	startY := spec.LauncherStartY
	if startX <= 0 || startX >= 1 {
		startX = 0.860
	}
	if startY <= 0 || startY >= 1 {
		startY = 0.801
	}
	hold := time.Duration(max(cfg.Input.MouseHoldMs, 40)) * time.Millisecond
	if !ClickWindowRelative(win.HWND, startX, startY, hold) {
		return info, contract.NewFault(
			contract.ErrControllerFailed,
			fmt.Sprintf("failed to click Start Game button on launcher window for channel %s", spec.ID),
		)
	}
	clicks := 1
	lastClick := time.Now()
	return waitForGameWindow(spec, info, func() {
		if clicks >= 3 || time.Since(lastClick) < 8*time.Second {
			return
		}
		if IsProcessNameRunning("SilverPalaceClient.exe", "SilverPalaceClient-Win64-Shipping.exe") {
			return
		}
		if lw, ok := findChannelLauncherWindow(spec); ok {
			if ClickWindowRelative(lw.HWND, startX, startY, hold) {
				clicks++
				lastClick = time.Now()
			}
		}
	})
}

func launchClientAndWait(cfg config.Snapshot, spec config.ChannelSpec, info ClientInspection) (ClientInspection, error) {
	if info.ClientPath == "" {
		return launchViaLauncherAndWait(cfg, spec, info)
	}
	if err := spawnDetachedExecutable(info.ClientPath, filepath.Dir(info.ClientPath)); err != nil {
		return info, contract.WrapFault(contract.ErrControllerFailed, fmt.Sprintf("spawn client %s", info.ClientPath), err)
	}
	return waitForGameWindow(spec, info, nil)
}

func waitForGameWindow(spec config.ChannelSpec, info ClientInspection, onTick func()) (ClientInspection, error) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if gw, ok := FindMatchingWindow(spec.WindowClassRegex, spec.WindowTitleRegex); ok && gw.Width > 0 && gw.Height > 0 {
			time.Sleep(3 * time.Second)
			if stable, stillOK := FindMatchingWindow(spec.WindowClassRegex, spec.WindowTitleRegex); stillOK && stable.Width > 0 && stable.Height > 0 {
				info.Running = true
				info.WindowTitle = stable.Title
				info.WindowClass = stable.ClassName
				info.ClientWidth = stable.Width
				info.ClientHeight = stable.Height
				if stable.ExePath != "" {
					info.ExecutablePath = stable.ExePath
					info.ClientPath = stable.ExePath
				}
				return info, nil
			}
		}
		if onTick != nil {
			onTick()
		}
		time.Sleep(500 * time.Millisecond)
	}
	return info, contract.NewFault(
		contract.ErrWindowNotFound,
		fmt.Sprintf("game window did not stay ready within 60s for channel %s", spec.ID),
	)
}

func findChannelLauncherWindow(spec config.ChannelSpec) (WindowMatch, bool) {
	clsRe := spec.LauncherClassRegex
	if clsRe == "" {
		clsRe = `^Qt.*QWindow.*$`
	}
	titleRe := spec.LauncherTitleRegex
	if titleRe == "" {
		titleRe = `^(白银之城.*|Silver\s*Palace.*)$`
	}
	matches := FindAllMatchingWindows(clsRe, titleRe)
	return SelectChannelLauncherMatch(spec, matches)
}

// SelectChannelLauncherMatch 按渠道身份筛选启动器窗口；当唯一候选的 ExePath 已知且已被否决为其他渠道时，禁止兜底绑定。
func SelectChannelLauncherMatch(spec config.ChannelSpec, matches []WindowMatch) (WindowMatch, bool) {
	if len(matches) == 0 {
		return WindowMatch{}, false
	}
	for _, m := range matches {
		if m.ExePath != "" && MatchesChannelIdentity(spec, filepath.Base(m.ExePath), filepath.Dir(m.ExePath)) {
			return m, true
		}
	}
	if len(matches) == 1 && matches[0].ExePath == "" {
		return matches[0], true
	}
	return WindowMatch{}, false
}

// CloseClient 向游戏窗口发送 WM_CLOSE 并按需关闭启动器窗口。
func CloseClient(cfg config.Snapshot, ch contract.ChannelID, closeLauncher bool, timeout time.Duration, dryRun bool) (bool, error) {
	spec, ok := cfg.ChannelByID(string(ch))
	if !ok && len(cfg.Channels) > 0 {
		spec = cfg.Channels[0]
	}
	win, matched := FindMatchingWindow(spec.WindowClassRegex, spec.WindowTitleRegex)
	if !matched {
		return true, nil
	}
	if dryRun {
		return true, nil
	}
	closed := CloseWindowGracefully(win.HWND, timeout)
	if closeLauncher {
		cleanupLauncherWindows(spec)
	}
	return closed, nil
}
