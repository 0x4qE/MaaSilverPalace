package platform

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

func TestCloneROIPreventsBufferReuseAliasing(t *testing.T) {
	// Simulate CacheImageInto's reused backing buffer.
	backing := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			backing.SetRGBA(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	roi := image.Rect(10, 20, 40, 50)
	snapROI := CloneROI(backing, roi)
	snapFull := CloneRGBA(backing)

	// Mutate backing buffer as next screencap would do.
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			backing.SetRGBA(x, y, color.RGBA{R: 250, G: 240, B: 230, A: 255})
		}
	}

	if snapROI.Bounds() != image.Rect(0, 0, 30, 30) {
		t.Fatalf("CloneROI bounds = %v, want (0,0)-(30,30)", snapROI.Bounds())
	}
	gotROI := snapROI.RGBAAt(5, 5)
	if gotROI != (color.RGBA{R: 10, G: 20, B: 30, A: 255}) {
		t.Fatalf("CloneROI aliased backing buffer: got %+v", gotROI)
	}
	gotFull := snapFull.RGBAAt(15, 25)
	if gotFull != (color.RGBA{R: 10, G: 20, B: 30, A: 255}) {
		t.Fatalf("CloneRGBA aliased backing buffer: got %+v", gotFull)
	}
}

func TestLocalStateAtomicUpdateAndPartialTeamGuard(t *testing.T) {
	userDir := t.TempDir()
	store := NewLocalStateStore(userDir)
	wantPath := filepath.Join(userDir, "state", "local_state.json")
	if store.Path() != wantPath {
		t.Fatalf("store.Path() = %q, want %q", store.Path(), wantPath)
	}

	// Update calibration and verified settings.
	bTrue := true
	_, err := store.Update(func(st *LocalState) error {
		st.Calibration.YawGainByRes["1280x720"] = 0.055
		st.Calibration.WalkSpeedMps = 1.7
		st.Calibration.SprintSpeedMps = 7.1
		st.VerifiedSettings.NorthLocked = &bTrue
		st.VerifiedSettings.SimplifiedCombat = &bTrue
		return nil
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	// Full 4-slot team accepted.
	if err := store.SetConfirmedTeam([4]string{"Alice", "Bob", "Carol", "Dave"}, 1); err != nil {
		t.Fatalf("SetConfirmedTeam full team failed: %v", err)
	}
	// Partial (<4 non-empty) team rejected without overwriting.
	if err := store.SetConfirmedTeam([4]string{"Eve", "Frank", "", "Grace"}, 0); err == nil {
		t.Fatal("expected partial team update to be rejected")
	}
	// ClearVerifiedSettings removes cached settings immediately.
	if err := store.ClearVerifiedSettings(); err != nil {
		t.Fatalf("ClearVerifiedSettings failed: %v", err)
	}

	// Monotonic RaiseUnlockedHint never lowers higher tiers.
	if err := store.RaiseUnlockedHint("trial", "gold", 4); err != nil {
		t.Fatal(err)
	}
	if err := store.RaiseUnlockedHint("trial", "gold", 2); err != nil {
		t.Fatal(err)
	}
	if err := store.RaiseUnlockedHint("coffee", "", 3); err != nil {
		t.Fatal(err)
	}
	if err := store.RaiseUnlockedHint("coffee", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.RaiseUnlockedHint("scarlet", "", 5); err != nil {
		t.Fatal(err)
	}
	if err := store.RaiseUnlockedHint("scarlet", "", 3); err != nil {
		t.Fatal(err)
	}

	st, err := store.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if st.ConfirmedTeam.Slots != [4]string{"Alice", "Bob", "Carol", "Dave"} || st.ConfirmedTeam.MainDpsSlot != 1 {
		t.Fatalf("ConfirmedTeam corrupted: %+v", st.ConfirmedTeam)
	}
	if st.VerifiedSettings.NorthLocked != nil || st.VerifiedSettings.SimplifiedCombat != nil {
		t.Fatalf("VerifiedSettings not cleared: %+v", st.VerifiedSettings)
	}
	if st.UnlockedHints.TrialTier["gold"] != 4 || st.UnlockedHints.CoffeeHall != 3 || st.UnlockedHints.ScarletDiff != 5 {
		t.Fatalf("UnlockedHints not monotonic: %+v", st.UnlockedHints)
	}
	// No stray lockfile left behind.
	if _, err := os.Stat(filepath.Join(userDir, "state", "local_state.lock")); !os.IsNotExist(err) {
		t.Fatalf("lockfile leaked after Update: %v", err)
	}
}

func TestInputBusReleaseOwnedOnlyReleasesHeldKeys(t *testing.T) {
	t.Setenv("MAASP_DISABLE_OS_INPUT", "0")
	bus := NewInputBus(config.Default().Input, "^UnrealWindow$", "^SilverPalace$")

	var mu sync.Mutex
	var downKeys, upKeys []int
	var upMouse []MouseButton

	bus.foregroundFn = func() bool { return true }
	bus.keyDownFn = func(vk int) bool {
		mu.Lock()
		downKeys = append(downKeys, vk)
		mu.Unlock()
		return true
	}
	bus.keyUpFn = func(vk int) bool {
		mu.Lock()
		upKeys = append(upKeys, vk)
		mu.Unlock()
		return true
	}
	bus.mouseUpFn = func(btn MouseButton) bool {
		mu.Lock()
		upMouse = append(upMouse, btn)
		mu.Unlock()
		return true
	}

	// Only hold W and left mouse button.
	if err := bus.HoldKey(VKW); err != nil {
		t.Fatalf("HoldKey(W) failed: %v", err)
	}
	bus.mu.Lock()
	bus.heldMouse[string(MouseLeft)] = struct{}{}
	bus.mu.Unlock()

	// Releasing an unheld key (VKA) must not send KeyUp.
	if err := bus.ReleaseKey(VKA); err != nil {
		t.Fatalf("ReleaseKey(A) failed: %v", err)
	}

	// ReleaseOwned must release ONLY W and MouseLeft (never unheld A/S/D/Shift/Alt).
	bus.ReleaseOwned()
	bus.ReleaseOwned() // idempotent

	mu.Lock()
	defer mu.Unlock()
	if len(downKeys) != 1 || downKeys[0] != VKW {
		t.Fatalf("downKeys = %v, want [%d]", downKeys, VKW)
	}
	if len(upKeys) != 1 || upKeys[0] != VKW {
		t.Fatalf("upKeys = %v, want strictly [%d]", upKeys, VKW)
	}
	if len(upMouse) != 1 || upMouse[0] != MouseLeft {
		t.Fatalf("upMouse = %v, want strictly [%s]", upMouse, MouseLeft)
	}

	// When foreground focus is lost, HoldKey must abort and release any owned keys without stealing focus.
	bus.foregroundFn = func() bool { return false }
	if err := bus.HoldKey(VKW); err == nil {
		t.Fatal("expected HoldKey to fail when foreground focus is lost")
	}
}

func TestPressKeyContextPreemption(t *testing.T) {
	t.Setenv("MAASP_DISABLE_OS_INPUT", "0")
	bus := NewInputBus(config.Default().Input, "^UnrealWindow$", "^SilverPalace$")

	var mu sync.Mutex
	var downCount, upCount int
	bus.foregroundFn = func() bool { return true }
	bus.keyDownFn = func(vk int) bool {
		mu.Lock()
		downCount++
		mu.Unlock()
		return true
	}
	bus.keyUpFn = func(vk int) bool {
		mu.Lock()
		upCount++
		mu.Unlock()
		return true
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	err := bus.PressKeyContext(ctx, VKW, 2*time.Second)
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PressKeyContext err = %v, want context.Canceled", err)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("PressKeyContext did not preempt promptly: %v", elapsed)
	}

	mu.Lock()
	defer mu.Unlock()
	if downCount != 1 || upCount != 1 {
		t.Fatalf("expected balanced key down/up (1/1), got %d/%d", downCount, upCount)
	}
}

func TestViewportNoBlanketTopRightBan(t *testing.T) {
	vp := NewViewport(config.Default().Viewport)

	// 16:9 1080p scaling still works.
	p := vp.MapPoint(contract.Point{X: 640, Y: 360}, 1920, 1080, contract.AnchorCenter)
	if p.X != 960 || p.Y != 540 {
		t.Fatalf("1080p center = %+v, want (960,540)", p)
	}

	// Top-right clicks (Prologue skip, close, home) must NOT be blocked by a blanket pixel ban.
	for _, pt := range [][2]int{{1180, 35}, {1240, 20}, {1050, 40}, {1120, 36}} {
		if err := vp.AssertClickSafe(pt[0], pt[1], 1280, 720, false); err != nil {
			t.Fatalf("blanket top-right ban unexpectedly blocked (%d,%d): %v", pt[0], pt[1], err)
		}
	}

	// Semantic payment/gacha redline checks remain enforced.
	for _, kw := range []string{"哲人石", "哲石炼取", "礼包中心", "破幕1次", "破幕10次", "¥648", "￥6.00"} {
		if _, hit := DetectSafetyRedlineText(kw, false); !hit {
			t.Fatalf("expected semantic redline keyword %q to be blocked", kw)
		}
	}
	if _, hit := DetectSafetyRedlineText("跳过", false); hit {
		t.Fatal("Prologue skip button text must not trigger payment/gacha redline")
	}
}
