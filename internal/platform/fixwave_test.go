package platform

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
)

func TestSilverCueHandleConcurrentCloseRace(t *testing.T) {
	paths := DiscoverPaths("", "")
	if !NativeAvailable(paths) {
		t.Skip("sp_native not available")
	}
	cue, err := NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle: %v", err)
	}
	tap := &ProcessAudioTap{cue: cue}
	frame := image.NewRGBA(image.Rect(0, 0, 320, 180))
	pcm := make([]float32, 240)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = cue.PushPCM(pcm)
					_ = cue.PushRGBA(frame)
					_ = cue.PopEvents()
					_ = tap.TotalSamples()
				}
			}
		}()
	}
	time.Sleep(15 * time.Millisecond)
	cue.Close()
	cue.Close() // idempotent
	close(stop)
	wg.Wait()

	if got := cue.PushPCM(pcm); got != 0 {
		t.Fatalf("PushPCM after Close = %d, want 0", got)
	}
	if got := tap.TotalSamples(); got != 0 {
		t.Fatalf("TotalSamples after Close = %d, want 0", got)
	}
}

func TestNativeSpatialStrideBoundsRejected(t *testing.T) {
	paths := DiscoverPaths("", "")
	if !NativeAvailable(paths) {
		t.Skip("sp_native not available")
	}
	base := &image.RGBA{
		Pix:    make([]byte, 32*32*4),
		Stride: 16, // intentionally invalid (< 32*4)
		Rect:   image.Rect(0, 0, 32, 32),
	}
	frame := &image.RGBA{
		Pix:    make([]byte, 32*32*4),
		Stride: 16, // intentionally invalid (< 32*4)
		Rect:   image.Rect(0, 0, 32, 32),
	}
	if _, ok := LocateMinimapLCN(paths, base, frame, 16, 16, 14, 1.0, 16, 16, 10); ok {
		t.Fatalf("expected LocateMinimapLCN to reject invalid stride")
	}
	if _, _, ok := ExtractBezelCompassPhase(paths, frame, 16, 16, 18); ok {
		t.Fatalf("expected ExtractBezelCompassPhase to reject invalid stride")
	}
}

func TestLocalStateStoreReclaimsStaleLockfiles(t *testing.T) {
	dir := t.TempDir()
	store := NewLocalStateStore(dir)
	if err := os.MkdirAll(filepath.Dir(store.lockPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Case 1: Dead PID lockfile.
	deadPayload, _ := json.Marshal(lockFilePayload{PID: 99999999, TsMs: time.Now().UnixMilli()})
	if err := os.WriteFile(store.lockPath, deadPayload, 0o600); err != nil {
		t.Fatalf("write dead lock: %v", err)
	}
	if _, err := store.Update(func(st *LocalState) error {
		st.UnlockedHints.CoffeeHall = 2
		return nil
	}); err != nil {
		t.Fatalf("Update failed to reclaim dead-PID lock: %v", err)
	}

	// Case 2: Alive PID (self) but timestamp older than 30s.
	oldPayload, _ := json.Marshal(lockFilePayload{PID: os.Getpid(), TsMs: time.Now().Add(-60 * time.Second).UnixMilli()})
	if err := os.WriteFile(store.lockPath, oldPayload, 0o600); err != nil {
		t.Fatalf("write expired lock: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load failed to reclaim expired lock: %v", err)
	}
	if loaded.UnlockedHints.CoffeeHall != 2 {
		t.Fatalf("CoffeeHall = %d, want 2", loaded.UnlockedHints.CoffeeHall)
	}
}

func TestParseActionVKFromNodeJSON(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantVK int
		wantOK bool
	}{
		{"v2_array", `{"action":{"type":"ClickKey","param":{"key":[69]}}}`, 69, true},
		{"v2_int", `{"action":{"type":"ClickKey","param":{"key":81}}}`, 81, true},
		{"v1_int", `{"action":"ClickKey","key":70}`, 70, true},
		{"v1_array", `{"action":"ClickKey","key":[16]}`, 16, true},
		{"missing", `{"action":"DoNothing"}`, 0, false},
		{"invalid_json", `{`, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vk, ok := parseActionVKFromNodeJSON([]byte(tc.raw))
			if vk != tc.wantVK || ok != tc.wantOK {
				t.Fatalf("got (%d, %v), want (%d, %v)", vk, ok, tc.wantVK, tc.wantOK)
			}
		})
	}
}

