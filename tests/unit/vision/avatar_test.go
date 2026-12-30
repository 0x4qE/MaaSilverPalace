package vision_test

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// TestAvatarMatcher_LoadsLiveTemplatesAndDiscriminates 校验线上头像模板库加载与多皮肤角色区分度。
func TestAvatarMatcher_LoadsLiveTemplatesAndDiscriminates(t *testing.T) {
	dir := filepath.Clean(filepath.Join("..", "..", "..", "assets", "resource", "base", "image", "avatars"))
	m, err := vision.LoadAvatarMatcher(dir)
	if err != nil {
		t.Fatalf("LoadAvatarMatcher(%s) failed: %v", dir, err)
	}
	if m.Count() < 17 {
		t.Fatalf("expected >=17 live avatar templates, got %d", m.Count())
	}
	cases := [][2]string{
		{"ashley", "default.png"},
		{"ashley", "skin_new_assistant.png"},
		{"ashley", "skin_magical_night.png"},
		{"gratia", "default.png"},
		{"cynthia_ii", "default.png"},
		{"tinsley", "default.png"},
	}
	for _, tc := range cases {
		img, lErr := vision.LoadImageRGBA(filepath.Join(dir, tc[0], tc[1]))
		if lErr != nil {
			t.Fatalf("load %v: %v", tc, lErr)
		}
		got := m.MatchCircle(img, 32, 32, 32)
		if !got.Hit || got.CharID != tc[0] || got.Score < 0.95 {
			t.Fatalf("self-match %s failed: %+v", tc[0], got)
		}
	}
}

// TestAvatarMatcher_IgnoresRedNotificationBadgeOnAvatarRim 校验头像右上角红点通知不破坏角色识别。
func TestAvatarMatcher_IgnoresRedNotificationBadgeOnAvatarRim(t *testing.T) {
	dir := filepath.Clean(filepath.Join("..", "..", "..", "assets", "resource", "base", "image", "avatars"))
	m, err := vision.LoadAvatarMatcher(dir)
	if err != nil {
		t.Fatalf("LoadAvatarMatcher(%s) failed: %v", dir, err)
	}
	img, err := vision.LoadImageRGBA(filepath.Join(dir, "feys", "default.png"))
	if err != nil {
		t.Fatalf("load feys template: %v", err)
	}
	// 复现实机头像右上角通知红点（尺寸/位置按 64px 模板归一化到外圈）。
	for y := 4; y < 19; y++ {
		for x := 47; x < 62; x++ {
			dx, dy := float64(x-54), float64(y-11)
			if dx*dx+dy*dy <= 7.0*7.0 {
				img.SetRGBA(x, y, color.RGBA{R: 237, G: 67, B: 33, A: 255})
			}
		}
	}
	got := m.MatchCircle(img, 32, 32, 32)
	if !got.Hit || got.CharID != "feys" || got.Score < 0.85 {
		t.Fatalf("red-badge avatar match failed: %+v", got)
	}
}

// TestAvatarMatcher_ProcessCacheReusesInstanceAndHandlesConcurrentAccess 校验进程级缓存复用与并发安全。
func TestAvatarMatcher_ProcessCacheReusesInstanceAndHandlesConcurrentAccess(t *testing.T) {
	tmp := t.TempDir()
	charDir := filepath.Join(tmp, "tester")
	if err := os.MkdirAll(charDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(charDir, "default.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetRGBA(x, y, color.RGBA{R: uint8(40 + x*3), G: uint8(60 + y*2), B: 180, A: 255})
		}
	}
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	m1, err := vision.LoadAvatarMatcher(tmp)
	if err != nil {
		t.Fatalf("LoadAvatarMatcher first load failed: %v", err)
	}
	if err := os.Remove(pngPath); err != nil {
		t.Fatal(err)
	}
	uncleaned := tmp + string(filepath.Separator) + "."
	m2, err := vision.LoadAvatarMatcher(uncleaned)
	if err != nil {
		t.Fatalf("LoadAvatarMatcher cached load failed: %v", err)
	}
	if m1 != m2 {
		t.Fatalf("LoadAvatarMatcher cache miss: got different pointers %p vs %p", m1, m2)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, gErr := vision.LoadAvatarMatcher(tmp)
			if gErr != nil || got != m1 {
				t.Errorf("concurrent LoadAvatarMatcher = (%p, %v), want %p", got, gErr, m1)
				return
			}
			res := got.MatchCircle(img, 32, 32, 32)
			if !res.Hit || res.CharID != "tester" {
				t.Errorf("concurrent MatchCircle failed: %+v", res)
			}
		})
	}
	wg.Wait()
}
