package launcher

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// ArtifactSpec 描述首次启动需要下载并安装的单份运行组件清单项。
type ArtifactSpec struct {
	Name   string   `json:"name"`
	SHA256 string   `json:"sha256,omitempty"`
	URLs   []string `json:"urls"`
	Dest   string   `json:"dest"` // "root" | "maafw" | "ocr"
}

// BootstrapManifest 描述 setup/bootstrap_manifest.json 的清单结构。
type BootstrapManifest struct {
	Version   string         `json:"version"`
	Artifacts []ArtifactSpec `json:"artifacts"`
}

func loadManifest(root string) (BootstrapManifest, string, error) {
	manifestPath := filepath.Join(root, "setup", "bootstrap_manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return BootstrapManifest{}, manifestPath, fmt.Errorf("missing %s", manifestPath)
	}
	var mf BootstrapManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return BootstrapManifest{}, manifestPath, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	return mf, manifestPath, nil
}

func writeReadyStamp(root, version string) error {
	type readyStamp struct {
		Version string `json:"version"`
		Build   string `json:"build"`
		ReadyAt string `json:"ready_at"`
	}
	stamp, err := json.MarshalIndent(readyStamp{
		Version: version,
		Build:   contract.Build,
		ReadyAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "setup", ".runtime_ready"), stamp, 0o644)
}

// FilterURLs 根据是否禁用镜像过滤下载地址列表；无直连源时回退原始列表。
func FilterURLs(urls []string, noMirror bool) []string {
	if !noMirror {
		return urls
	}
	var direct []string
	for _, u := range urls {
		if strings.HasPrefix(u, "https://github.com/") ||
			strings.HasPrefix(u, "https://objects.githubusercontent.com/") ||
			strings.HasPrefix(u, "https://raw.githubusercontent.com/") {
			direct = append(direct, u)
		}
	}
	if len(direct) > 0 {
		return direct
	}
	return urls
}

func orderCandidates(urls []string, fastest string) []string {
	if fastest == "" {
		return urls
	}
	out := make([]string, 0, len(urls))
	out = append(out, fastest)
	for _, u := range urls {
		if u != fastest {
			out = append(out, u)
		}
	}
	return out
}

func verifyFileSHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return errors.New("checksum mismatch")
	}
	return nil
}

func installArtifact(root, archivePath string, art ArtifactSpec) error {
	switch art.Dest {
	case "ocr":
		ocrDir := filepath.Join(root, "resource", "base", "model", "ocr")
		if err := os.MkdirAll(ocrDir, 0o755); err != nil {
			return err
		}
		if strings.HasSuffix(strings.ToLower(art.Name), ".zip") {
			return extractZip(archivePath, ocrDir, "", false)
		}
		return copyFile(archivePath, filepath.Join(ocrDir, filepath.Base(art.Name)))
	case "maafw":
		dst := filepath.Join(root, "maafw")
		return extractZip(archivePath, dst, "bin/", false)
	default:
		return extractZip(archivePath, root, "", true)
	}
}

func extractZip(zipPath, destDir, stripPrefix string, skipRootMeta bool) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if strings.Contains(name, "MaaNode") || strings.HasSuffix(strings.ToLower(name), ".pdb") {
			continue
		}
		if stripPrefix != "" {
			after, ok := strings.CutPrefix(name, stripPrefix)
			if !ok && !strings.HasPrefix(name, "share/MaaAgentBinary") {
				continue
			}
			if ok {
				name = after
			} else {
				name = strings.TrimPrefix(name, "share/")
			}
		}
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if skipRootMeta && (name == "LICENSE" || name == "README.md") {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(name))
		if !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) && target != cleanDest {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		const maxZipEntryBytes = 512 << 20 // 单解压条目上限 512 MiB，防 ZIP 解压炸弹
		n, cErr := io.Copy(out, io.LimitReader(rc, maxZipEntryBytes+1))
		_ = rc.Close()
		_ = out.Close()
		if cErr != nil {
			return cErr
		}
		if n > maxZipEntryBytes {
			return fmt.Errorf("zip 条目 %s 超出单文件解压上限 (%d MiB)", f.Name, maxZipEntryBytes>>20)
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, cErr := io.Copy(out, in)
	closeErr := out.Close()
	if cErr != nil {
		return cErr
	}
	return closeErr
}
