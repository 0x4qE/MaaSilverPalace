package launcher

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 首次运行准备的六个阶段标识。
const (
	StageCheck = "S1/6 CHECK"
	StageProbe = "S2/6 PROBE"
	StageGUI   = "S3/6 GUI"
	StageCore  = "S4/6 CORE"
	StageOCR   = "S5/6 OCR"
	StageReady = "S6/6 READY"
)

// StageError 包装带有阶段标记的准备失败错误。
type StageError struct {
	Stage string
	Err   error
}

func (e *StageError) Error() string { return e.Err.Error() }
func (e *StageError) Unwrap() error { return e.Err }

// BootstrapUI 负责首次运行准备阶段的终端进度展示与 setup/bootstrap.log 落盘。
type BootstrapUI struct {
	out         io.Writer
	vt          bool
	interactive bool
	logFile     *os.File
	lastDraw    time.Time
	lastBucket  int
}

// NewBootstrapUI 初始化终端输出与 bootstrap.log 记录器。
func NewBootstrapUI(root string, out io.Writer, vt, interactive bool) *BootstrapUI {
	if out == nil {
		out = io.Discard
	}
	ui := &BootstrapUI{
		out:         out,
		vt:          vt,
		interactive: interactive,
		lastBucket:  -1,
	}
	setupDir := filepath.Join(root, "setup")
	if err := os.MkdirAll(setupDir, 0o755); err == nil {
		logPath := filepath.Join(setupDir, "bootstrap.log")
		if f, oErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); oErr == nil {
			ui.logFile = f
			ui.Logf("bootstrap session started (root=%s)", root)
		}
	}
	return ui
}

// Close 关闭日志文件句柄。
func (u *BootstrapUI) Close() {
	if u.logFile != nil {
		_ = u.logFile.Close()
		u.logFile = nil
	}
}