func TestInputBusInjectableHooks(t *testing.T) {
	t.Setenv("MAASP_DISABLE_OS_INPUT", "0")
	bus := NewInputBus(config.Default().Input, "^UnrealWindow$", "^SilverPalace\\s*$")

	var tappedVK, chordPrimary, chordMod, moveDX, moveDY, wheelDelta int
	bus.foregroundFn = func() bool { return true }
	bus.acquireFGFn = func(_, _ string, _ time.Duration) func() { return func() {} }
	bus.keyTapFn = func(vk int, _ time.Duration) bool { tappedVK = vk; return true }
	bus.keyHoldChordFn = func(p, m int, _ time.Duration) bool { chordPrimary, chordMod = p, m; return true }
	bus.mouseMoveRelFn = func(dx, dy, _ int) bool { moveDX, moveDY = dx, dy; return true }
	bus.parkCursorFn = func(_, _ string) {}
	bus.mouseWheelFn = func(delta int) bool { wheelDelta = delta; return true }

	if err := bus.WithForegroundLease(nil, func() error {
		if err := bus.TapKey(nil, VKE, 10); err != nil {
			return err
		}
		if err := bus.HoldChord(nil, VKW, VKShift, 10*time.Millisecond); err != nil {
			return err
		}
		if err := bus.RotateCameraDelta(nil, 120, -30); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("WithForegroundLease: %v", err)
	}
	if tappedVK != VKE {
		t.Fatalf("tappedVK = %d, want %d", tappedVK, VKE)
	}
	if chordPrimary != VKW || chordMod != VKShift {
		t.Fatalf("chord = (%d,%d), want (%d,%d)", chordPrimary, chordMod, VKW, VKShift)
	}
	if moveDX != 120 || moveDY != -30 {
		t.Fatalf("move = (%d,%d), want (120,-30)", moveDX, moveDY)
	}
	// MouseWheel returns early when sess == nil; verify direct hook invocation path via non-nil zero-ctrl Session.
	emptySess := &Session{}
	if err := bus.MouseWheel(emptySess, -120); err != nil {
		t.Fatalf("MouseWheel: %v", err)
	}
	if wheelDelta != -120 {
		t.Fatalf("wheelDelta = %d, want -120", wheelDelta)
	}
}

func TestInputBus_PrecompilesForegroundRegexes(t *testing.T) {
	valid := NewInputBus(config.Default().Input, "^UnrealWindow$", "^SilverPalace\\s*$")
	if valid.compiledRegexFailed || valid.compiledClassRe == nil || valid.compiledTitleRe == nil {
		t.Fatalf("expected valid regexes to precompile: failed=%v class=%v title=%v",
			valid.compiledRegexFailed, valid.compiledClassRe, valid.compiledTitleRe)
	}

	empty := NewInputBus(config.Default().Input, "", "")
	if empty.compiledRegexFailed || empty.compiledClassRe != nil || empty.compiledTitleRe != nil {
		t.Fatalf("expected empty regexes to remain nil without failure: failed=%v class=%v title=%v",
			empty.compiledRegexFailed, empty.compiledClassRe, empty.compiledTitleRe)
	}

	badClass := NewInputBus(config.Default().Input, "[invalid", "^SilverPalace$")
	if !badClass.compiledRegexFailed || badClass.VerifyForeground() {
		t.Fatalf("expected invalid class regex to fail precompile and return VerifyForeground()=false")
	}

	badTitle := NewInputBus(config.Default().Input, "^UnrealWindow$", "[invalid")
	if !badTitle.compiledRegexFailed || badTitle.VerifyForeground() {
		t.Fatalf("expected invalid title regex to fail precompile and return VerifyForeground()=false")
	}
}
