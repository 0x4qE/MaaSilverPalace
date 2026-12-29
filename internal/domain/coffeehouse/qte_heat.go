package coffeehouse

import (
	"image"
	"math"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func (a *MatchAction) waitHeatCooldown(sess *platform.Session, lay UILayout) {
	deadline := time.Now().Add(900 * time.Millisecond)
	for time.Now().Before(deadline) && !sess.Stopping() {
		_ = sess.SleepInterruptible(70 * time.Millisecond)
		cur, err := sess.Capture()
		if err != nil {
			return
		}
		if !IsHeatQTEActive(cur, lay) || MeasureHeatFillRatio(cur, lay) <= 0.02 {
			return
		}
	}
}

type heatHoldOutcome int

const (
	heatHoldTimeout heatHoldOutcome = iota
	heatHoldReached
	heatHoldEnded
	heatHoldFallback
)

// trackHeatHoldLoop 共享火候 QTE 追踪骨架（自底向上蓄力前沿 + 实时速度平滑 + 亚帧提前量松手），
// 仅注入按键/鼠标释放与回退判据，确保松手动作始终在诊断日志与冷却等待之前立即执行。
func (a *MatchAction) trackHeatHoldLoop(
	sess *platform.Session,
	lay UILayout,
	mode string,
	deadlineStart time.Time,
	timeout time.Duration,
	goalY *float64,
	hasGoal *bool,
	release func(),
	shouldFallback func(cur *image.RGBA, holdStart time.Time) bool,
) heatHoldOutcome {
	holdStart := time.Now()
	inactiveStreak := 0
	vel := 220.0
	var prevTopY float64
	var prevTime time.Time
	var hasPrev bool

	for time.Since(deadlineStart) < timeout && !sess.Stopping() {
		_ = sess.SleepInterruptible(2 * time.Millisecond)
		capStart := time.Now()
		cur, err := sess.Capture()
		capEnd := time.Now()
		if err != nil {
			break
		}
		capDur := capEnd.Sub(capStart)
		if !*hasGoal {
			*goalY, *hasGoal = DetectHeatMarkY(cur, lay)
		}
		done, subWait, topY, fillRatio := trackHeatRise(cur, lay, capDur, capEnd, *goalY, *hasGoal, &prevTopY, &prevTime, &hasPrev, &vel)
		if IsHeatQTEActive(cur, lay) {
			inactiveStreak = 0
		} else {
			inactiveStreak++
		}
		if done || inactiveStreak >= 2 {
			if done && subWait > 0 {
				_ = sess.SleepInterruptible(subWait)
			}
			release()
			reason := "target_reached"
			out := heatHoldReached
			if !done {
				reason = "qte_ended"
				out = heatHoldEnded
			} else if !*hasGoal {
				reason = "ratio_fallback"
			}
			a.diag.Emit("coffeehouse", "qte_heat_release", map[string]any{
				"mode":        mode,
				"reason":      reason,
				"fill_ratio":  fillRatio,
				"fill_top_y":  topY,
				"goal_y":      *goalY,
				"has_goal":    *hasGoal,
				"vel_px_s":    math.Round(vel),
				"sub_wait_ms": subWait.Milliseconds(),
				"capture_ms":  capDur.Milliseconds(),
				"hold_ms":     time.Since(holdStart).Milliseconds(),
			})
			return out
		}
		if shouldFallback != nil && shouldFallback(cur, holdStart) {
			release()
			return heatHoldFallback
		}
	}
	release()
	return heatHoldTimeout
}

func (a *MatchAction) runHeatQTE(sess *platform.Session, initImg *image.RGBA, lay UILayout) {
	// 若进入时蓄力条已处于高填充结果定格动画（刚松手展示 完美/达标），被动等待动画退去，绝不误触发二次长按。
	if MeasureHeatFillRatio(initImg, lay) >= 0.35 {
		a.waitHeatCooldown(sess, lay)
		return
	}
	goalY, hasGoal := DetectHeatMarkY(initImg, lay)
	timeout := time.Duration(max(lay.Match.QTE.Heat.HoldTimeoutS, 2.5) * float64(time.Second))
	holdPt, okBtn := ButtonPoint(lay.Match.Buttons, "heat_hold_xy")
	if !okBtn {
		holdPt = contract.Point{X: 1116, Y: 560}
	}

	// 优先尝试 Space 蓄力；松手时立即发送 KeyUp 再做日志与冷却等待，杜绝 defer 拖延松手导致冲过头。
	_ = sess.KeyDown(lay.Match.QTE.Heat.KeyVK)
	spaceDown := true
	releaseSpace := func() {
		if spaceDown {
			_ = sess.KeyUp(lay.Match.QTE.Heat.KeyVK)
			spaceDown = false
		}
	}
	defer releaseSpace()

	start := time.Now()
	out := a.trackHeatHoldLoop(sess, lay, "space", start, timeout, &goalY, &hasGoal, releaseSpace, func(cur *image.RGBA, holdStart time.Time) bool {
		return spaceDown && time.Since(holdStart) >= 280*time.Millisecond && MeasureHeatFillRatio(cur, lay) <= 0.02
	})
	switch out {
	case heatHoldReached:
		a.waitHeatCooldown(sess, lay)
	case heatHoldEnded:
		return
	case heatHoldFallback:
		if a.runHeatQTEMouseFallback(sess, lay, holdPt, start, timeout, goalY, hasGoal) {
			a.waitHeatCooldown(sess, lay)
		}
	default:
		a.diag.Emit("coffeehouse", "qte_heat_release", map[string]any{
			"mode":     "space",
			"reason":   "timeout",
			"goal_y":   goalY,
			"has_goal": hasGoal,
			"hold_ms":  time.Since(start).Milliseconds(),
		})
	}
}

func (a *MatchAction) runHeatQTEMouseFallback(
	sess *platform.Session,
	lay UILayout,
	holdPt contract.Point,
	start time.Time,
	timeout time.Duration,
	goalY float64,
	hasGoal bool,
) bool {
	reached := false
	_ = a.bus.WithForegroundLease(sess, func() error {
		if bErr := a.bus.BeginHoldMouseRef(sess, holdPt.X, holdPt.Y, contract.AnchorCenter, platform.MouseLeft); bErr != nil {
			return bErr
		}
		mouseDown := true
		releaseMouse := func() {
			if mouseDown {
				_ = a.bus.EndHoldMouseRef(sess, platform.MouseLeft)
				mouseDown = false
			}
		}
		defer releaseMouse()

		reached = a.trackHeatHoldLoop(sess, lay, "mouse_hold", start, timeout, &goalY, &hasGoal, releaseMouse, nil) == heatHoldReached
		return nil
	})
	return reached
}
