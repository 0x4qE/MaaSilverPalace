package c3

import "math"

// SteerMode classifies MaaEnd find_action.cpp target-tracking behavior.
type SteerMode string

const (
	SteerWalkAndTurn SteerMode = "walk_and_turn" // |offsetBasePx| <= 180 (720p base): hold W while steering smoothly
	SteerTurnInPlace SteerMode = "turn_in_place" // |offsetBasePx| > 180: release W and turn toward target
	SteerSearchSweep SteerMode = "search_sweep"  // target lost: preserve lastSeenSide, never oscillate
	SteerInteract    SteerMode = "interact"      // trigger prompt visible
	SteerUnstick     SteerMode = "unstick"       // exactly one recovery step per stall window
)

// FindNavObservation is a single frame's clean 3D navigation signal.
// Notice that camera yaw change is strictly separated from physical forward motion.
type FindNavObservation struct {
	TargetFound     bool
	InteractVisible bool
	OffsetBasePx    float64 // horizontal target offset in 1280x720 base pixels (negative = left, positive = right)

	// True physical forward-motion signals (NOT screen pixel coordinates!).
	CameraYawChanged  bool    // true if the camera rotated in place since last observation
	HasDistanceDelta  bool    // true if XXm target distance OCR/tracker was valid
	DistanceDeltaM    float64 // prevDistM - curDistM (positive = moved closer)
	HasScaleExpansion bool    // true if bounding-box scale ratio was measured
	ScaleRatio        float64 // curBoxHeight / prevBoxHeight (>1.0 = moved closer)
	HasMinimapDisp    bool    // true if local minimap displacement was measured
	MinimapDisp       float64 // world/minimap displacement units
}

// FindNavDecision is the single-step output of FindNavigator.Step.
type FindNavDecision struct {
	Mode           SteerMode
	HoldW          bool
	TurnSign       int     // -1 left, 0 none, +1 right
	TurnOffsetPx   float64 // signed yaw correction hint (0 during search sweep)
	UnstickAction  string  // "" or one of "lateral_right", "lateral_left", "back_diag_right", "back_diag_left"
	PhysicalMotion bool
	StallStreak    int
	AwaitingReobs  bool
	LastSeenSide   int // -1 left, +1 right
}

// FindNavigator implements MaaEnd-style 3D FIND + TRIGGER target navigation:
//   - Zero fake pixel-as-meter theater: turning the camera in place NEVER resets the stall counter.
//   - Steer-while-walking: when |offsetBasePx| <= 180 (720p base), hold W while adjusting yaw.
//   - Directional search sweep: preserves lastSeenSide when target is lost so behind-camera targets never oscillate.
//   - One stall -> one recovery step: emits at most ONE unstick action per stall window, then waits for re-observation.
type FindNavigator struct {
	steerWalkLimitPx float64
	stallLimit       int
	minDistDeltaM    float64
	minScaleRatio    float64
	minMinimapDisp   float64

	lastSeenSide  int
	stallStreak   int
	recoveryStage int
	awaitingReobs bool
}

func NewFindNavigator(stallLimit int) *FindNavigator {
	if stallLimit <= 0 {
		stallLimit = 3
	}
	return &FindNavigator{
		steerWalkLimitPx: 180.0,
		stallLimit:       stallLimit,
		minDistDeltaM:    0.35,
		minScaleRatio:    1.03,
		minMinimapDisp:   1.5,
		lastSeenSide:     1, // default clockwise/right when no prior sighting
	}
}

func (n *FindNavigator) Reset() {
	n.stallStreak = 0
	n.recoveryStage = 0
	n.awaitingReobs = false
}

func (n *FindNavigator) LastSeenSide() int { return n.lastSeenSide }
func (n *FindNavigator) StallStreak() int  { return n.stallStreak }

// hasPhysicalForwardMotion checks ONLY real physical motion cues (distance delta, scale expansion, minimap disp).
// Camera yaw rotation alone NEVER counts as physical forward motion.
func (n *FindNavigator) hasPhysicalForwardMotion(obs FindNavObservation) bool {
	if obs.HasDistanceDelta && obs.DistanceDeltaM >= n.minDistDeltaM {
		return true
	}
	if obs.HasScaleExpansion && obs.ScaleRatio >= n.minScaleRatio {
		return true
	}
	if obs.HasMinimapDisp && obs.MinimapDisp >= n.minMinimapDisp {
		return true
	}
	return false
}

func (n *FindNavigator) Step(obs FindNavObservation) FindNavDecision {
	if obs.InteractVisible {
		n.Reset()
		return FindNavDecision{
			Mode:         SteerInteract,
			HoldW:        false,
			LastSeenSide: n.lastSeenSide,
		}
	}

	if obs.TargetFound {
		if obs.OffsetBasePx < -12 {
			n.lastSeenSide = -1
		} else if obs.OffsetBasePx > 12 {
			n.lastSeenSide = 1
		}
	}

	physMotion := n.hasPhysicalForwardMotion(obs)
	if physMotion {
		n.stallStreak = 0
		n.recoveryStage = 0
		n.awaitingReobs = false
	} else {
		// If we already emitted an unstick action, consume this step as re-observation only (no double unstick).
		if n.awaitingReobs {
			n.awaitingReobs = false
		}
		// Camera yaw change in place MUST NOT reset forward stall progress.
		// While searching for a lost target, do not accumulate forward-walk stall.
		if obs.TargetFound && math.Abs(obs.OffsetBasePx) <= n.steerWalkLimitPx {
			n.stallStreak++
			if n.stallStreak >= n.stallLimit {
				n.recoveryStage++
				n.stallStreak = 0
				n.awaitingReobs = true
				return FindNavDecision{
					Mode:           SteerUnstick,
					HoldW:          false,
					UnstickAction:  pickUnstickAction(n.recoveryStage),
					PhysicalMotion: false,
					StallStreak:    n.stallStreak,
					AwaitingReobs:  true,
					LastSeenSide:   n.lastSeenSide,
				}
			}
		}
	}

	if !obs.TargetFound {
		return FindNavDecision{
			Mode:           SteerSearchSweep,
			HoldW:          false,
			TurnSign:       n.lastSeenSide,
			PhysicalMotion: physMotion,
			StallStreak:    n.stallStreak,
			LastSeenSide:   n.lastSeenSide,
		}
	}

	absOff := math.Abs(obs.OffsetBasePx)
	turnSign := 0
	if obs.OffsetBasePx < -12 {
		turnSign = -1
	} else if obs.OffsetBasePx > 12 {
		turnSign = 1
	}

	if absOff <= n.steerWalkLimitPx {
		return FindNavDecision{
			Mode:           SteerWalkAndTurn,
			HoldW:          true,
			TurnSign:       turnSign,
			TurnOffsetPx:   obs.OffsetBasePx,
			PhysicalMotion: physMotion,
			StallStreak:    n.stallStreak,
			LastSeenSide:   n.lastSeenSide,
		}
	}

	// Large turn (> 180px at 720p base): release W and rotate toward target.
	return FindNavDecision{
		Mode:           SteerTurnInPlace,
		HoldW:          false,
		TurnSign:       turnSign,
		TurnOffsetPx:   obs.OffsetBasePx,
		PhysicalMotion: physMotion,
		StallStreak:    n.stallStreak,
		LastSeenSide:   n.lastSeenSide,
	}
}

func pickUnstickAction(stage int) string {
	switch (stage - 1) % 4 {
	case 0:
		return "lateral_right"
	case 1:
		return "lateral_left"
	case 2:
		return "back_diag_right"
	default:
		return "back_diag_left"
	}
}
