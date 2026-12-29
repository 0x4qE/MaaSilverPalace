package ariadne_test

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// TestSettingsGuardEmbeddedLayoutLoads 校验内嵌设置布局 JSON 可正常加载。
func TestSettingsGuardEmbeddedLayoutLoads(t *testing.T) {
	sg, err := ariadne.NewSettingsGuard()
	if err != nil || sg == nil {
		t.Fatalf("NewSettingsGuard() 失败: %v", err)
	}
}

// TestSettingsGuard_OpenSettingsPollsShortCircuitWithoutBlindWait 校验设置界面轮询短路与超时行为。
func TestSettingsGuard_OpenSettingsPollsShortCircuitWithoutBlindWait(t *testing.T) {
	sg, err := ariadne.NewSettingsGuard()
	if err != nil {
		t.Fatalf("NewSettingsGuard() 失败: %v", err)
	}

	// 用例 1：当前已在设置页签中 -> 立即返回，零按键、零点击、零休眠。
	framesByState := map[string]*image.RGBA{
		"world":    makeSolidRGBA(color.RGBA{R: 150, G: 150, B: 155, A: 255}),
		"esc":      makeSolidRGBA(color.RGBA{R: 180, G: 180, B: 185, A: 255}),
		"settings": makeSolidRGBA(color.RGBA{R: 210, G: 210, B: 215, A: 255}),
	}
	state := "settings"
	var taps, clicks int
	var slept time.Duration
	now := time.Unix(1000, 0)
	sg.SetHooks(ariadne.SettingsGuardHooks{
		Capture:  func() (*image.RGBA, error) { return framesByState[state], nil },
		TapKey:   func(_ int) error { taps++; return nil },
		ClickRef: func(_, _ int, _ contract.AnchorMode, _ bool) error { clicks++; return nil },
		Sleep:    func(d time.Duration) error { slept += d; now = now.Add(d); return nil },
		Now:      func() time.Time { return now },
	})

	engTab := vision.NewEngineWithOCR(nil, contract.LocaleZHCN, func(_ *image.RGBA, r contract.Rect, _ bool) ([]vision.OCRLine, error) {
		if r.X == 50 && r.Y == 15 {
			return []vision.OCRLine{{Text: "战斗", Score: 0.99, Box: r}}, nil
		}
		return nil, nil
	})
	if err := sg.OpenSettings(engTab, nil); err != nil {
		t.Fatalf("OpenSettings(已在设置页) 失败: %v", err)
	}
	if taps != 0 || clicks != 0 || slept != 0 {
		t.Fatalf("已在设置页时应零动作返回，实际 taps=%d clicks=%d slept=%v", taps, clicks, slept)
	}

	// 用例 2：大世界 -> 首次轮询命中 ESC -> 短稳定 -> 点击设置齿轮 -> 首次轮询命中设置页。
	state = "world"
	taps, clicks, slept = 0, 0, 0
	sg.SetHooks(ariadne.SettingsGuardHooks{
		Capture: func() (*image.RGBA, error) { return framesByState[state], nil },
		TapKey: func(vk int) error {
			taps++
			if vk == sg.EscVK() {
				state = "esc"
			}
			return nil
		},
		ClickRef: func(_, _ int, _ contract.AnchorMode, _ bool) error {
			clicks++
			state = "settings"
			return nil
		},
		Sleep: func(d time.Duration) error { slept += d; now = now.Add(d); return nil },
		Now:   func() time.Time { return now },
	})
	engFlow := vision.NewEngineWithOCR(nil, contract.LocaleZHCN, func(_ *image.RGBA, r contract.Rect, _ bool) ([]vision.OCRLine, error) {
		switch state {
		case "esc":
			if r.Y == 280 {
				return []vision.OCRLine{{Text: "城中大事", Score: 0.99, Box: r}}, nil
			}
		case "settings":
			if r.X == 50 && r.Y == 15 {
				return []vision.OCRLine{{Text: "图像", Score: 0.99, Box: r}}, nil
			}
		}
		return nil, nil
	})
	if err := sg.OpenSettings(engFlow, nil); err != nil {
		t.Fatalf("OpenSettings(world->esc->settings) 失败: %v", err)
	}
	if taps != 1 || clicks != 1 || slept > 650*time.Millisecond {
		t.Fatalf("轮询短路耗时超限 (期望 taps=1 clicks=1 slept<=650ms)，实际 taps=%d clicks=%d slept=%v", taps, clicks, slept)
	}

	// 用例 3：ESC 菜单始终未出现 -> 耗尽超时预算后返回错误。
	state = "world"
	sg.SetHooks(ariadne.SettingsGuardHooks{
		Capture:  func() (*image.RGBA, error) { return framesByState[state], nil },
		TapKey:   func(_ int) error { return nil },
		ClickRef: func(_, _ int, _ contract.AnchorMode, _ bool) error { return nil },
		Sleep:    func(d time.Duration) error { slept += d; now = now.Add(d); return nil },
		Now:      func() time.Time { return now },
	})
	engMiss := vision.NewEngineWithOCR(nil, contract.LocaleZHCN, func(_ *image.RGBA, _ contract.Rect, _ bool) ([]vision.OCRLine, error) {
		return nil, nil
	})
	if err := sg.OpenSettings(engMiss, nil); err == nil {
		t.Fatal("ESC 菜单未出现时期望返回超时错误")
	}
}

func makeSolidRGBA(c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}
