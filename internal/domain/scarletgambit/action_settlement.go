package scarletgambit

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func (a *NavigationAction) tryClaimRewardWithRefill(sess *platform.Session, eng *vision.Engine, cat *Catalog, scfg SessionConfig, clickBtn func(string, bool)) bool {
	clickBtn("reward_claim", false)
	_ = sess.SleepInterruptible(750 * time.Millisecond)
	postImg, pErr := sess.Capture()
	if pErr != nil || !IsRefillModalVisible(eng, postImg, cat) {
		return true
	}
	if !a.handleRefillModal(sess, eng, cat, scfg, clickBtn) {
		return false
	}
	clickBtn("reward_claim", false)
	_ = sess.SleepInterruptible(750 * time.Millisecond)
	if againImg, aErr := sess.Capture(); aErr == nil && IsRefillModalVisible(eng, againImg, cat) {
		a.tracker.MarkRefillBlocked()
		clickBtn("refill_cancel", false)
		_ = sess.SleepInterruptible(450 * time.Millisecond)
		return false
	}
	return true
}

func (a *NavigationAction) handleRewardClaim(sess *platform.Session, eng *vision.Engine, cat *Catalog, scfg SessionConfig, clickBtn func(string, bool)) {
	hasClaim := false
	if img, cErr := sess.Capture(); cErr == nil {
		barTxt, _ := eng.OCRText(img, contract.RectFromArray(cat.UI.ROIs["state_bottom_bar"]), contract.AnchorCenter, false)
		_, hasClaim = eng.HasTerm(barTxt, "scarletgambit.claim_rewards")
	}
	wantClaim := scfg.ClaimRewards && hasClaim && !a.tracker.IsRefillBlocked()
	a.tracker.ResetDefeatRetries()
	nowDone := a.tracker.IncrementRunOnce()

	// 连续推图模式胜利后推进难度/角色游标，并统一退出本局回到关卡选择页/大厅切换下一关。
	if scfg.ProgressionMode != ProgressionSingle {
		if wantClaim && a.tryClaimRewardWithRefill(sess, eng, cat, scfg, clickBtn) {
			hasMore := a.tracker.OnProgressionVictory()
			a.diag.Emit("scarletgambit", "progression_victory", map[string]any{
				"claimed":         true,
				"next_difficulty": a.tracker.CurrentTargetDifficulty(),
				"next_character":  a.tracker.CurrentTargetCharacter(),
				"has_more":        hasMore,
			})
			return
		}
		if wantClaim {
			a.tracker.MarkRefillBlocked()
			a.tracker.StopProgression()
		}
		hasMore := false
		if !scfg.ClaimRewards || !a.tracker.IsRefillBlocked() {
			hasMore = a.tracker.OnProgressionVictory()
		}
		a.diag.Emit("scarletgambit", "progression_victory", map[string]any{
			"claimed":         false,
			"refill_blocked":  a.tracker.IsRefillBlocked(),
			"next_difficulty": a.tracker.CurrentTargetDifficulty(),
			"next_character":  a.tracker.CurrentTargetCharacter(),
			"has_more":        hasMore,
		})
		if hasClaim {
			clickBtn("reward_skip_and_exit", false)
		} else {
			clickBtn("defeat_exit", false)
		}
		_ = sess.SleepInterruptible(600 * time.Millisecond)
		return
	}

	switch {
	case wantClaim:
		if !a.tryClaimRewardWithRefill(sess, eng, cat, scfg, clickBtn) {
			a.tracker.MarkRefillBlocked()
			clickBtn("reward_skip_and_exit", false)
			_ = sess.SleepInterruptible(600 * time.Millisecond)
		}
	case scfg.ClaimRewards && a.tracker.IsRefillBlocked():
		if hasClaim {
			clickBtn("reward_skip_and_exit", false)
		} else {
			clickBtn("defeat_exit", false)
		}
		_ = sess.SleepInterruptible(600 * time.Millisecond)
	case !hasClaim && nowDone < scfg.Runs:
		a.tracker.ResetRun(cat)
		clickBtn("defeat_try_again", false)
		_ = sess.SleepInterruptible(600 * time.Millisecond)
	case !hasClaim:
		clickBtn("defeat_exit", false)
		_ = sess.SleepInterruptible(600 * time.Millisecond)
	case nowDone < scfg.Runs:
		a.tracker.ResetRun(cat)
		clickBtn("reward_try_again", false)
		_ = sess.SleepInterruptible(600 * time.Millisecond)
	default:
		clickBtn("reward_skip_and_exit", false)
		_ = sess.SleepInterruptible(600 * time.Millisecond)
	}
}

// IsLevelSelectTopLeft 快速判定左上角是否已处于「关卡选择」界面，防止大厅选人动作误操作关卡选择页。
func IsLevelSelectTopLeft(eng *vision.Engine, img *image.RGBA, cat *Catalog) bool {
	if eng == nil || img == nil || cat == nil {
		return false
	}
	roi, ok := cat.UI.ROIs["state_top_left"]
	if !ok {
		return false
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorLeft, false)
	if err != nil {
		return false
	}
	_, hit := eng.HasTerm(txt, "scarletgambit.level_select_title")
	return hit
}

