package launcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

const stallTimeout = 12 * time.Second

// BootstrapWithUI 按六阶段流程补齐并校验运行组件，同时向终端输出进度与日志。
func BootstrapWithUI(root string, noMirror bool, ui *BootstrapUI) error {
	version := contract.Build
	mf, _, err := loadManifest(root)
	if err != nil {
		ui.PrintBanner(version)
		ui.StageLine(StageCheck, "检查安装路径与写入权限", "失败")
		return &StageError{Stage: StageCheck, Err: err}
	}
	if mf.Version != "" {
		version = mf.Version
	}

	ui.PrintBanner(version)
	if err := checkInstallWritable(root); err != nil {
		ui.StageLine(StageCheck, "检查安装路径与写入权限", "失败")
		return &StageError{Stage: StageCheck, Err: err}
	}
	ui.StageLine(StageCheck, "检查安装路径与写入权限", "完成")
	if HasNonASCIIOrSpace(root) {
		ui.Note(`检测到安装路径含中文或空格，建议移到纯英文目录（如 D:\MaaSilverPalace）`)
	}

	cacheDir := filepath.Join(root, "setup", "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return &StageError{Stage: StageCheck, Err: err}
	}

	var guiArts, coreArts, ocrArts []ArtifactSpec
	for _, art := range mf.Artifacts {
		switch art.Dest {
		case "maafw":
			coreArts = append(coreArts, art)
		case "ocr":
			ocrArts = append(ocrArts, art)
		default:
			guiArts = append(guiArts, art)
		}
	}

	selected := probeArtifactSources(mf.Artifacts, noMirror, ui)

	if err := processArtifactGroup(root, cacheDir, guiArts, selected, noMirror, ui, StageGUI, "下载并安装界面程序"); err != nil {
		return &StageError{Stage: StageGUI, Err: err}
	}
	if err := processArtifactGroup(root, cacheDir, coreArts, selected, noMirror, ui, StageCore, "下载并安装画面识别引擎"); err != nil {
		return &StageError{Stage: StageCore, Err: err}
	}
	if err := processArtifactGroup(root, cacheDir, ocrArts, selected, noMirror, ui, StageOCR, "下载并安装文字识别模型"); err != nil {
		return &StageError{Stage: StageOCR, Err: err}
	}

	if ready, missing := CheckRuntimeReady(root); !ready {
		ui.StageLine(StageReady, "核对文件完整性并启动软件", "失败")
		return &StageError{Stage: StageReady, Err: fmt.Errorf("incomplete runtime after install: %s", strings.Join(missing, ", "))}
	}
	if err := writeReadyStamp(root, mf.Version); err != nil {
		ui.StageLine(StageReady, "核对文件完整性并启动软件", "失败")
		return &StageError{Stage: StageReady, Err: err}
	}
	ui.StageLine(StageReady, "核对文件完整性并启动软件", "完成")
	ui.PrintComplete()
	return nil
}

func probeArtifactSources(artifacts []ArtifactSpec, noMirror bool, ui *BootstrapUI) map[string]string {
	selected := make(map[string]string, len(artifacts))
	firstLabel := "默认线路"
	for i, art := range artifacts {
		urls := FilterURLs(art.URLs, noMirror)
		if len(urls) == 0 {
			continue
		}
		fastest := selectFastestURL(urls)
		selected[art.Name] = fastest
		ui.Logf("[%s] artifact=%s selected=%s", StageProbe, art.Name, fastest)
		if i == 0 {
			firstLabel = SourceLabel(fastest, 1)
		}
	}
	ui.StageLine(StageProbe, "挑选最快的下载线路", firstLabel)
	return selected
}

