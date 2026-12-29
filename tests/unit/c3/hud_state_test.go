package c3_test

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func absIntTest(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestHUDStateAndRadar_SyntheticStates(t *testing.T) {
	lay := c3.DefaultLayout()
	vp := platform.NewViewport(config.Default().Viewport)
	hud := c3.NewCombatHUDSensor(lay)
	radar := c3.NewRadarSensor(lay)

	// 1. 大世界画面：明亮纹理小地图 + 小队轮盘 + 无血条 -> HUDOverworld，且雷达不得误报敌人。
	worldImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	paintTestSquadWheel(worldImg)
	cx, cy := lay.Minimap.Center[0], lay.Minimap.Center[1]
	for dy := -55; dy <= 55; dy++ {
		for dx := -55; dx <= 55; dx++ {
			if dx*dx+dy*dy <= 55*55 {
				worldImg.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 122, G: 108, B: 88, A: 255})
			}
		}
	}
	// 在小地图中心绘制指向正北的双翼玩家箭头，使解码器确认为真实小地图。
	for dy := -12; dy <= 6; dy++ {
		for dx := -10; dx <= 10; dx++ {
			fwd := float64(-dy)
			lat := float64(absIntTest(dx))
			if fwd >= -4.5 && fwd <= 10.0 && lat <= (10.5-fwd)*0.48 && !(fwd < -1.0 && lat < (-fwd)*0.85) {
				worldImg.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 250, G: 250, B: 245, A: 255})
			} else if fwd >= -6.5 && fwd <= 12.0 && lat <= (12.5-fwd)*0.56 {
				worldImg.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 35, G: 32, B: 25, A: 255})
			}
		}
	}
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			worldImg.SetRGBA(cx+22+dx, cy-18+dy, color.RGBA{R: 245, G: 195, B: 45, A: 255})
		}
	}
	// 外环暖橙色建筑色块不得触发受击预警。
	for dy := -5; dy <= 5; dy++ {
		for dx := -5; dx <= 5; dx++ {
			worldImg.SetRGBA(cx+60+dx, cy+dy, color.RGBA{R: 245, G: 130, B: 28, A: 255})
		}
	}
	if snap := hud.ObserveHUD(worldImg, vp, false); snap.State != c3.HUDOverworld || snap.HasHP || !snap.HasWorldMinimap {
		t.Fatalf("大世界 ObserveHUD = %+v，期望 State=overworld HasHP=false HasWorldMinimap=true", snap)
	}
	if hud.InCombatHUD(worldImg, vp) {
		t.Fatal("大世界画面必须报告 InCombatHUD=false")
	}
	if rd := radar.ReadMode(worldImg, vp, false); rd.HasEnemy || rd.Cue != c3.RadarCueNone {
		t.Fatalf("大世界彩色小地图应抑制雷达误报，实际: %+v", rd)
	}

	// 2. 深色 2D 菜单/结算画面（即便大招区存在金色按钮）-> HUDUnknown 且 InCombatHUD=false。
	menuImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			menuImg.SetRGBA(x, y, color.RGBA{R: 18, G: 22, B: 30, A: 255})
		}
	}
	for y := 615; y < 655; y++ {
		for x := 1105; x < 1150; x++ {
			menuImg.SetRGBA(x, y, color.RGBA{R: 230, G: 195, B: 110, A: 255})
		}
	}
	if snap := hud.ObserveHUD(menuImg, vp, false); snap.State != c3.HUDUnknown {
		t.Fatalf("深色 2D 菜单 ObserveHUD = %+v，期望 State=unknown", snap)
	}
	if hud.InCombatHUD(menuImg, vp) {
		t.Fatal("含金色按钮的深色 2D 菜单必须报告 InCombatHUD=false")
	}

	// 3. 前期单人教学战斗（无四人轮盘，允许单人 HUD 标志）-> HUDCombat。
	earlyImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 668; y < 674; y++ {
		for x := 524; x < 756; x++ {
			earlyImg.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	if snap := hud.ObserveHUD(earlyImg, vp, true); snap.State != c3.HUDCombat {
		t.Fatalf("单人教学战斗 ObserveHUD = %+v，期望 State=combat", snap)
	}
	if snap := hud.ObserveHUD(earlyImg, vp, false); snap.State != c3.HUDUnknown {
		t.Fatalf("无轮盘也无单人允许标志的孤立白条 = %+v，期望 State=unknown", snap)
	}

	// 4. 1 / 2 / 3 人编队在大世界与战斗态下均需正确识别。
	for _, squadSize := range []int{1, 2, 3} {
		ow := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		paintTestMinimap(ow, cx, cy)
		paintTestSquadSlots(ow, squadSize, squadSize == 1)
		if snap := hud.ObserveHUD(ow, vp, false); snap.State != c3.HUDOverworld || snap.RadialPortraits != squadSize {
			t.Fatalf("%d 人编队大世界 ObserveHUD = %+v，期望 State=overworld Portraits=%d", squadSize, snap, squadSize)
		}
		cb := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		paintTestSquadSlots(cb, squadSize, squadSize == 1)
		for y := 668; y < 674; y++ {
			for x := 524; x < 756; x++ {
				cb.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
			}
		}
		if snap := hud.ObserveHUD(cb, vp, false); snap.State != c3.HUDCombat || !hud.InCombatHUD(cb, vp) {
			t.Fatalf("%d 人编队战斗 ObserveHUD = %+v, InCombatHUD=%v，期望 State=combat true", squadSize, snap, hud.InCombatHUD(cb, vp))
		}
	}
}

func paintTestMinimap(img *image.RGBA, cx, cy int) {
	for dy := -55; dy <= 55; dy++ {
		for dx := -55; dx <= 55; dx++ {
			if dx*dx+dy*dy <= 55*55 {
				img.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 122, G: 108, B: 88, A: 255})
			}
		}
	}
}

