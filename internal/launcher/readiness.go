package launcher

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolveAppRoot 解析启动器对应的应用根目录（优先使用显式参数，否则回退可执行文件目录）。
func ResolveAppRoot(explicit string) string {
	if explicit != "" {
		if abs, err := filepath.Abs(explicit); err == nil {
			return abs
		}
		return explicit
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if IsFile(filepath.Join(dir, "app", "interface.json")) {
			return filepath.Join(dir, "app")
		}
		return dir
	}
	cwd, _ := os.Getwd()
	return cwd
}

// CheckRuntimeReady 校验纯 Go + MaaFramework + MXU + PaddleOCR 目录布局是否完整就绪。
func CheckRuntimeReady(root string) (bool, []string) {
	var missing []string
	if !IsFile(filepath.Join(root, "interface.json")) && !IsFile(filepath.Join(root, "assets", "interface.json")) {
		missing = append(missing, "interface.json")
	}
	if findAgentBinary(root) == "" {
		missing = append(missing, "agent/maasp")
	}
	if findMaaFWLibrary(root) == "" {
		missing = append(missing, "maafw/MaaFramework")
	}
	ocrDir := filepath.Join(root, "resource", "base", "model", "ocr")
	if !isDir(ocrDir) {
		ocrDir = filepath.Join(root, "assets", "resource", "base", "model", "ocr")
	}
	if !hasMinSize(filepath.Join(ocrDir, "det.onnx"), 512*1024) {
		missing = append(missing, "model/ocr/det.onnx")
	}
	if !hasMinSize(filepath.Join(ocrDir, "rec.onnx"), 512*1024) {
		missing = append(missing, "model/ocr/rec.onnx")
	}
	if findMXUBinary(root) == "" {
		missing = append(missing, "MXU")
	}
	return len(missing) == 0, missing
}

func checkInstallWritable(root string) error {
	probe := filepath.Join(root, "setup", ".write_probe")
	if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return err
	}
	return os.Remove(probe)
}

func findAgentBinary(root string) string {
	candidates := []string{
		filepath.Join(root, "agent", "maasp.exe"),
		filepath.Join(root, "agent", "maasp"),
	}
	for _, c := range candidates {
		if IsFile(c) {
			return c
		}
	}
	return ""
}

func findMaaFWLibrary(root string) string {
	candidates := []string{
		filepath.Join(root, "maafw", "MaaFramework.dll"),
		filepath.Join(root, "maafw", "libMaaFramework.so"),
		filepath.Join(root, "maafw", "libMaaFramework.dylib"),
	}
	for _, c := range candidates {
		if IsFile(c) {
			return c
		}
	}
	return ""
}

func findMXUBinary(root string) string {
	return FindMXUBinaryForOS(root, runtime.GOOS)
}

// FindMXUBinaryForOS 按目标操作系统在应用目录中定位 MXU 图形界面可执行文件。
func FindMXUBinaryForOS(root, goos string) string {
	exeSelf, _ := os.Executable()
	var names []string
	switch goos {
	case "windows":
		names = []string{"MXU.exe", "mxu.exe", "MaaSilverPalaceGUI.exe"}
	case "darwin":
		names = []string{
			filepath.Join("mxu.app", "Contents", "MacOS", "mxu"),
			filepath.Join("MXU.app", "Contents", "MacOS", "MXU"),
			"mxu",
			"MXU",
			"MaaSilverPalaceGUI",
		}
	default:
		names = []string{"mxu", "MXU", "MaaSilverPalaceGUI"}
	}
	for _, n := range names {
		cand := filepath.Join(root, n)
		if IsFile(cand) && !samePath(cand, exeSelf) {
			return cand
		}
	}
	return ""
}

func samePath(a, b string) bool {
	aa, e1 := filepath.Abs(a)
	ab, e2 := filepath.Abs(b)
	return e1 == nil && e2 == nil && strings.EqualFold(aa, ab)
}

// IsFile 判断路径指向的常规文件是否存在。
func IsFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func hasMinSize(p string, minBytes int64) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() >= minBytes
}