func processArtifactGroup(
	root, cacheDir string,
	arts []ArtifactSpec,
	selected map[string]string,
	noMirror bool,
	ui *BootstrapUI,
	stageTag, title string,
) error {
	if len(arts) == 0 {
		ui.StageLine(stageTag, title, "跳过")
		return nil
	}
	for idx, art := range arts {
		urls := FilterURLs(art.URLs, noMirror)
		if len(urls) == 0 {
			return fmt.Errorf("artifact %s has no usable download URLs", art.Name)
		}
		label := title
		if len(arts) > 1 {
			label = fmt.Sprintf("%s (%d/%d)", title, idx+1, len(arts))
		}
		archivePath := filepath.Join(cacheDir, art.Name)
		if err := DownloadWithFallback(urls, selected[art.Name], archivePath, art.SHA256, ui, stageTag, label); err != nil {
			return fmt.Errorf("download %s: %w", art.Name, err)
		}
		if err := installArtifact(root, archivePath, art); err != nil {
			return fmt.Errorf("install %s: %w", art.Name, err)
		}
	}
	ui.StageLine(stageTag, title, "完成")
	return nil
}

// selectFastestURL 并发执行短超时 HEAD 探测，选出响应最快的下载源。
func selectFastestURL(urls []string) string {
	if len(urls) <= 1 {
		return urls[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	winner := make(chan string, len(urls))
	client := &http.Client{Timeout: 4 * time.Second}
	for _, u := range urls {
		go func(candidate string) {
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, candidate, nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				winner <- candidate
			}
		}(u)
	}
	select {
	case fast := <-winner:
		return fast
	case <-ctx.Done():
		return urls[0]
	}
}

// DownloadWithFallback 按测速顺序依次尝试多个镜像源并校验 SHA-256，支持断流自动切换与重试。
func DownloadWithFallback(urls []string, fastest, dstPath, wantSHA256 string, ui *BootstrapUI, stageTag, label string) error {
	if wantSHA256 != "" && verifyFileSHA256(dstPath, wantSHA256) == nil {
		ui.Logf("[%s] cache hit: %s", stageTag, filepath.Base(dstPath))
		return nil
	}
	ordered := orderCandidates(urls, fastest)
	maxRounds := 2
	if len(ordered) == 1 {
		maxRounds = 3
	}
	var lastErr error
	attemptNum := 0
	for round := range maxRounds {
		if round > 0 {
			time.Sleep(time.Duration(round) * 1500 * time.Millisecond)
		}
		for idx, rawURL := range ordered {
			attemptNum++
			if attemptNum > 1 {
				if idx > 0 {
					ui.Note(fmt.Sprintf("当前线路较慢或中断，正在自动切换%s...", SourceLabel(rawURL, idx+1)))
				} else {
					ui.Note(fmt.Sprintf("源站短暂异常，正在进行第 %d 次重试...", round+1))
				}
			}
			ui.ResetProgress()
			started := time.Now()
			err := downloadSingleAttempt(rawURL, dstPath, wantSHA256, ui, stageTag, label)
			if err == nil {
				ui.Logf("[%s] downloaded %s via %s in %s", stageTag, filepath.Base(dstPath), rawURL, time.Since(started).Round(time.Millisecond))
				return nil
			}
			lastErr = err
			ui.Logf("[%s] attempt %d failed url=%s err=%v", stageTag, attemptNum, rawURL, err)
		}
	}
	return lastErr
}

func downloadSingleAttempt(rawURL, dstPath, wantSHA256 string, ui *BootstrapUI, stageTag, label string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stallTimer := time.AfterFunc(stallTimeout, cancel)
	defer stallTimer.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}

	partPath := dstPath + ".part"
	out, err := os.Create(partPath)
	if err != nil {
		return err
	}
	h := sha256.New()
	buf := make([]byte, 64*1024)
	var done int64
	total := resp.ContentLength
	started := time.Now()

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			stallTimer.Reset(stallTimeout)
			chunk := buf[:n]
			if _, wErr := out.Write(chunk); wErr != nil {
				_ = out.Close()
				_ = os.Remove(partPath)
				return wErr
			}
			_, _ = h.Write(chunk)
			done += int64(n)
			elapsed := max(time.Since(started).Seconds(), 0.001)
			ui.StageProgress(stageTag, label, done, total, float64(done)/elapsed)
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			_ = out.Close()
			_ = os.Remove(partPath)
			return rErr
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(partPath)
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if wantSHA256 != "" && !strings.EqualFold(got, wantSHA256) {
		_ = os.Remove(partPath)
		return fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, wantSHA256)
	}
	return os.Rename(partPath, dstPath)
}
