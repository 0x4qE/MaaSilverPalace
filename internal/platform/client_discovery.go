package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

func isBilibiliFolderName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if !strings.Contains(low, "bili") {
		return false
	}
	return strings.Contains(low, "silver") || strings.Contains(low, "白银")
}

func hasBilibiliMarkers(dir string) bool {
	if dir == "" || dir == "." {
		return false
	}
	cur := filepath.Clean(dir)
	for range 16 {
		if cur == "" || cur == "." {
			break
		}
		if isBilibiliFolderName(filepath.Base(cur)) {
			return true
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	probes := []string{
		dir,
		filepath.Dir(dir),
		filepath.Join(dir, "SilverPalace", "Binaries", "Win64"),
		filepath.Join(dir, "SilverPalace", "Plugins"),
		filepath.Join(dir, "Game", "Silver Palace BiliBili"),
		filepath.Join(dir, "Game", "Silver Palace BiliBili", "SilverPalace", "Binaries", "Win64"),
	}
	for _, d := range probes {
		if isFile(filepath.Join(d, "PCGameSDK.dll")) || isFile(filepath.Join(d, "BLPlatform64.dll")) {
			return true
		}
		if strings.HasSuffix(strings.ToLower(d), "silver palace bilibili") && isDir(d) {
			return true
		}
	}
	return false
}

func isGlobalFolderName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if !strings.Contains(low, "global") {
		return false
	}
	return strings.Contains(low, "silver") || strings.Contains(low, "白银")
}

// HasGlobalMarkers 向上遍历父目录至根目录，兼容版本子目录及多层 UE5 Shipping 路径。
func HasGlobalMarkers(dir string) bool {
	if dir == "" || dir == "." {
		return false
	}
	cur := filepath.Clean(dir)
	for range 16 {
		if cur == "" || cur == "." {
			break
		}
		if isGlobalFolderName(filepath.Base(cur)) {
			return true
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return false
}

// MatchesChannelIdentity 判断安装目录与注册表显示名是否属于目标渠道。
func MatchesChannelIdentity(spec config.ChannelSpec, keyAndName, baseDir string) bool {
	lowKey := strings.ToLower(keyAndName)
	isBili := strings.Contains(lowKey, "bili") || hasBilibiliMarkers(baseDir)
	isGlobal := strings.Contains(lowKey, "global") || HasGlobalMarkers(baseDir)
	switch contract.ChannelID(spec.ID) {
	case contract.ChannelBilibiliCN:
		return isBili
	case contract.ChannelGlobal:
		return isGlobal
	case contract.ChannelOfficialCN:
		return !isBili && !isGlobal
	default:
		return true
	}
}

// DetectChannelBySDKFiles 根据目录特征与渠道 SDK 标记 DLL 识别所属渠道。
func DetectChannelBySDKFiles(cfg config.Snapshot, dirs ...string) (contract.ChannelID, bool) {
	for _, dir := range dirs {
		if dir == "" || dir == "." {
			continue
		}
		if hasBilibiliMarkers(dir) {
			return contract.ChannelBilibiliCN, true
		}
		if HasGlobalMarkers(dir) {
			return contract.ChannelGlobal, true
		}
		for _, d := range []string{dir, filepath.Dir(dir)} {
			for _, ch := range cfg.Channels {
				if ch.SDKMarkerDLL != "" && isFile(filepath.Join(d, ch.SDKMarkerDLL)) {
					return contract.ChannelID(ch.ID), true
				}
			}
		}
	}
	return "", false
}

func resolveChannelInstall(spec config.ChannelSpec, explicitPath string) (installDir, launcherPath, clientPath string) {
	var candidates []string
	if explicitPath != "" {
		if isFile(explicitPath) {
			base := filepath.Dir(explicitPath)
			lower := strings.ToLower(filepath.Base(explicitPath))
			if strings.Contains(lower, "launcher") {
				return base, explicitPath, findClientUnderDir(base, spec)
			}
			parent := filepath.Dir(base)
			if lp := findLauncherUnderDir(parent, spec); lp != "" {
				return parent, lp, explicitPath
			}
			return base, findLauncherUnderDir(base, spec), explicitPath
		}
		if isDir(explicitPath) {
			candidates = append(candidates, explicitPath)
		}
	}

	candidates = append(candidates, findInstallDirsInOSRegistry(spec)...)
	for _, drive := range []string{"C:", "D:", "E:", "F:"} {
		for _, rel := range commonChannelDirs(contract.ChannelID(spec.ID)) {
			cand := filepath.Join(drive+`\`, rel)
			if isDir(cand) && MatchesChannelIdentity(spec, "", cand) {
				candidates = append(candidates, cand)
			}
		}
	}

	for _, root := range candidates {
		lp := findLauncherUnderDir(root, spec)
		cp := findClientUnderDir(root, spec)
		if lp != "" || cp != "" {
			return root, lp, cp
		}
	}
	return "", "", ""
}

func commonChannelDirs(ch contract.ChannelID) []string {
	switch ch {
	case contract.ChannelBilibiliCN:
		return []string{
			"SilverPalaceLauncherBilibili",
			`Program Files\SilverPalaceLauncherBilibili`,
			`Games\SilverPalaceLauncherBilibili`,
			"SilverPalaceBili",
			"SilverPalace_Bili",
		}
	case contract.ChannelGlobal:
		return []string{
			"SilverPalaceLauncherGlobal",
			`Program Files\SilverPalaceLauncherGlobal`,
			`Games\SilverPalaceLauncherGlobal`,
		}
	default:
		return []string{
			"SilverPalaceLauncherCN",
			`Program Files\SilverPalaceLauncherCN`,
			`Games\SilverPalaceLauncherCN`,
		}
	}
}

func findLauncherUnderDir(root string, spec config.ChannelSpec) string {
	for _, name := range []string{spec.LauncherExe, "Launcher.exe"} {
		if name == "" {
			continue
		}
		cand := filepath.Join(root, name)
		if isFile(cand) {
			return cand
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		sub := filepath.Join(root, ent.Name())
		subFiles, sErr := os.ReadDir(sub)
		if sErr != nil {
			continue
		}
		for _, sf := range subFiles {
			if sf.IsDir() {
				continue
			}
			low := strings.ToLower(sf.Name())
			if strings.HasPrefix(low, "silverpalacelauncher") && strings.HasSuffix(low, ".exe") {
				return filepath.Join(sub, sf.Name())
			}
		}
	}
	return ""
}

func findClientUnderDir(root string, spec config.ChannelSpec) string {
	if fromConf := readClientFromAppConf(root, spec); fromConf != "" {
		return fromConf
	}
	relPaths := []string{
		filepath.Join("Silver Palace", "SilverPalaceClient.exe"),
		filepath.Join("Game", "Silver Palace BiliBili", "SilverPalaceClient.exe"),
		filepath.Join("Silver Palace BiliBili", "SilverPalaceClient.exe"),
		filepath.Join("Game", "Silver Palace", "SilverPalaceClient.exe"),
		"SilverPalaceClient.exe",
		"SilverPalace.exe",
	}
	if spec.ClientExe != "" {
		relPaths = append([]string{spec.ClientExe}, relPaths...)
	}
	for _, rel := range relPaths {
		cand := filepath.Join(root, rel)
		if isFile(cand) {
			return cand
		}
	}
	return ""
}

func readClientFromAppConf(root string, spec config.ChannelSpec) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		confPath := filepath.Join(root, ent.Name(), "app.conf.dat")
		raw, rErr := os.ReadFile(confPath)
		if rErr != nil {
			continue
		}
		firstLine := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
		var items []map[string]any
		if json.Unmarshal([]byte(firstLine), &items) != nil {
			continue
		}
		for _, item := range items {
			gameDir, ok := item["SilverPalacerPath"].(string)
			if !ok || strings.TrimSpace(gameDir) == "" {
				continue
			}
			for _, exe := range []string{spec.ClientExe, "SilverPalaceClient.exe", "SilverPalace.exe"} {
				if exe == "" {
					continue
				}
				cand := filepath.Join(filepath.FromSlash(gameDir), exe)
				if isFile(cand) {
					return cand
				}
			}
		}
	}
	return ""
}
