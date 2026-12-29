package launcher_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/launcher"
)

func buildZipBytes(t *testing.T, entries map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestLauncherCheckBootstrapAndTamperVerification(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "interface.json"), []byte(`{"interface_version":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "LICENSE"), []byte("AGPL-3.0-OWN"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "agent", "maasp"), []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}

	ready, missing := launcher.CheckRuntimeReady(root)
	if ready || !slices.Contains(missing, "maafw/MaaFramework") || !slices.Contains(missing, "MXU") {
		t.Fatalf("expected incomplete runtime before bootstrap, got ready=%v missing=%v", ready, missing)
	}

	mxuZip, mxuSHA := buildZipBytes(t, map[string][]byte{
		"MXU.exe": []byte("MZ-MXU"),
		"mxu":     []byte("ELF-MXU"),
		"mxu.pdb": []byte("PDB-SKIP"),
		"LICENSE": []byte("MXU-LICENSE-SKIP"),
	})
	maaZip, maaSHA := buildZipBytes(t, map[string][]byte{
		"bin/libMaaFramework.so": []byte("ELF-MAAFW"),
		"bin/MaaNode.node":       []byte("SHOULD-BE-SKIPPED"),
	})
	bigONNX := bytes.Repeat([]byte("ONNX"), 160*1024) // 640 KB，满足 >= 512 KB 阈值校验
	onnxSum := sha256.Sum256(bigONNX)
	onnxSHA := hex.EncodeToString(onnxSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad/mxu.zip":
			http.Error(w, "mirror busy", http.StatusInternalServerError)
		case "/mxu.zip":
			_, _ = w.Write(mxuZip)
		case "/maa.zip":
			_, _ = w.Write(maaZip)
		case "/det.onnx", "/rec.onnx":
			_, _ = w.Write(bigONNX)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	setupDir := filepath.Join(root, "setup")
	if err := os.MkdirAll(setupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := launcher.BootstrapManifest{
		Version: "0.1.0-dev.test",
		Artifacts: []launcher.ArtifactSpec{
			{Name: "mxu.zip", SHA256: mxuSHA, Dest: "root", URLs: []string{srv.URL + "/bad/mxu.zip", srv.URL + "/mxu.zip"}},
			{Name: "maa.zip", SHA256: maaSHA, Dest: "maafw", URLs: []string{srv.URL + "/maa.zip"}},
			{Name: "det.onnx", SHA256: onnxSHA, Dest: "ocr", URLs: []string{srv.URL + "/det.onnx"}},
			{Name: "rec.onnx", SHA256: onnxSHA, Dest: "ocr", URLs: []string{srv.URL + "/rec.onnx"}},
		},
	}
	rawMF, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(setupDir, "bootstrap_manifest.json"), rawMF, 0o644); err != nil {
		t.Fatal(err)
	}

	var outBuf bytes.Buffer
	ui := launcher.NewBootstrapUI(root, &outBuf, false, false)
	if err := launcher.BootstrapWithUI(root, false, ui); err != nil {
		ui.Close()
		t.Fatalf("BootstrapWithUI failed: %v", err)
	}
	ui.Close()
	outText := outBuf.String()
	for _, want := range []string{"MaaSilverPalace  0.1.0-dev.test", "[S1/6 CHECK]", "[S2/6 PROBE]", "[S3/6 GUI]", "[S4/6 CORE]", "[S5/6 OCR]", "[S6/6 READY]"} {
		if !strings.Contains(outText, want) {
			t.Fatalf("bootstrap output missing %q:\n%s", want, outText)
		}
	}
	logRaw, err := os.ReadFile(filepath.Join(root, "setup", "bootstrap.log"))
	if err != nil || !strings.Contains(string(logRaw), "bootstrap complete") {
		t.Fatalf("expected setup/bootstrap.log to record completion, err=%v", err)
	}
	if launcher.IsFile(filepath.Join(root, "maafw", "MaaNode.node")) {
		t.Fatal("MaaNode 绑定产物应在解压阶段被剔除")
	}
	if launcher.IsFile(filepath.Join(root, "mxu.pdb")) {
		t.Fatal("mxu.pdb 调试符号应在解压阶段被剔除")
	}
	licBody, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil || string(licBody) != "AGPL-3.0-OWN" {
		t.Fatalf("expected project LICENSE preserved, got %q (err=%v)", string(licBody), err)
	}
	readyAfter, missingAfter := launcher.CheckRuntimeReady(root)
	if !readyAfter {
		t.Fatalf("expected runtime ready after bootstrap, still missing: %v", missingAfter)
	}

	// 篡改的 SHA-256 必须快速失败拒绝安装。
	badRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badRoot, "setup"), 0o755); err != nil {
		t.Fatal(err)
	}
	badMF, _ := json.Marshal(launcher.BootstrapManifest{
		Version: "dev-bad",
		Artifacts: []launcher.ArtifactSpec{
			{Name: "mxu.zip", SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Dest: "root", URLs: []string{srv.URL + "/mxu.zip"}},
		},
	})
	if err := os.WriteFile(filepath.Join(badRoot, "setup", "bootstrap_manifest.json"), badMF, 0o644); err != nil {
		t.Fatal(err)
	}
	badUI := launcher.NewBootstrapUI(badRoot, io.Discard, false, false)
	defer badUI.Close()
	if err := launcher.BootstrapWithUI(badRoot, false, badUI); err == nil {
		t.Fatal("expected BootstrapWithUI to reject mismatched SHA-256 checksum")
	}

	urls := launcher.FilterURLs([]string{"https://gh-proxy.org/https://github.com/a.zip", "https://github.com/a.zip"}, true)
	if len(urls) != 1 || urls[0] != "https://github.com/a.zip" {
		t.Fatalf("FilterURLs(noMirror=true) = %v, want direct github URL only", urls)
	}

	macRoot := t.TempDir()
	macBin := filepath.Join(macRoot, "mxu.app", "Contents", "MacOS", "mxu")
	if err := os.MkdirAll(filepath.Dir(macBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(macBin, []byte("MACHO"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := launcher.FindMXUBinaryForOS(macRoot, "darwin"); got != macBin {
		t.Fatalf("FindMXUBinaryForOS(darwin) = %q, want %q", got, macBin)
	}

	if !launcher.HasNonASCIIOrSpace(`D:\白银之城`) || !launcher.HasNonASCIIOrSpace(`C:\Program Files\MAASP`) || launcher.HasNonASCIIOrSpace(`D:\MaaSilverPalace`) {
		t.Fatal("HasNonASCIIOrSpace 判定不符合预期")
	}
	if got := launcher.SourceLabel("https://gh-proxy.org/https://github.com/a.zip", 1); got != "国内加速源 #1" {
		t.Fatalf("SourceLabel = %q", got)
	}
	if !strings.Contains(launcher.HumanizeError(errors.New("HTTP 404 from mirror")), "404") {
		t.Fatal("HumanizeError 应保留 404 说明")
	}

	var fbBuf bytes.Buffer
	fbUI := launcher.NewBootstrapUI(t.TempDir(), &fbBuf, false, false)
	defer fbUI.Close()
	fbDest := filepath.Join(t.TempDir(), "mxu.zip")
	if err := launcher.DownloadWithFallback([]string{srv.URL + "/bad/mxu.zip", srv.URL + "/mxu.zip"}, srv.URL+"/bad/mxu.zip", fbDest, mxuSHA, fbUI, launcher.StageGUI, "下载并安装界面程序"); err != nil {
		t.Fatalf("DownloadWithFallback failed: %v", err)
	}
	if !strings.Contains(fbBuf.String(), "自动切换") {
		t.Fatalf("expected fallback switch notice, got:\n%s", fbBuf.String())
	}
}
