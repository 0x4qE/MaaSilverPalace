package c3

import "testing"

func TestFindNavigator_CameraYawOnlyDoesNotResetStall(t *testing.T) {
	nav := NewFindNavigator(3)

	// 1st observation: camera yaw rotated in place, NO physical forward motion.
	d1 := nav.Step(FindNavObservation{
		TargetFound:      true,
		OffsetBasePx:     40,
		CameraYawChanged: true,
	})
	if d1.Mode != SteerWalkAndTurn || !d1.HoldW || d1.PhysicalMotion || d1.StallStreak != 1 {
		t.Fatalf("step 1 unexpected: %+v", d1)
	}

	// 2nd observation: camera yaw rotated again, STILL no physical forward motion.
	d2 := nav.Step(FindNavObservation{
		TargetFound:      true,
		OffsetBasePx:     -35,
		CameraYawChanged: true,
	})
	if d2.StallStreak != 2 || d2.PhysicalMotion {
		t.Fatalf("camera yaw change must NOT reset stall counter: %+v", d2)
	}

	// 3rd observation: hits stall limit -> triggers EXACTLY ONE recovery step.
	d3 := nav.Step(FindNavObservation{
		TargetFound:      true,
		OffsetBasePx:     20,
		CameraYawChanged: true,
	})
	if d3.Mode != SteerUnstick || d3.HoldW || d3.UnstickAction != "lateral_right" || !d3.AwaitingReobs {
		t.Fatalf("expected single unstick recovery on stall, got %+v", d3)
	}

	// Next observation re-observes instead of immediately spamming a second unstick action.
	d4 := nav.Step(FindNavObservation{
		TargetFound:  true,
		OffsetBasePx: 15,
	})
	if d4.Mode == SteerUnstick {
		t.Fatalf("must re-observe before issuing another unstick action, got %+v", d4)
	}

	// Real physical motion (distance delta) DOES reset stall counter.
	d5 := nav.Step(FindNavObservation{
		TargetFound:      true,
		OffsetBasePx:     10,
		HasDistanceDelta: true,
		DistanceDeltaM:   1.2,
	})
	if !d5.PhysicalMotion || d5.StallStreak != 0 {
		t.Fatalf("expected real distance delta to reset stall counter, got %+v", d5)
	}
}

func TestFindNavigator_SteerWhileWalkingAndSearchSweepMemory(t *testing.T) {
	nav := NewFindNavigator(4)

	// Offset <= 180px: keep W held while steering smoothly.
	inBand := nav.Step(FindNavObservation{
		TargetFound:  true,
		OffsetBasePx: -160,
	})
	if inBand.Mode != SteerWalkAndTurn || !inBand.HoldW || inBand.TurnSign != -1 {
		t.Fatalf("expected walk_and_turn with HoldW=true and left turn, got %+v", inBand)
	}

	// Large offset > 180px: release W and turn in place.
	bigTurn := nav.Step(FindNavObservation{
		TargetFound:  true,
		OffsetBasePx: -260,
	})
	if bigTurn.Mode != SteerTurnInPlace || bigTurn.HoldW || bigTurn.TurnSign != -1 {
		t.Fatalf("expected turn_in_place with HoldW=false, got %+v", bigTurn)
	}

	// Target lost: preserve lastSeenSide (-1 left) across multiple frames without oscillating!
	for i := 0; i < 4; i++ {
		sweep := nav.Step(FindNavObservation{TargetFound: false})
		if sweep.Mode != SteerSearchSweep || sweep.HoldW || sweep.TurnSign != -1 {
			t.Fatalf("sweep %d must keep turning left (-1), got %+v", i, sweep)
		}
	}
}
