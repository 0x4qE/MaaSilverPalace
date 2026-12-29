package c3

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func (ck *CombatKernel) stepModeAction(sess *platform.Session, img *image.RGBA, vp viewportMapper, kcfg CombatKernelConfig, mode CombatMode, st *combatTickState) bool {
	if mode == CombatModeClassicRotation {
		if ck.scheme != nil {
			role := ck.activeRole(kcfg, st)
			if steps := ck.scheme.ResolveSteps(st.activeCharID, role.Archetype, mode); len(steps) > 0 {
				step := steps[st.schemeStepIdx%len(steps)]
				st.schemeStepIdx = (st.schemeStepIdx + 1) % len(steps)
				if step.Action == "ultimate" && kcfg.IncludeUltimate && ck.tryCastUltimate(sess, img, vp, kcfg, st) {
					return true
				}
				if step.Action == "skill" && kcfg.IncludeSkill && ck.hud.SkillReady(img, vp) {
					_ = ck.callOr(ck.skillFn, func() error { return ck.act.TapSkill(sess) })
					return true
				}
			}
		}
		if kcfg.IncludeUltimate && ck.tryCastUltimate(sess, img, vp, kcfg, st) {
			return true
		}
		if kcfg.IncludeSkill && ck.hud.SkillReady(img, vp) {
			_ = ck.callOr(ck.skillFn, func() error { return ck.act.TapSkill(sess) })
			return true
		}
		if len(kcfg.SquadRoles) > 1 && ck.now().Sub(st.lastBuffSwap) > 6*time.Second {
			st.roleIdx = (st.roleIdx + 1) % len(kcfg.SquadRoles)
			st.lastBuffSwap = ck.now()
			_ = ck.execSwap(sess, kcfg.SquadRoles[st.roleIdx].Slot)
			return true
		}
		return false
	}
	if ck.maybeReturnToMainDPS(sess, img, vp, kcfg, st) {
		return true
	}
	if st.inSurvivalSwap && st.activeSlot != 0 && st.activeSlot != kcfg.MainDPSSlot && kcfg.IncludeSkill && ck.hud.SkillReady(img, vp) {
		ck.stopAttackHold(sess, st)
		_ = ck.callOr(ck.skillFn, func() error { return ck.act.TapSkill(sess) })
		return true
	}
	// 简化模式自带游戏内「自动释放大招 = 开」，此处绝不额外手动按 Q，避免在游戏自动进态后立即误按二段大招。
	if kcfg.AllowBuffSwap && len(kcfg.SquadRoles) > 1 {
		interval := time.Duration(nonZeroOr(kcfg.BuffSwapIntervalS, 30.0) * float64(time.Second))
		if st.lastBuffSwap.IsZero() {
			st.lastBuffSwap = ck.now()
		} else if ck.now().Sub(st.lastBuffSwap) >= interval {
			ck.stopAttackHold(sess, st)
			st.roleIdx = (st.roleIdx + 1) % len(kcfg.SquadRoles)
			st.lastBuffSwap = ck.now()
			_ = ck.execSwap(sess, kcfg.SquadRoles[st.roleIdx].Slot)
			return true
		}
	}
	return false
}

func (ck *CombatKernel) refreshActiveChar(img *image.RGBA, vp viewportMapper, tick int, kcfg CombatKernelConfig, st *combatTickState) {
	slot := 0
	if ck.activeSlotFn != nil {
		slot = ck.activeSlotFn(img)
	} else if tick%10 == 0 {
		slot = ck.hud.ActiveSlot(img, vp)
	}
	if slot >= 1 && slot <= 4 {
		// 要求连续 2 帧一致才更新 activeSlot，防止绝技强光误置零 ultStage。
		if st.activeSlot != 0 && st.activeSlot != slot {
			if st.pendingSlot == slot {
				st.pendingSlotHits++
			} else {
				st.pendingSlot, st.pendingSlotHits = slot, 1
			}
			if st.pendingSlotHits < 2 {
				return
			}
			st.ultStage = 0
		}
		st.pendingSlot, st.pendingSlotHits = 0, 0
		st.activeSlot = slot
		for _, r := range kcfg.SquadRoles {
			if r.Slot == slot && r.CharacterID != "" {
				st.activeCharID = r.CharacterID
				return
			}
		}
	}
	if ck.activeCharFn != nil {
		if detected := ck.activeCharFn(img); detected != "" {
			if st.activeCharID != "" && st.activeCharID != detected {
				st.ultStage = 0
			}
			st.activeCharID = detected
		}
	}
}

func (ck *CombatKernel) activeRole(kcfg CombatKernelConfig, st *combatTickState) SquadSlotRole {
	if st.activeCharID != "" {
		for _, r := range kcfg.SquadRoles {
			if r.CharacterID == st.activeCharID {
				return r
			}
		}
	}
	if st.activeSlot >= 1 && st.activeSlot <= 4 {
		for _, r := range kcfg.SquadRoles {
			if r.Slot == st.activeSlot {
				return r
			}
		}
	}
	if kcfg.MainDPSCharID != "" {
		for _, r := range kcfg.SquadRoles {
			if r.CharacterID == kcfg.MainDPSCharID {
				return r
			}
		}
	}
	for _, r := range kcfg.SquadRoles {
		if r.Slot == kcfg.MainDPSSlot {
			return r
		}
	}
	return SquadSlotRole{}
}

