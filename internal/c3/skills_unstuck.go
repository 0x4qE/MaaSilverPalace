package c3

import (
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// UnstuckAction 表示脱困状态机单次观测后的执行结果。
type UnstuckAction int

const (
	UnstuckNone UnstuckAction = iota
	UnstuckRecovered
	UnstuckEscalateTeleport
)

// UnstuckSkill 在路标或光流连续停滞时执行八阶段渐进式脱困动作序列。
type UnstuckSkill struct {
	act     *Actuators
	cfg     config.C3LocomotionConfig
	lastPt  contract.Point
	hasLast bool
	streak  int
	phase   int
}

// NewUnstuckSkill 创建渐进式脱困控制器。
func NewUnstuckSkill(act *Actuators, cfg config.C3LocomotionConfig) *UnstuckSkill {
	return &UnstuckSkill{act: act, cfg: cfg}
}

// Reset 重置停滞计数与脱困阶段。
func (u *UnstuckSkill) Reset() { u.hasLast, u.streak, u.phase = false, 0, 0 }

// ObserveAndRecoverMode 观测目标路标位移并在停滞超阈值时触发脱困动作。
func (u *UnstuckSkill) ObserveAndRecoverMode(sess *platform.Session, markerPt contract.Point, noVault bool) (UnstuckAction, error) {
	if u.hasLast {
		if math.Hypot(float64(markerPt.X-u.lastPt.X), float64(markerPt.Y-u.lastPt.Y)) < float64(u.cfg.StuckPixelEps) {
			u.streak++
		} else {
			u.streak, u.phase = 0, 0
		}
	}
	u.lastPt, u.hasLast = markerPt, true
	if u.streak < max(u.cfg.StuckStreakLimit, 1) {
		return UnstuckNone, nil
	}
	u.streak = 0
	return u.TriggerRecovery(sess, noVault)
}

// TriggerRecovery 按当前脱困阶段执行横移、后退斜切、翻越或上报传送升级。
func (u *UnstuckSkill) TriggerRecovery(sess *platform.Session, noVault bool) (UnstuckAction, error) {
	u.phase++
	backMs, strafeMs := u.act.Layout().Timing.UnstuckBackMs, u.cfg.StrafeHoldMs
	gentle := min(max(strafeMs/2, 240), 360)
	if noVault {
		switch u.phase {
		case 1:
			return UnstuckRecovered, u.act.StepMove(sess, MoveRight, gentle)
		case 2:
			return UnstuckRecovered, u.act.StepMove(sess, MoveLeft, gentle)
		case 3:
			_ = u.act.StepMove(sess, MoveBackward, min(backMs, 300))
			return UnstuckRecovered, u.act.StepChord(sess, []MoveDir{MoveForward, MoveRight}, gentle)
		case 4:
			_ = u.act.StepMove(sess, MoveBackward, min(backMs, 360))
			return UnstuckRecovered, u.act.StepChord(sess, []MoveDir{MoveForward, MoveLeft}, gentle)
		case 5:
			_ = u.act.StepMove(sess, MoveBackward, max(backMs, 520))
			return UnstuckRecovered, u.act.StepMove(sess, MoveRight, strafeMs)
		default:
			return UnstuckEscalateTeleport, nil
		}
	}
	switch u.phase {
	case 1:
		return UnstuckRecovered, u.act.StepMove(sess, MoveRight, gentle)
	case 2:
		return UnstuckRecovered, u.act.StepMove(sess, MoveLeft, gentle)
	case 3:
		_ = u.act.StepMove(sess, MoveBackward, backMs)
		return UnstuckRecovered, u.act.StepChord(sess, []MoveDir{MoveForward, MoveRight}, strafeMs)
	case 4:
		_ = u.act.StepMove(sess, MoveBackward, backMs)
		return UnstuckRecovered, u.act.StepChord(sess, []MoveDir{MoveForward, MoveLeft}, strafeMs)
	case 5:
		_ = u.act.StepMove(sess, MoveRight, gentle)
		return UnstuckRecovered, u.act.Vault(sess)
	case 6:
		_ = u.act.StepMove(sess, MoveLeft, gentle)
		return UnstuckRecovered, u.act.Vault(sess)
	case 7:
		_ = u.act.StepMove(sess, MoveBackward, max(backMs*2, 700))
		_ = u.act.StepMove(sess, MoveRight, strafeMs)
		return UnstuckRecovered, u.act.Vault(sess)
	default:
		return UnstuckEscalateTeleport, nil
	}
}