// Logf 向 setup/bootstrap.log 写入带时间戳的诊断行。
func (u *BootstrapUI) Logf(format string, args ...any) {
	if u.logFile == nil {
		return
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	_, _ = fmt.Fprintf(u.logFile, "[%s] %s\n", ts, fmt.Sprintf(format, args...))
}

// PrintBanner 输出启动横幅与首次运行提示。
func (u *BootstrapUI) PrintBanner(version string) {
	banner := strings.Join([]string{
		"",
		"   ,---.    ,---.    ____        ____        .-'''-.  .-------.   ",
		"   |    \\  /    |  .'  __ `.   .'  __ `.    / _     \\ \\  _(`)_ \\  ",
		"   |  ,  \\/  ,  | /   '  \\  \\ /   '  \\  \\  (`' )/`--' | (_ o._)|  ",
		"   |  |\\_   /|  | |___|  /  | |___|  /  | (_ o _).    |  (_,_) /  ",
		"   |  _( )_/ |  |    _.-`   |    _.-`   |  (_,_). '.  |   '-.-'   ",
		"   | (_ o _) |  | .'   _    | .'   _    | .---.  \\  : |   |       ",
		"   |  (_,_)  |  | |  _( )_  | |  _( )_  | \\    `-'  | |   |       ",
		"   |  |      |  | \\ (_ o _) / \\ (_ o _) /  \\       /  /   )       ",
		"   '--'      '--'  '.(_,_).'   '.(_,_).'    `-...-'   `---'       ",
		"",
		fmt.Sprintf("  MaaSilverPalace  %s", version),
		"  白银之城开源助手 - 首次运行准备",
		"  ==============================================================",
		"  首次打开需要补齐运行组件，完成后自动启动界面，以后打开无需等待。",
		"  请勿关闭此窗口；若速度过慢会自动切换备用线路。",
		"",
	}, "\n") + "\n"
	_, _ = io.WriteString(u.out, banner)
	u.Logf("version=%s", version)
}

// StageLine 输出单个阶段的完成或失败摘要行。
func (u *BootstrapUI) StageLine(tag, title, status string) {
	pad := max(2, 34-displayWidth(title))
	dots := strings.Repeat(".", pad)
	label := fmt.Sprintf("%-12s", "["+tag+"]")
	if u.vt {
		_, _ = fmt.Fprintf(u.out, "\r\x1b[2K  %s %s %s %s\n", label, title, dots, status)
	} else {
		_, _ = fmt.Fprintf(u.out, "  %s %s %s %s\n", label, title, dots, status)
	}
	u.Logf("[%s] %s -> %s", tag, title, status)
}

// ResetProgress 重置单次下载尝试的刷新节流状态。
func (u *BootstrapUI) ResetProgress() {
	u.lastDraw = time.Time{}
	u.lastBucket = -1
}

// StageProgress 输出实时下载进度条或 25% 档位进度。
func (u *BootstrapUI) StageProgress(tag, title string, done, total int64, bps float64) {
	now := time.Now()
	finished := total > 0 && done >= total
	label := fmt.Sprintf("%-12s", "["+tag+"]")
	if u.vt {
		if !finished && !u.lastDraw.IsZero() && now.Sub(u.lastDraw) < 120*time.Millisecond {
			return
		}
		u.lastDraw = now
		bar := renderProgressBar(done, total, bps)
		if finished {
			_, _ = fmt.Fprintf(u.out, "\r\x1b[2K  %s %s\n               %s\n", label, title, bar)
		} else {
			_, _ = fmt.Fprintf(u.out, "\r\x1b[2K  %s %s  %s", label, title, bar)
		}
		return
	}
	if total <= 0 {
		return
	}
	pct := int((done * 100) / total)
	bucket := pct / 25
	if finished {
		bucket = 4
	}
	if bucket <= u.lastBucket {
		return
	}
	u.lastBucket = bucket
	_, _ = fmt.Fprintf(u.out, "  %s %s  %s\n", label, title, renderProgressBar(done, total, bps))
}

// Note 输出切换线路或路径提示。
func (u *BootstrapUI) Note(msg string) {
	if u.vt {
		_, _ = fmt.Fprintf(u.out, "\r\x1b[2K      提示：%s\n", msg)
	} else {
		_, _ = fmt.Fprintf(u.out, "      提示：%s\n", msg)
	}
	u.Logf("note: %s", msg)
}

// PrintComplete 输出全部组件就绪提示。
func (u *BootstrapUI) PrintComplete() {
	_, _ = io.WriteString(u.out, "\n  全部准备就绪，正在启动 MaaSilverPalace 界面...\n")
	u.Logf("bootstrap complete")
}

// PrintFailure 输出人类可读的失败原因与排障指引。
func (u *BootstrapUI) PrintFailure(stageTag string, err error) {
	reason := HumanizeError(err)
	_, _ = fmt.Fprintf(u.out, "\n  [!] 准备未完成，停在阶段 [%s]\n", stageTag)
	_, _ = fmt.Fprintf(u.out, "      原因：%s\n", reason)
	_, _ = io.WriteString(u.out, "      处理：可直接重新打开重试；若仍失败，请把本窗口截图连同\n")
	_, _ = io.WriteString(u.out, "            setup\\bootstrap.log 发至 QQ 群 1125166753 或 GitHub Issues。\n")
	u.Logf("FAILED stage=%s err=%v", stageTag, err)
}

// WaitBeforeClose 在交互式窗口发生错误时暂停等待用户确认。
func (u *BootstrapUI) WaitBeforeClose(noLaunch bool) {
	if noLaunch || !u.interactive {
		return
	}
	_, _ = io.WriteString(u.out, "\n  按回车键关闭窗口...")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func renderProgressBar(done, total int64, bps float64) string {
	speedMB := bps / (1024 * 1024)
	doneMB := float64(done) / (1024 * 1024)
	if total <= 0 {
		return fmt.Sprintf("%.1f MB  %.1f MB/s", doneMB, speedMB)
	}
	pct := min(100, max(0, int((done*100)/total)))
	const width = 20
	filled := (pct * width) / 100
	bar := strings.Repeat("#", filled) + strings.Repeat("-", width-filled)
	totalMB := float64(total) / (1024 * 1024)
	return fmt.Sprintf("[%s] %3d%%  %.1f/%.1f MB  %.1f MB/s", bar, pct, doneMB, totalMB, speedMB)
}

func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		if r > 127 {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// HasNonASCIIOrSpace 检查安装路径是否包含中文字符或空格。
func HasNonASCIIOrSpace(path string) bool {
	for _, r := range path {
		if r > 127 || r == ' ' {
			return true
		}
	}
	return false
}

// SourceLabel 将下载 URL 转换为面向用户的中文线路标签。
func SourceLabel(rawURL string, idx int) string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, "gh-proxy") || strings.Contains(lower, "ghfast"):
		return fmt.Sprintf("国内加速源 #%d", idx)
	case strings.Contains(lower, "jsdelivr"):
		return "CDN 加速源"
	case strings.Contains(lower, "github.com") || strings.Contains(lower, "githubusercontent"):
		return "GitHub 官方源"
	default:
		return fmt.Sprintf("下载线路 #%d", idx)
	}
}

// HumanizeError 将常见网络、校验与权限错误翻译为面向终端用户的中文说明。
func HumanizeError(err error) string {
	if err == nil {
		return "未知错误"
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return "下载连接超时，请检查网络或代理设置"
	case strings.Contains(lower, "connection refused") || strings.Contains(lower, "no such host") || strings.Contains(lower, "dial tcp"):
		return "无法连接到下载服务器，请检查网络是否畅通"
	case strings.Contains(lower, "sha-256") || strings.Contains(lower, "checksum"):
		return "下载文件校验未通过（可能传输中断），请重试"
	case strings.Contains(lower, "permission") || strings.Contains(lower, "access is denied"):
		return "当前目录没有写入权限，请移动到非系统盘英文目录"
	case strings.Contains(lower, "http 404"):
		return "下载资源暂不可用（HTTP 404），请稍后重试或检查是否需要更新版本"
	case strings.Contains(lower, "http 5"):
		return "下载线路暂时繁忙（服务器错误），请稍后重试"
	case strings.Contains(lower, "bootstrap_manifest.json"):
		return "缺少首次启动下载清单 setup/bootstrap_manifest.json，请重新解压安装包"
	default:
		return msg
	}
}
