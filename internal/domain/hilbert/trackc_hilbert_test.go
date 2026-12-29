package hilbert

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestBindDoorLabelToPortal_MultiDoorAndMiddleGrapple(t *testing.T) {
	// Label on the left door ("战斗" at X=320, Y=260).
	label := DoorCandidate{Label: "战斗", Center: contract.Point{X: 320, Y: 260}, Priority: 90}
	portals := []PortalCluster{
		// Middle grapple hook above the label Y -> must be ignored even if close in X.
		{CenterX: 330, CenterY: 180, Pixels: 999},
		// Right door -> far in X.
		{CenterX: 950, CenterY: 420, Pixels: 500},
		// Matching left doorway directly below the label.
		{CenterX: 345, CenterY: 410, Pixels: 420},
	}

	bound, ok := BindDoorLabelToPortal(label, portals, 1280)
	if !ok {
		t.Fatal("expected matching doorway below label")
	}
	if bound.CenterX != 345 || bound.CenterY != 410 {
		t.Fatalf("expected left doorway (345,410), got (%d,%d)", bound.CenterX, bound.CenterY)
	}
}

func TestPortalTracker_ExpiresAfter1sAnd12MissedFrames(t *testing.T) {
	pt := NewPortalTracker()
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	p := PortalCluster{CenterX: 640, CenterY: 380, Pixels: 300}
	if got, ok := pt.Update(t0, &p); !ok || got.CenterX != 640 {
		t.Fatalf("expected initial portal tracked, got ok=%v p=%+v", ok, got)
	}

	// Within 1s and <= 12 misses: still valid.
	for i := 1; i <= 12; i++ {
		if _, ok := pt.Update(t0.Add(time.Duration(i*50)*time.Millisecond), nil); !ok {
			t.Fatalf("miss %d within 1s should remain valid", i)
		}
	}
	// 13th missed frame expires even though elapsed < 1s.
	if _, ok := pt.Update(t0.Add(650*time.Millisecond), nil); ok {
		t.Fatal("expected tracker to expire after 13th missed frame (>12)")
	}

	// Re-seed and test > 1.0s expiry with only 1 missed frame.
	pt.Update(t0, &p)
	if _, ok := pt.Update(t0.Add(1100*time.Millisecond), nil); ok {
		t.Fatal("expected tracker to expire after >1.0s even with 1 missed frame")
	}
}

func TestIsCardConfirmActive_GrayVsLit(t *testing.T) {
	lay := Layout{
		ClickPoints: map[string][2]int{
			"card_confirm": {1100, 620},
		},
	}
	grayImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	litImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 600; y < 640; y++ {
		for x := 1050; x < 1150; x++ {
			grayImg.SetRGBA(x, y, color.RGBA{R: 70, G: 70, B: 70, A: 255})
			litImg.SetRGBA(x, y, color.RGBA{R: 230, G: 210, B: 170, A: 255})
		}
	}
	if IsCardConfirmActive(grayImg, lay) {
		t.Fatal("expected gray confirm button to be inactive")
	}
	if !IsCardConfirmActive(litImg, lay) {
		t.Fatal("expected lit confirm button to be active")
	}
}

func TestRuntimeTracker_CountsAllRoomTypes(t *testing.T) {
	rt := NewRuntimeTracker()
	rt.Reset(4)
	for _, kind := range []string{"combat", "support", "event", "shop"} {
		rt.RecordRoomCleared(kind)
	}
	reached, cleared, maxRooms := rt.QuotaReached()
	if !reached || cleared != 4 || maxRooms != 4 {
		t.Fatalf("expected quota reached after 4 mixed rooms, got reached=%v cleared=%d max=%d", reached, cleared, maxRooms)
	}
}

func TestDetectCarrySynergyFromMatches(t *testing.T) {
	syns := map[string]CharacterSynergy{
		"gratia": {ID: "gratia", Element: "aqua", CarryPriority: 50},
		"ashley": {ID: "ashley", Element: "ignis", CarryPriority: 98},
	}

	// Slot 1 active (gratia) with higher-priority carry at slot 2 (ashley):
	// returns main DPS slot 2 and active character synergy (matching DetectCarrySynergy semantics).
	matches := [4]vision.AvatarMatch{
		{Hit: true, CharID: "gratia"},
		{Hit: true, CharID: "ashley"},
	}
	slot, syn := DetectCarrySynergyFromMatches(matches, syns)
	if slot != 2 || syn.ID != "gratia" || syn.Element != "aqua" {
		t.Fatalf("DetectCarrySynergyFromMatches(active+carry) = (%d, %+v), want (2, gratia/aqua)", slot, syn)
	}

	// Empty slot 1 falls back to first matched slot with known synergy.
	slot, syn = DetectCarrySynergyFromMatches([4]vision.AvatarMatch{
		{},
		{Hit: true, CharID: "ashley"},
	}, syns)
	if slot != 2 || syn.ID != "ashley" || syn.Element != "ignis" {
		t.Fatalf("DetectCarrySynergyFromMatches(fallback) = (%d, %+v), want (2, ashley/ignis)", slot, syn)
	}

	// Empty matches default cleanly to (1, ignis).
	slot, syn = DetectCarrySynergyFromMatches([4]vision.AvatarMatch{}, syns)
	if slot != 1 || syn.Element != "ignis" {
		t.Fatalf("DetectCarrySynergyFromMatches(empty) = (%d, %+v), want (1, ignis)", slot, syn)
	}
}
