package c3

import (
	"context"
	"image"
	"image/color"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleConsumerArbiter_Merges210msWindowNoDoubleParry(t *testing.T) {
	arb := NewSingleConsumerArbiter(210 * time.Millisecond)
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	batch := []WarningEvent{
		{Source: WarningSourceQTEPrompt, Timestamp: t0},
		{Source: WarningSourceRadarFlash, Timestamp: t0.Add(10 * time.Millisecond)},
		{Source: WarningSourceSilverCueYellow, Timestamp: t0.Add(20 * time.Millisecond)},
	}
	ev, ok := arb.ConsumeBatch(batch)
	if !ok {
		t.Fatal("expected first merged warning to be consumed")
	}
	if ev.Priority != PriorityParry || ev.Action != "parry" {
		t.Fatalf("expected parry (97), got priority=%d action=%q", ev.Priority, ev.Action)
	}

	// Duplicate parry/dodge/qte warnings inside 210ms window MUST be dropped.
	for _, offset := range []time.Duration{40 * time.Millisecond, 120 * time.Millisecond, 200 * time.Millisecond} {
		if _, dupOK := arb.Consume(WarningEvent{
			Source:    WarningSourceSilverCueYellow,
			Timestamp: t0.Add(20*time.Millisecond + offset),
		}); dupOK {
			t.Fatalf("duplicate warning at +%v should have been suppressed inside 210ms window", offset)
		}
	}

	// After 210ms window expires, a new warning is accepted.
	if ev2, ok2 := arb.Consume(WarningEvent{
		Source:    WarningSourceSilverCueRed,
		Timestamp: t0.Add(250 * time.Millisecond),
	}); !ok2 || ev2.Priority != PriorityDodge {
		t.Fatalf("expected dodge (96) after window expiry, got ok=%v priority=%d", ok2, ev2.Priority)
	}

	consumed, dropped := arb.Stats()
	if consumed != 2 || dropped != 3 {
		t.Fatalf("unexpected stats: consumed=%d dropped=%d (want 2, 3)", consumed, dropped)
	}
}

func TestPreemptiveExecutor_Cancels80msHoldUnder15msAndReleasesKeys(t *testing.T) {
	var mu sync.Mutex
	var released []int
	var downCount atomic.Int32

	exec := NewPreemptiveExecutor(func(vk int) error {
		mu.Lock()
		released = append(released, vk)
		mu.Unlock()
		return nil
	})

	const vkAttack = 0x01
	started := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		_, err := exec.ExecStep(context.Background(), PriorityRotation, "normal_attack_hold", func(ctx context.Context) error {
			return exec.HoldKeyContext(ctx, vkAttack, 80*time.Millisecond,
				func(vk int) error {
					downCount.Add(1)
					close(started)
					return nil
				},
				func(vk int) error {
					mu.Lock()
					released = append(released, vk)
					mu.Unlock()
					return nil
				},
			)
		})
		done <- err
	}()

	<-started
	tPreempt := time.Now()
	if !exec.Preempt(PriorityParry) {
		t.Fatal("expected Preempt(PriorityParry) to cancel PriorityRotation step")
	}
	err := <-done
	elapsed := time.Since(tPreempt)

	if err == nil {
		t.Fatal("expected context cancellation error from interrupted 80ms hold")
	}
	if elapsed >= 15*time.Millisecond {
		t.Fatalf("preemption took %v, expected <15ms", elapsed)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(released) == 0 {
		t.Fatal("expected held combat key to be released on preemption")
	}
	if released[0] != vkAttack {
		t.Fatalf("expected vk %#x to be released, got %#v", vkAttack, released)
	}
}

func TestExitGuard_WeeklyBossStateSeparationAnd5sThrottle(t *testing.T) {
	guard := NewExitGuard(DefaultExitGuardConfig())
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	ocrCalls := 0
	noBanner := func(_ *image.RGBA, _ bool) (PauseExitKind, string) {
		ocrCalls++
		return ExitNone, ""
	}

	// Active HUD: runs OCR at t0, then throttles for 5s (no slow 430ms OCR every tick).
	for i := 0; i < 10; i++ {
		dec := guard.Evaluate(t0.Add(time.Duration(i*200)*time.Millisecond), true, false, nil, noBanner)
		if dec.Kind != ExitNone {
			t.Fatalf("tick %d: expected ExitNone, got %s", i, dec.Kind)
		}
	}
	if ocrCalls != 1 {
		t.Fatalf("expected 1 throttled OCR call during 2s active HUD, got %d", ocrCalls)
	}

	// After 5s, active HUD allows one fallback OCR check.
	dec5s := guard.Evaluate(t0.Add(5100*time.Millisecond), true, false, nil, noBanner)
	if !dec5s.RanOCR || ocrCalls != 2 {
		t.Fatalf("expected fallback OCR at 5.1s, ranOCR=%v calls=%d", dec5s.RanOCR, ocrCalls)
	}

	// Brief 2-frame HUD flicker must NEVER press ESC or trigger OCR.
	f1 := guard.Evaluate(t0.Add(5200*time.Millisecond), false, false, nil, noBanner)
	f2 := guard.Evaluate(t0.Add(5240*time.Millisecond), false, false, nil, noBanner)
	if f1.ShouldPressESC || f2.ShouldPressESC || f1.RanOCR || f2.RanOCR {
		t.Fatalf("expected flicker guard without ESC/OCR on 2 missed frames: f1=%+v f2=%+v", f1, f2)
	}

	// 3rd missed frame checks PauseExitNodes: cutscene wait (<= 12s, no banner) pauses lock timer, no ESC.
	f3 := guard.Evaluate(t0.Add(6000*time.Millisecond), false, false, nil, noBanner)
	if f3.Kind != ExitCutsceneWait || !f3.PauseLockTimer || f3.ShouldPressESC {
		t.Fatalf("expected ExitCutsceneWait without ESC, got %+v", f3)
	}

	// Weekly Boss victory banner ("永恒与瞬息 历练完成") stops combat cleanly.
	winCheck := func(_ *image.RGBA, _ bool) (PauseExitKind, string) {
		return ClassifyPauseExitText("永恒与瞬息 历练完成")
	}
	win := guard.Evaluate(t0.Add(7000*time.Millisecond), false, false, nil, winCheck)
	if win.Kind != ExitVictory || win.Node != "Arena_BossCompleteBanner" {
		t.Fatalf("expected Arena_BossCompleteBanner victory, got %+v", win)
	}

	// Real combat timeout while HUD/boss HP still active fails honestly.
	guard.Reset()
	timeout := guard.Evaluate(t0.Add(60*time.Second), true, true, nil, noBanner)
	if timeout.Kind != ExitTimeout {
		t.Fatalf("expected ExitTimeout when deadline reached with active HUD, got %+v", timeout)
	}
}

func TestExitGuard_CutsceneOCRThrottledAt450ms(t *testing.T) {
	cfg := DefaultExitGuardConfig()
	if cfg.CutsceneOCRInterval != 450*time.Millisecond {
		t.Fatalf("DefaultExitGuardConfig().CutsceneOCRInterval = %v, want 450ms", cfg.CutsceneOCRInterval)
	}
	guard := NewExitGuard(cfg)
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	guard.ArmActiveAt(t0)

	ocrCalls := 0
	noBanner := func(_ *image.RGBA, inFightSpace bool) (PauseExitKind, string) {
		if inFightSpace {
			t.Fatal("unexpected inFightSpace=true during cutscene throttle test")
		}
		ocrCalls++
		return ExitNone, ""
	}

	// Frames 1-2: flicker guard (0 OCR calls).
	for i := range 2 {
		dec := guard.Evaluate(t0.Add(time.Duration(i*15)*time.Millisecond), false, false, nil, noBanner)
		if dec.RanOCR || dec.ShouldPressESC || !dec.PauseLockTimer {
			t.Fatalf("flicker frame %d unexpected: %+v", i+1, dec)
		}
	}
	if ocrCalls != 0 {
		t.Fatalf("expected 0 OCR calls during flicker guard, got %d", ocrCalls)
	}

	// Frame 3 (t=30ms): enters cutscene window -> checks OCR immediately once.
	d3 := guard.Evaluate(t0.Add(30*time.Millisecond), false, false, nil, noBanner)
	if d3.Kind != ExitCutsceneWait || !d3.RanOCR || !d3.PauseLockTimer || d3.ShouldPressESC || ocrCalls != 1 {
		t.Fatalf("3rd missed frame should run OCR immediately once: dec=%+v calls=%d", d3, ocrCalls)
	}

	// Next 29 frames at 15ms cadence (t=45ms..465ms, elapsed 15ms..435ms < 450ms): MUST skip OCR!
	for step := 1; step <= 29; step++ {
		dec := guard.Evaluate(t0.Add(time.Duration(30+step*15)*time.Millisecond), false, false, nil, noBanner)
		if dec.Kind != ExitCutsceneWait || dec.RanOCR || !dec.PauseLockTimer || dec.ShouldPressESC {
			t.Fatalf("cutscene step %d (+%dms) should throttle OCR: dec=%+v", step, step*15, dec)
		}
	}
	if ocrCalls != 1 {
		t.Fatalf("expected strictly 1 OCR call across 435ms of 15ms cutscene ticks, got %d", ocrCalls)
	}

	// At t=480ms (elapsed 450ms since lastCutsceneOCR): runs 2nd OCR check.
	dDue := guard.Evaluate(t0.Add(480*time.Millisecond), false, false, nil, noBanner)
	if dDue.Kind != ExitCutsceneWait || !dDue.RanOCR || ocrCalls != 2 {
		t.Fatalf("expected 2nd cutscene OCR at +450ms: dec=%+v calls=%d", dDue, ocrCalls)
	}

	// Returning to active HUD resets cutscene throttle so the next HUD-loss burst checks immediately on frame 3.
	_ = guard.Evaluate(t0.Add(500*time.Millisecond), true, false, nil, noBanner)
	_ = guard.Evaluate(t0.Add(515*time.Millisecond), false, false, nil, noBanner)
	_ = guard.Evaluate(t0.Add(530*time.Millisecond), false, false, nil, noBanner)
	dNext := guard.Evaluate(t0.Add(545*time.Millisecond), false, false, nil, noBanner)
	if !dNext.RanOCR || ocrCalls != 3 {
		t.Fatalf("expected immediate OCR on next cutscene entry after HUD recovery: dec=%+v calls=%d", dNext, ocrCalls)
	}
}

func TestReadHPPercent_WhiteFlashOverexposureReturnsUnknown(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	// Paint the entire frame pure white (>95% bright overexposed flash).
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := 660; y < 680; y++ {
		for x := 500; x < 780; x++ {
			img.SetRGBA(x, y, white)
		}
	}
	sensor := NewCombatHUDSensor(DefaultLayout())
	if hp, ok := sensor.ReadHPPercent(img, nil); ok {
		t.Fatalf("expected white-flash overexposed HP gauge to return Unknown (false), got hp=%.2f", hp)
	}
}

func TestLoadComboSchemeAndSharedProfiles(t *testing.T) {
	dataDir := filepath.Join("..", "..", "data")
	chars, err := LoadCharacterProfiles(dataDir)
	if err != nil || len(chars) == 0 {
		t.Fatalf("LoadCharacterProfiles failed: err=%v len=%d", err, len(chars))
	}
	if ch, ok := FindCharacterProfile(chars, "ashley"); !ok || ch.ID != "ashley" {
		t.Fatalf("expected ashley profile, got ok=%v ch=%+v", ok, ch)
	}

	schemePath := filepath.Join(dataDir, "combat", "schemes", "ashley_cordelia_cynthia_tinsley.json")
	scheme, err := LoadComboScheme(schemePath)
	if err != nil {
		t.Fatalf("LoadComboScheme failed: %v", err)
	}
	if scheme.DefaultMode != CombatModeSimplifiedAssist {
		t.Fatalf("expected simplified_assist default mode, got %q", scheme.DefaultMode)
	}
	for _, id := range []string{"ashley", "cordelia", "cynthia_ii", "tinsley"} {
		if len(scheme.ResolveSteps(id, "", CombatModeSimplifiedAssist)) == 0 {
			t.Fatalf("missing simplified_assist steps for %s", id)
		}
		if len(scheme.ResolveSteps(id, "", CombatModeClassicRotation)) == 0 {
			t.Fatalf("missing classic_rotation steps for %s", id)
		}
	}
	if len(scheme.ResolveSteps("unknown_char", "healer", CombatModeClassicRotation)) == 0 {
		t.Fatal("expected role fallback steps for healer")
	}
}

func TestReadHPPercent_Full100PercentHPBarVsWhiteFlash(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 650; y < 690; y++ {
		for x := 500; x < 780; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 18, G: 20, B: 24, A: 255})
		}
	}
	for y := 668; y < 674; y++ {
		for x := 524; x < 756; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	sensor := NewCombatHUDSensor(DefaultLayout())
	hp, ok := sensor.ReadHPPercent(img, nil)
	if !ok || hp < 0.99 {
		t.Fatalf("expected 100%% full HP bar on dark HUD to return (~1.0, true), got (%.3f, %v)", hp, ok)
	}
}
