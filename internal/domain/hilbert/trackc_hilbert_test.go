package hilbert

import (
	"image"
	"image/color"
	"testing"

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

func TestRuntimeTracker_NoDoubleCountAndNonCombatRooms(t *testing.T) {
	// 1. Combat room + post-combat catalyst pick in same room must count as 1, not 2.
	rt := NewRuntimeTracker()
	rt.Reset(2)
	rt.SyncRoomNumber(1)
	rt.MarkRoomActivity("combat")
	cleared, _, counted := rt.RecordCurrentRoomClearedOnce("combat")
	if !counted || cleared != 1 {
		t.Fatalf("combat clear = (%d, %v), want (1, true)", cleared, counted)
	}
	cleared, _, counted = rt.RecordCurrentRoomClearedOnce("catalyst")
	if counted || cleared != 1 {
		t.Fatalf("post-combat card pick must not double-count room 1: (%d, %v)", cleared, counted)
	}
	if reached, _, _ := rt.QuotaReached(); reached {
		t.Fatal("1/2 rooms must not reach quota yet")
	}

	// 2. Next room (Shop) resets curRoomCleared and reaches quota 2/2.
	rt.SyncRoomNumber(2)
	cleared, _, counted = rt.RecordCurrentRoomClearedOnce("shop")
	if !counted || cleared != 2 {
		t.Fatalf("shop room 2 clear = (%d, %v), want (2, true)", cleared, counted)
	}
	if reached, _, _ := rt.QuotaReached(); !reached {
		t.Fatal("expected quota reached at 2/2 after combat + shop")
	}

	// 3. Single-room event room (MaxRooms=1) commits on transition to door selection.
	rtEvent := NewRuntimeTracker()
	rtEvent.Reset(1)
	rtEvent.SyncRoomNumber(1)
	rtEvent.MarkRoomActivity("event")
	if !rtEvent.HasPendingQuotaCompletion() {
		t.Fatal("expected HasPendingQuotaCompletion=true for active event room when MaxRooms=1")
	}
	if committed, c, _ := rtEvent.CommitPendingRoomOnTransition(); !committed || c != 1 {
		t.Fatalf("CommitPendingRoomOnTransition = (%v, %d), want (true, 1)", committed, c)
	}
	if reached, _, _ := rtEvent.QuotaReached(); !reached {
		t.Fatal("expected single event room to reach MaxRooms=1")
	}

	// 4. Resuming already at room_transition (without MarkRoomActivity) must not prematurely count Room 3.
	rtResume := NewRuntimeTracker()
	rtResume.Reset(1)
	rtResume.SyncRoomNumber(3)
	if committed, c, _ := rtResume.CommitPendingRoomOnTransition(); committed || c != 0 {
		t.Fatalf("resumed transition room must not count before entering next room: (%v, %d)", committed, c)
	}
	rtResume.SyncRoomNumber(4)
	if reached, c, _ := rtResume.QuotaReached(); reached || c != 0 {
		t.Fatalf("entering room 4 from resumed room 3 transition must still have 0 cleared: (%v, %d)", reached, c)
	}
}