func (a *NavigationAction) selectLobbyCharacter(sess *platform.Session, eng *vision.Engine, cat *Catalog, target string) (found bool, stillInLobby bool) {
	spec, hasSpec := cat.Characters[target]
	var kws []string
	kws = append(kws, target)
	if hasSpec {
		for _, v := range spec.Names {
			kws = append(kws, v)
		}
		kws = append(kws, spec.Aliases...)
	}
	roi := contract.RectFromArray(cat.UI.ROIs["lobby_deck_info"])
	nextXY, hasNext := cat.UI.Buttons["lobby_next_deck"]
	for range 6 {
		img, err := sess.Capture()
		if err != nil {
			return false, true
		}
		if IsLevelSelectTopLeft(eng, img, cat) {
			return false, false
		}
		txt, _ := eng.OCRText(img, roi, contract.AnchorLeft, false)
		if _, hit := vision.ContainsAnyNormalized(txt, kws); hit {
			a.tracker.SetDetectedCharacter(target)
			return true, true
		}
		if !hasNext {
			return false, true
		}
		_ = a.bus.ClickRef(sess, nextXY[0], nextXY[1], contract.AnchorCenter, false)
		_ = sess.SleepInterruptible(320 * time.Millisecond)
	}
	return false, true
}

// EvaluateRefillScheduleModal 校验红藤秘弈空闲行程补充弹窗是否仅消耗行程计划表并允许确认。
func EvaluateRefillScheduleModal(descTxt, statusTxt, confirmTxt, modalTxt string) (bool, string) {
	return ariadne.EvaluateFreeTimeRefillModal("schedule_item", descTxt, statusTxt, confirmTxt, modalTxt)
}

func (a *NavigationAction) handleRefillModal(sess *platform.Session, eng *vision.Engine, cat *Catalog, scfg SessionConfig, clickBtn func(string, bool)) bool {
	btnBarROI := contract.Rect{X: 400, Y: 445, W: 470, H: 85}
	descROI := contract.Rect{X: 440, Y: 338, W: 400, H: 76}
	cancelModal := func(frame *image.RGBA) {
		if frame != nil {
			if line, _, ok := eng.MatchKeywords(frame, btnBarROI, contract.AnchorCenter, platform.LocaleTermsMap("common.cancel")); ok {
				c := line.Box.Center()
				_ = sess.ClickActual(c.X, c.Y, false)
			} else {
				clickBtn("refill_cancel", false)
			}
		} else {
			clickBtn("refill_cancel", false)
		}
		_ = sess.SleepInterruptible(450 * time.Millisecond)
		if postImg, err := sess.Capture(); err == nil && IsRefillModalVisible(eng, postImg, cat) {
			_ = a.bus.TapKey(sess, platform.VKEscape, 0)
			_ = sess.SleepInterruptible(450 * time.Millisecond)
		}
	}

	if !IsScheduleItemRefillAllowed(scfg) || a.tracker.IsRefillBlocked() {
		a.tracker.MarkRefillBlocked()
		img, _ := sess.Capture()
		cancelModal(img)
		a.diag.Emit("scarletgambit", "refill_blocked", map[string]any{"policy": scfg.FreeTimeRefill, "reason": "policy_none"})
		return false
	}

	// 支持两段式「空闲行程补充」弹窗：步骤 1 选中左卡「行程计划表」点确认 (y≈503) -> 步骤 2「兑换次数：1」二次点确认 (y≈478)。
	for step := range 2 {
		img, err := sess.Capture()
		if err != nil {
			a.tracker.MarkRefillBlocked()
			cancelModal(nil)
			return false
		}
		if step > 0 && !IsRefillModalVisible(eng, img, cat) {
			return true
		}
		descTxt, _ := eng.OCRText(img, descROI, contract.AnchorCenter, false)
		_, isExchangeStep := eng.HasTerm(descTxt, "refill.exchange_count")
		if step == 0 && !isExchangeStep {
			_ = a.bus.ClickRef(sess, 592, 300, contract.AnchorCenter, false)
			_ = sess.SleepInterruptible(260 * time.Millisecond)
			img, err = sess.Capture()
			if err != nil {
				a.tracker.MarkRefillBlocked()
				cancelModal(nil)
				return false
			}
			descTxt, _ = eng.OCRText(img, descROI, contract.AnchorCenter, false)
		}
		statusTxt, _ := eng.OCRText(img, contract.Rect{X: 540, Y: 415, W: 200, H: 48}, contract.AnchorCenter, false)
		confirmLine, _, hasConfirm := eng.MatchKeywords(img, btnBarROI, contract.AnchorCenter, platform.LocaleTermsMap("common.confirm"))
		confirmTxt := ""
		confirmEnabled := false
		if hasConfirm {
			confirmTxt = confirmLine.Text
			c := confirmLine.Box.Center()
			patch := contract.Rect{X: max(c.X-80, 0), Y: max(c.Y-14, 0), W: 160, H: 28}
			confirmEnabled = vision.MeanLuma(img, patch) >= 120.0
		}
		modalTxt, _ := eng.OCRText(img, contract.Rect{X: 310, Y: 175, W: 560, H: 295}, contract.AnchorCenter, false)

		allow, reason := EvaluateRefillScheduleModal(descTxt, statusTxt, confirmTxt, modalTxt)
		if allow && !confirmEnabled {
			allow = false
			reason = "confirm_disabled_zero_item"
		}
		if !allow {
			a.tracker.MarkRefillBlocked()
			cancelModal(img)
			a.diag.Emit("scarletgambit", "refill_blocked", map[string]any{"policy": scfg.FreeTimeRefill, "step": step + 1, "reason": reason, "ocr": descTxt})
			return false
		}
		c := confirmLine.Box.Center()
		_ = sess.ClickActual(c.X, c.Y, false)
		_ = sess.SleepInterruptible(650 * time.Millisecond)
		a.diag.Emit("scarletgambit", "refill_schedule_item_confirmed", map[string]any{"policy": scfg.FreeTimeRefill, "step": step + 1, "exchange_step": isExchangeStep})
		if isExchangeStep {
			return true
		}
	}
	return true
}