// tryCastUltimate 按角色配置执行大招机制：二段强化态角色须等满 ult_finisher_delay_s 再放终结技。
func (ck *CombatKernel) tryCastUltimate(sess *platform.Session, img *image.RGBA, vp viewportMapper, kcfg CombatKernelConfig, st *combatTickState) bool {
	now := ck.now()
	if now.Before(st.ultSuppressUntil) {
		return false
	}
	role := ck.activeRole(kcfg, st)
	if role.UltMechanic == UltMechanicTwoStageStance {
		stanceDur := time.Duration(nonZeroOr(role.UltStanceDurationS, 12.0) * float64(time.Second))
		finisherDelay := time.Duration(nonZeroOr(role.UltFinisherDelayS, 10.5) * float64(time.Second))
		cooldown := time.Duration(nonZeroOr(role.UltCooldownS, 4.0) * float64(time.Second))
		if st.ultStage == 1 {
			elapsed := now.Sub(st.ultCastAt)
			switch {
			case elapsed > stanceDur+1500*time.Millisecond:
				st.ultStage = 0
			case elapsed < finisherDelay:
				return false
			case ck.hud.UltReady(img, vp):
				st.ultStage = 0
				st.ultSuppressUntil = now.Add(cooldown)
				_ = ck.callOr(ck.ultFn, func() error { return ck.act.TapUlt(sess) })
				return true
			default:
				return false
			}
		}
		if ck.hud.UltReady(img, vp) {
			st.ultStage = 1
			st.ultCastAt = now
			st.ultSuppressUntil = now.Add(finisherDelay)
			_ = ck.callOr(ck.ultFn, func() error { return ck.act.TapUlt(sess) })
			return true
		}
		return false
	}
	if !ck.hud.UltReady(img, vp) {
		return false
	}
	cooldown := time.Duration(nonZeroOr(role.UltCooldownS, 2.5) * float64(time.Second))
	st.ultSuppressUntil = now.Add(cooldown)
	_ = ck.callOr(ck.ultFn, func() error { return ck.act.TapUlt(sess) })
	return true
}

// maybeReturnToMainDPS 在触发切人保命或被动切人后稳态切回主 C（保命保护期内与主 C 已阵亡时禁止切回送死）。
func (ck *CombatKernel) maybeReturnToMainDPS(sess *platform.Session, img *image.RGBA, vp viewportMapper, kcfg CombatKernelConfig, st *combatTickState) bool {
	if kcfg.MainDPSSlot < 1 || kcfg.MainDPSSlot > 4 || kcfg.AllowBuffSwap || st.mainSlotUnavailable || st.downedSlots[kcfg.MainDPSSlot] {
		return false
	}
	now := ck.now()
	returnAfter := time.Duration(nonZeroOr(kcfg.ReturnToMainAfterS, 3.5) * float64(time.Second))
	if !st.lastSurvivalSwap.IsZero() && now.Sub(st.lastSurvivalSwap) < 12*time.Second {
		return false
	}
	if !st.lowHPProtectedUntil.IsZero() && now.Before(st.lowHPProtectedUntil) {
		return false
	}
	if st.activeSlot >= 1 && st.activeSlot <= 4 {
		if st.activeSlot == kcfg.MainDPSSlot {
			st.offMainSince = time.Time{}
			st.mainReturnFails = 0
			st.inSurvivalSwap = false
			return false
		}
		if st.offMainSince.IsZero() {
			st.offMainSince = now
			return false
		}
		if now.Sub(st.offMainSince) >= returnAfter && now.Sub(st.lastMainReturn) >= 2500*time.Millisecond {
			st.lastMainReturn = now
			st.mainReturnFails++
			if st.mainReturnFails >= 2 {
				st.downedSlots[kcfg.MainDPSSlot] = true
				st.mainSlotUnavailable = true
				return false
			}
			_ = ck.execSwapWithTrack(sess, kcfg.MainDPSSlot, st)
			return true
		}
		return false
	}
	if st.activeCharID != "" && kcfg.MainDPSCharID != "" {
		if st.activeCharID == kcfg.MainDPSCharID {
			st.offMainSince = time.Time{}
			return false
		}
		if st.offMainSince.IsZero() {
			st.offMainSince = now
			return false
		}
		if now.Sub(st.offMainSince) >= returnAfter && now.Sub(st.lastMainReturn) >= 2500*time.Millisecond {
			st.lastMainReturn = now
			_ = ck.execSwapWithTrack(sess, kcfg.MainDPSSlot, st)
			return true
		}
		return false
	}
	if st.ultStage == 1 {
		return false
	}
	if hp, ok := ck.hud.ReadHPPercent(img, vp); ok && hp < ck.hud.LowHPThreshold() {
		return false
	}
	if now.Sub(st.lastMainReturn) >= max(returnAfter+2500*time.Millisecond, 6*time.Second) {
		st.lastMainReturn = now
		_ = ck.execSwapWithTrack(sess, kcfg.MainDPSSlot, st)
		return true
	}
	return false
}
