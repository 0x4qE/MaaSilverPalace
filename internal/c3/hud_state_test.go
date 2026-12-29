package c3

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestHUDStateAndRadar_SyntheticStates(t *testing.T) {
	lay := DefaultLayout()
	vp := platform.NewViewport(config.Default().Viewport)
	hud := NewCombatHUDSensor(lay)
	radar := NewRadarSensor(lay)

	// 1. Overworld frame: bright textured minimap + squad wheel + no HP bar -> HUDOverworld, radar must NOT report enemies.
	worldImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	paintTestSquadWheel(worldImg)
	cx, cy := lay.Minimap.Center[0], lay.Minimap.Center[1]
	for dy := -55; dy <= 55; dy++ {
		for dx := -55; dx <= 55; dx++ {
			if dx*dx+dy*dy <= 55*55 {
				// Warm beige/tan street map (V≈120) with a bright golden quest diamond inside.
				worldImg.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 122, G: 108, B: 88, A: 255})
			}
		}
	}
	// Paint bright north-pointing twin-wing player dart at minimap center so minimapDecoder recognizes a real minimap.
	for dy := -12; dy <= 6; dy++ {
		for dx := -10; dx <= 10; dx++ {
			fwd := float64(-dy)
			lat := float64(absInt(dx))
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
	// Warm orange building on minimap outer rim (previously triggered RadarCueParryAlert).
	for dy := -5; dy <= 5; dy++ {
		for dx := -5; dx <= 5; dx++ {
			worldImg.SetRGBA(cx+60+dx, cy+dy, color.RGBA{R: 245, G: 130, B: 28, A: 255})
		}
	}
	if snap := hud.ObserveHUD(worldImg, vp, false); snap.State != HUDOverworld || snap.HasHP || !snap.HasWorldMinimap {
		t.Fatalf("overworld ObserveHUD = %+v, want State=overworld HasHP=false HasWorldMinimap=true", snap)
	}
	if hud.InCombatHUD(worldImg, vp) {
		t.Fatal("overworld frame must report InCombatHUD=false")
	}
	if rd := radar.ReadMode(worldImg, vp, false); rd.HasEnemy || rd.Cue != RadarCueNone {
		t.Fatalf("overworld colored minimap must suppress radar false positives, got %+v", rd)
	}

	// 2. Dark 2D menu/victory screen with gold button in Ult ROI and white stripe at bottom -> HUDUnknown, InCombatHUD=false.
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
	if snap := hud.ObserveHUD(menuImg, vp, false); snap.State != HUDUnknown {
		t.Fatalf("dark 2D menu ObserveHUD = %+v, want State=unknown", snap)
	}
	if hud.InCombatHUD(menuImg, vp) {
		t.Fatal("dark 2D menu with gold button in Ult ROI must report InCombatHUD=false")
	}

	// 3. Early-game single-character combat (no 4-slot wheel yet, HP bar + early skill badge) -> HUDCombat.
	earlyImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 668; y < 674; y++ {
		for x := 524; x < 756; x++ {
			earlyImg.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	if snap := hud.ObserveHUD(earlyImg, vp, true); snap.State != HUDCombat {
		t.Fatalf("early-game combat ObserveHUD = %+v, want State=combat", snap)
	}
	if snap := hud.ObserveHUD(earlyImg, vp, false); snap.State != HUDUnknown {
		t.Fatalf("single white stripe without squad wheel or skill badge = %+v, want State=unknown", snap)
	}

	// 4. 1 / 2 / 3-character squads (both overworld and combat) must all be recognized cleanly,
	// while a 2D menu with an incidental bright badge at slot 3 (like card select) must still be rejected.
	for _, squadSize := range []int{1, 2, 3} {
		// Overworld with N characters
		ow := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		paintTestMinimap(ow, cx, cy)
		paintTestSquadSlots(ow, squadSize, squadSize == 1)
		if snap := hud.ObserveHUD(ow, vp, false); snap.State != HUDOverworld || snap.RadialPortraits != squadSize {
			t.Fatalf("%d-char overworld ObserveHUD = %+v, want State=overworld Portraits=%d", squadSize, snap, squadSize)
		}
		// Combat with N characters (dark combat radar + HP bar)
		cb := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		paintTestSquadSlots(cb, squadSize, squadSize == 1)
		for y := 668; y < 674; y++ {
			for x := 524; x < 756; x++ {
				cb.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
			}
		}
		if snap := hud.ObserveHUD(cb, vp, false); snap.State != HUDCombat || !hud.InCombatHUD(cb, vp) {
			t.Fatalf("%d-char combat ObserveHUD = %+v, InCombatHUD=%v, want State=combat true", squadSize, snap, hud.InCombatHUD(cb, vp))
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
	slots := DefaultLayout().CombatHUD.RadialSlots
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
	capsRoot := filepath.Join("..", "..", "docs", "captures")
	if _, err := os.Stat(capsRoot); err != nil {
		t.Skipf("captures directory absent (%v), skipping real-capture HUD regression", err)
	}
	lay := DefaultLayout()
	vp := platform.NewViewport(config.Default().Viewport)
	hud := NewCombatHUDSensor(lay)
	radar := NewRadarSensor(lay)

	mustLoad := func(rel string) *image.RGBA {
		t.Helper()
		p := filepath.Join(capsRoot, rel)
		if _, err := os.Stat(p); err != nil {
			t.Skipf("capture %s absent, skipping", rel)
		}
		img, err := vision.LoadImageRGBA(p)
		if err != nil {
			t.Fatalf("load %s: %v", rel, err)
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
		if snap.State != HUDOverworld {
			t.Errorf("%s: ObserveHUD = %+v, want State=overworld", rel, snap)
		}
		if hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = true, want false", rel)
		}
		if rd := radar.ReadMode(img, vp, false); rd.HasEnemy || rd.Cue != RadarCueNone {
			t.Errorf("%s: RadarSensor.ReadMode on overworld map = %+v, want no false enemy/cue", rel, rd)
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
		if snap.State != HUDCombat {
			t.Errorf("%s: ObserveHUD = %+v, want State=combat", rel, snap)
		}
		if !hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = false, want true", rel)
		}
	}

	// Hilbert non-combat corridor has HP bar + squad wheel, no combat radar and no E skill -> HUDInstanceNav (NOT HUDCombat).
	corridor := mustLoad(filepath.Join("hilbert", "13b_room2_entry.png"))
	if snap := hud.ObserveHUD(corridor, vp, false); snap.State != HUDInstanceNav {
		t.Errorf("hilbert/13b_room2_entry.png: ObserveHUD = %+v, want State=instance_nav", snap)
	}

	// 2D menus, victory screens, shops, cutscenes -> HUDUnknown & InCombatHUD=false.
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
		if snap.State != HUDUnknown {
			t.Errorf("%s: ObserveHUD = %+v, want State=unknown", rel, snap)
		}
		if hud.InCombatHUD(img, vp) {
			t.Errorf("%s: InCombatHUD = true, want false", rel)
		}
	}
}