func paintTestSquadSlots(img *image.RGBA, n int, withSlot0Halo bool) {
	for dy := -14; dy <= 14; dy++ {
		for dx := -14; dx <= 14; dx++ {
			if dx*dx+dy*dy <= 14*14 {
				img.SetRGBA(138+dx, 595+dy, color.RGBA{R: 20, G: 22, B: 26, A: 255})
			}
		}
	}
	slots := c3.DefaultLayout().CombatHUD.RadialSlots
	for i := 0; i < n && i < len(slots); i++ {
		sl := slots[i]
		for dy := -12; dy <= 12; dy++ {
			for dx := -12; dx <= 12; dx++ {
				if dx*dx+dy*dy <= 12*12 {
					img.SetRGBA(sl[0]+dx, sl[1]+dy, color.RGBA{R: 205, G: 190, B: 175, A: 255})
				}
			}
		}
		if i == 0 && withSlot0Halo {
			for dy := -30; dy <= 30; dy++ {
				for dx := -30; dx <= 30; dx++ {
					if d2 := dx*dx + dy*dy; d2 >= 23*23 && d2 <= 29*29 {
						img.SetRGBA(sl[0]+dx, sl[1]+dy, color.RGBA{R: 235, G: 230, B: 215, A: 255})
					}
				}
			}
		}
	}
}

func TestHUDStateAndRadar_RealCapturesRegression(t *testing.T) {
	capsRoot := filepath.Join("..", "..", "..", "docs", "captures")
	if _, err := os.Stat(capsRoot); err != nil {
		t.Skipf("抓帧目录不存在（%v），跳过实机截图 HUD 回归", err)
	}
	lay := c3.DefaultLayout()
	vp := platform.NewViewport(config.Default().Viewport)
	hud := c3.NewCombatHUDSensor(lay)
	radar := c3.NewRadarSensor(lay)

	mustLoad := func(rel string) *image.RGBA {
		t.Helper()
		p := filepath.Join(capsRoot, rel)
		if _, err := os.Stat(p); err != nil {
			t.Skipf("截图 %s 不存在，跳过", rel)
		}
		img, err := vision.LoadImageRGBA(p)
		if err != nil {
			t.Fatalf("加载 %s 失败: %v", rel, err)
		}
		return img
	}

	overworldFiles := []string{
		filepath.Join("bounty", "00_start_world.png"),
		filepath.Join("bounty", "06_site_arrival.png"),
		filepath.Join("world", "00d_world_after_login.png"),
		filepath.Join("world", "02_main_world.png"),
		filepath.Join("hilbert", "04_hilbert_loaded.png"),
	}
	for _, rel := range overworldFiles {
		img := mustLoad(rel)
		snap := hud.ObserveHUD(img, vp, false)
		if snap.State != c3.HUDOverworld {
			t.Errorf("%s: ObserveHUD = %+v，期望 State=overworld", rel, snap)
		}
		if hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = true，期望 false", rel)
		}
		if rd := radar.ReadMode(img, vp, false); rd.HasEnemy || rd.Cue != c3.RadarCueNone {
			t.Errorf("%s: 大世界小地图雷达出现误报 = %+v", rel, rd)
		}
	}

	combatFiles := []string{
		filepath.Join("bounty", "08b_bounty_combat_active.png"),
		filepath.Join("bounty", "13_big_bounty_engage.png"),
		filepath.Join("combat_live", "02_wolf_stall_diag.png"),
		filepath.Join("combat_live", "04_wolf_live_90s.png"),
		filepath.Join("combat_live", "16_wolf_clean_110s.png"),
		filepath.Join("hilbert", "09b_room1_mid.png"),
	}
	for _, rel := range combatFiles {
		img := mustLoad(rel)
		snap := hud.ObserveHUD(img, vp, false)
		if snap.State != c3.HUDCombat {
			t.Errorf("%s: ObserveHUD = %+v，期望 State=combat", rel, snap)
		}
		if !hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = false，期望 true", rel)
		}
	}

	// 希尔伯特走廊含血条与轮盘，但无战斗雷达与 E 技能按钮 -> HUDInstanceNav（非 HUDCombat）。
	corridor := mustLoad(filepath.Join("hilbert", "13b_room2_entry.png"))
	if snap := hud.ObserveHUD(corridor, vp, false); snap.State != c3.HUDInstanceNav {
		t.Errorf("hilbert/13b_room2_entry.png: ObserveHUD = %+v，期望 State=instance_nav", snap)
	}

	// 2D 菜单、结算页、商店与过场动画 -> HUDUnknown 且 InCombatHUD=false。
	nonGameplayFiles := []string{
		filepath.Join("world", "00_sg_lobby.png"),
		filepath.Join("world", "03_esc_menu_p1.png"),
		filepath.Join("world", "10_pass_rewards.png"),
		filepath.Join("world", "14_shop.png"),
		filepath.Join("combat_live", "12_wolf_victory.png"),
		filepath.Join("hilbert", "10_room1_after.png"),
		filepath.Join("bounty", "13b_dialogue_or_cutscene_9.png"),
		filepath.Join("bounty", "15_board_after_complete.png"),
		filepath.Join("hilbert", "09_room1_combat_start.png"),
	}
	for _, rel := range nonGameplayFiles {
		img := mustLoad(rel)
		snap := hud.ObserveHUD(img, vp, false)
		if snap.State != c3.HUDUnknown {
			t.Errorf("%s: ObserveHUD = %+v，期望 State=unknown", rel, snap)
		}
		if hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = true，期望 false", rel)
		}
	}
}
