package coffeehouse

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func HasRedSettlementCost(img *image.RGBA, lay UILayout) bool {
	g := lay.Match.Guards
	roi := contract.RectFromArray(g.SettlementCostRedROI)
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	var redPx int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if int(img.Pix[p]) >= g.RedChannelMin && int(img.Pix[p+1]) <= g.GreenChannelMax && int(img.Pix[p]) > int(img.Pix[p+2])+40 {
				redPx++
			}
		}
	}
	return redPx >= g.RedMinPixels
}

// SettlementIntent 表示咖啡工坊结算页的下一步动作意图。
type SettlementIntent string

const (
	SettlementTriggerRefill SettlementIntent = "trigger_refill"
	SettlementClaim         SettlementIntent = "claim"
	SettlementSkip          SettlementIntent = "skip"
	SettlementWaitPending   SettlementIntent = "wait_pending"
)

// SettlementDecision 描述结算页的策略决策结果。
type SettlementDecision struct {
	Intent               SettlementIntent
	RedCost              bool
	ThreeButton          bool
	MarkPendingOnSuccess bool
	MarkRefillExhausted  bool
}

// PlanSettlementAction 统一收敛咖啡工坊结算页的补体、领奖、跳过与等待决策，
// 确保 spend_remaining 模式绝不触发自动补体，并保持 2 钮/3 钮与 OCR 兜底语义一致。
func PlanSettlementAction(params SessionParams, redCost, threeButton, pending, refillExhausted bool) SettlementDecision {
	if pending {
		return SettlementDecision{
			Intent:      SettlementWaitPending,
			RedCost:     redCost,
			ThreeButton: threeButton,
		}
	}
	canTryRefill := !params.SpendRemaining && params.ClaimRewards && redCost && isScheduleItemPolicy(params.FreeTimeRefill) && !refillExhausted
	if canTryRefill {
		return SettlementDecision{
			Intent:      SettlementTriggerRefill,
			RedCost:     redCost,
			ThreeButton: threeButton,
		}
	}
	if params.ClaimRewards && !redCost {
		return SettlementDecision{
			Intent:               SettlementClaim,
			RedCost:              redCost,
			ThreeButton:          threeButton,
			MarkPendingOnSuccess: true,
		}
	}
	return SettlementDecision{
		Intent:               SettlementSkip,
		RedCost:              redCost,
		ThreeButton:          threeButton,
		MarkPendingOnSuccess: !params.ClaimRewards,
		MarkRefillExhausted:  redCost && params.ClaimRewards,
	}
}

func (a *MatchAction) applySettlementAction(
	sess *platform.Session,
	dec SettlementDecision,
	claimClick func() (bool, error),
	skipClick func() (bool, error),
	pending *bool,
	refillExhausted *bool,
	claimWait, skipWait time.Duration,
) (handled bool, spanTag string) {
	switch dec.Intent {
	case SettlementTriggerRefill:
		if clicked, _ := claimClick(); clicked {
			_ = sess.SleepInterruptible(900 * time.Millisecond)
			return true, "settlement_trigger_refill"
		}
		return false, "settlement_trigger_refill"
	case SettlementClaim:
		if clicked, err := claimClick(); clicked {
			*pending = err == nil && dec.MarkPendingOnSuccess
			_ = sess.SleepInterruptible(claimWait)
			return true, "settlement"
		}
		return false, ""
	case SettlementSkip:
		if clicked, err := skipClick(); clicked {
			*pending = err == nil && dec.MarkPendingOnSuccess
			if dec.MarkRefillExhausted {
				*refillExhausted = true
			}
			_ = sess.SleepInterruptible(skipWait)
			return true, "settlement"
		}
		return false, ""
	default:
		return false, "await_settlement"
	}
}

func (a *MatchAction) handleSettlementReward(
	sess *platform.Session,
	img *image.RGBA,
	lay UILayout,
	params SessionParams,
	ord *matchOrderState,
	prevStep *State,
	unknownStreak *int,
	pending *bool,
	refillExhausted *bool,
	frameSpan *platform.PerfSpan,
) {
	if ord.orderSpan != nil {
		ord.orderSpan.End("settlement")
		ord.orderSpan = nil
	}
	*ord = matchOrderState{beanSlot: 0, cupSlot: -1}
	*prevStep = StateUnknown
	*unknownStreak = 0
	redCost := HasRedSettlementCost(img, lay)
	threeBtn := IsThreeButtonSettlement(img, lay)
	dec := PlanSettlementAction(params, redCost, threeBtn, *pending, *refillExhausted)
	if dec.Intent == SettlementWaitPending {
		frameSpan.End("await_settlement")
		_ = sess.SleepInterruptible(150 * time.Millisecond)
		return
	}
	claimKey, skipKey := "settlement_single_claim", "settlement_single_skip"
	if threeBtn {
		claimKey, skipKey = "settlement_claim", "settlement_skip_exit"
	}
	a.diag.Emit("coffeehouse", "settlement", map[string]any{
		"claim_rewards":    params.ClaimRewards,
		"red_cost":         redCost,
		"three_button":     threeBtn,
		"can_try_refill":   dec.Intent == SettlementTriggerRefill,
		"refill_exhausted": *refillExhausted,
	})
	clickLayoutBtn := func(key string) func() (bool, error) {
		return func() (bool, error) {
			pt, ok := ButtonPoint(lay.Match.Buttons, key)
			if !ok {
				return false, nil
			}
			return true, a.bus.ClickRef(sess, pt.X, pt.Y, contract.AnchorCenter, false)
		}
	}
	_, spanTag := a.applySettlementAction(
		sess, dec,
		clickLayoutBtn(claimKey),
		clickLayoutBtn(skipKey),
		pending, refillExhausted,
		1600*time.Millisecond, 1600*time.Millisecond,
	)
	if spanTag == "" {
		spanTag = "settlement"
	}
	frameSpan.End(spanTag)
}

// 仅当策略为 schedule_item 且命中「行程计划表」且不含任何晶体/付费/已满/不足警示词时返回 "confirm"，其余一律返回 "cancel"。
func ResolveRefillAction(policy, modalText string) string {
	if allow, _ := ariadne.EvaluateFreeTimeRefillModal(policy, "", "", "", modalText); allow {
		return "confirm"
	}
	return "cancel"
}

// handleRefillGuard 处理「空闲行程补充」两段式弹窗（步骤 1 选卡页 y≈503 + 步骤 2 兑换次数确认页 y≈478）；
// 返回 true 表示已取消并应安全退出本轮。
func (a *MatchAction) handleRefillGuard(sess *platform.Session, img *image.RGBA, lay UILayout, policy string) bool {
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	title, _ := eng.OCRText(img, contract.Rect{X: 310, Y: 175, W: 260, H: 80}, contract.AnchorCenter, false)
	if _, isRefill := eng.HasTerm(title, "refill.freetime_modal"); !isRefill {
		_ = sess.SleepInterruptible(250 * time.Millisecond)
		return false
	}

	cancelPt, okCancel := ButtonPoint(lay.Match.Buttons, "refill_cancel")
	if !okCancel {
		cancelPt = contract.Point{X: 524, Y: 503}
	}
	cardPt, okCard := ButtonPoint(lay.Match.Buttons, "refill_item_card")
	if !okCard {
		cardPt = contract.Point{X: 592, Y: 300}
	}
	confirmPt, okConfirm := ButtonPoint(lay.Match.Buttons, "refill_confirm")
	if !okConfirm {
		confirmPt = contract.Point{X: 754, Y: 503}
	}

	btnBarROI := contract.Rect{X: 400, Y: 445, W: 470, H: 85}
	isConfirmEnabled := func(frame *image.RGBA, line vision.OCRLine, hasLine bool) bool {
		if frame == nil {
			return false
		}
		if hasLine && !line.Box.Empty() {
			c := line.Box.Center()
			patch := contract.Rect{X: max(c.X-80, 0), Y: max(c.Y-14, 0), W: 160, H: 28}
			return vision.MeanLuma(frame, patch) >= 120.0
		}
		return countGoldClaimPixels(frame, contract.Rect{X: 655, Y: 488, W: 195, H: 30}, 115) >= 800 ||
			countGoldClaimPixels(frame, contract.Rect{X: 655, Y: 463, W: 195, H: 30}, 115) >= 800
	}
	clickOCRBtn := func(frame *image.RGBA, termKey string, fallback contract.Point) {
		if line, _, ok := eng.MatchKeywords(frame, btnBarROI, contract.AnchorCenter, platform.LocaleTermsMap(termKey)); ok {
			c := line.Box.Center()
			_ = sess.ClickActual(c.X, c.Y, false)
			return
		}
		_ = a.bus.ClickRef(sess, fallback.X, fallback.Y, contract.AnchorCenter, false)
	}

	// 覆盖步骤 1 说明行（y=384）与步骤 2 物品/兑换次数行（y=350..403）。
	descROI := contract.Rect{X: 440, Y: 338, W: 400, H: 76}
	desc, _ := eng.OCRText(img, descROI, contract.AnchorCenter, false)
	_, isExchangeStep := eng.HasTerm(desc, "refill.exchange_count")

	if ResolveRefillAction(policy, desc) == "confirm" {
		if isExchangeStep {
			confirmLine, _, hasConfirm := eng.MatchKeywords(img, btnBarROI, contract.AnchorCenter, platform.LocaleTermsMap("common.confirm"))
			if isConfirmEnabled(img, confirmLine, hasConfirm) {
				clickOCRBtn(img, "common.confirm", contract.Point{X: 753, Y: 478})
				a.diag.Emit("coffeehouse", "refill_exchange_confirmed", map[string]any{"ocr": desc})
				_ = sess.SleepInterruptible(850 * time.Millisecond)
				return false
			}
		} else {
			_ = a.bus.ClickRef(sess, cardPt.X, cardPt.Y, contract.AnchorCenter, false)
			_ = sess.SleepInterruptible(220 * time.Millisecond)
			recheckImg, err := sess.Capture()
			if err == nil {
				recheckDesc, _ := eng.OCRText(recheckImg, descROI, contract.AnchorCenter, false)
				confirmLine, _, hasConfirm := eng.MatchKeywords(recheckImg, btnBarROI, contract.AnchorCenter, platform.LocaleTermsMap("common.confirm"))
				if ResolveRefillAction(policy, recheckDesc) == "confirm" && isConfirmEnabled(recheckImg, confirmLine, hasConfirm) {
					clickOCRBtn(recheckImg, "common.confirm", confirmPt)
					a.diag.Emit("coffeehouse", "refill_used_schedule_item", map[string]any{"ocr": recheckDesc})
					_ = sess.SleepInterruptible(750 * time.Millisecond)
					return false
				}
				desc = recheckDesc
				img = recheckImg
			}
		}
	}

	clickOCRBtn(img, "common.cancel", cancelPt)
	_ = sess.SleepInterruptible(450 * time.Millisecond)
	if postImg, err := sess.Capture(); err == nil {
		postHdr, _ := eng.OCRText(postImg, contract.Rect{X: 310, Y: 175, W: 260, H: 80}, contract.AnchorCenter, false)
		_, stillRefill := eng.HasTerm(postHdr, "refill.freetime_modal")
		if IsRefillGuardFrame(postImg, lay) || stillRefill {
			_ = a.bus.TapKey(sess, platform.VKEscape, 0)
			_ = sess.SleepInterruptible(450 * time.Millisecond)
		}
	}
	a.diag.Emit("coffeehouse", "refill_cancelled", map[string]any{"policy": policy, "exchange_step": isExchangeStep, "ocr": desc})
	return true
}

func (a *MatchAction) handleUnknownState(sess *platform.Session, img *image.RGBA, lay UILayout, enteredMatch bool, params SessionParams, pending *bool, refillExhausted *bool, unknownStreak *int) bool {
	if enteredMatch || *unknownStreak >= 4 {
		*unknownStreak++
		if *unknownStreak >= 4 {
			eng := vision.NewEngine(sess, a.paths.ActiveLocale())
			refillHdr, _ := eng.OCRText(img, contract.Rect{X: 310, Y: 175, W: 260, H: 80}, contract.AnchorCenter, false)
			if _, isRefill := eng.HasTerm(refillHdr, "refill.freetime_modal"); isRefill {
				*unknownStreak = 0
				return a.handleRefillGuard(sess, img, lay, params.FreeTimeRefill)
			}
		}
		if *unknownStreak >= 3 {
			eng := vision.NewEngine(sess, a.paths.ActiveLocale())
			hdr, _ := eng.OCRText(img, contract.Rect{X: 360, Y: 95, W: 560, H: 345}, contract.AnchorCenter, false)
			if _, failed := eng.HasTerm(hdr, "coffeehouse.business_failed"); failed {
				exitPt, okExit := ButtonPoint(lay.Match.Buttons, "failed_exit")
				if !okExit {
					exitPt = contract.Point{X: 468, Y: 652}
				}
				a.diag.Emit("coffeehouse", "unknown_recovery", map[string]any{"action": "exit_failed_modal", "x": exitPt.X, "y": exitPt.Y, "ocr": hdr})
				_ = a.bus.ClickRef(sess, exitPt.X, exitPt.Y, contract.AnchorCenter, false)
				_ = sess.SleepInterruptible(2500 * time.Millisecond)
				*unknownStreak = 0
				return false
			}
			// 结算页 OCR 兜底：复用 PlanSettlementAction/applySettlementAction 覆盖领奖前 2 钮/3 钮结算页，
			// 以及领奖后暗底双钮「退出 / 重新挑战」页。
			if _, isDone := eng.HasTerm(hdr, "coffeehouse.business_complete"); isDone {
				barROI := contract.Rect{X: 90, Y: 615, W: 1100, H: 95}
				redCost := HasRedSettlementCost(img, lay)
				skipLine, _, hasSkip := eng.MatchKeywords(img, barROI, contract.AnchorCenter, platform.LocaleTermsMap("coffeehouse.settlement_skip"))
				claimLine, _, hasClaim := eng.MatchKeywords(img, barROI, contract.AnchorCenter, platform.LocaleTermsMap("coffeehouse.settlement_claim"))
				dec := PlanSettlementAction(params, redCost, IsThreeButtonSettlement(img, lay), *pending, *refillExhausted)
				clickOCRLine := func(line vision.OCRLine, ok bool, action string) func() (bool, error) {
					return func() (bool, error) {
						if !ok {
							return false, nil
						}
						c := line.Box.Center()
						a.diag.Emit("coffeehouse", "unknown_recovery", map[string]any{"action": action, "red_cost": redCost, "x": c.X, "y": c.Y})
						return true, sess.ClickActual(c.X, c.Y, false)
					}
				}
				claimAction := "ocr_settlement_claim"
				if dec.Intent == SettlementTriggerRefill {
					claimAction = "ocr_settlement_trigger_refill"
				}
				if handled, _ := a.applySettlementAction(
					sess, dec,
					clickOCRLine(claimLine, hasClaim, claimAction),
					clickOCRLine(skipLine, hasSkip, "ocr_settlement_skip"),
					pending, refillExhausted,
					1400*time.Millisecond, 2500*time.Millisecond,
				); handled {
					*unknownStreak = 0
					return false
				}
				if exitLine, _, hasExit := eng.MatchKeywords(img, barROI, contract.AnchorCenter, platform.LocaleTermsMap("coffeehouse.settlement_exit")); hasExit {
					c := exitLine.Box.Center()
					a.diag.Emit("coffeehouse", "unknown_recovery", map[string]any{"action": "ocr_settlement_exit", "x": c.X, "y": c.Y})
					_ = sess.ClickActual(c.X, c.Y, false)
					_ = sess.SleepInterruptible(2200 * time.Millisecond)
					*unknownStreak = 0
					return false
				}
			}
			if *unknownStreak >= 6 && enteredMatch {
				if pt, ok := ButtonPoint(lay.Match.Buttons, "rating_continue"); ok {
					a.diag.Emit("coffeehouse", "unknown_recovery", map[string]any{"action": "click_rating_continue"})
					_ = a.bus.ClickRef(sess, pt.X, pt.Y, contract.AnchorCenter, false)
				}
				*unknownStreak = 0
			}
		}
		_ = sess.SleepInterruptible(300 * time.Millisecond)
		return false
	}
	*unknownStreak++
	_ = sess.SleepInterruptible(400 * time.Millisecond)
	return false
}
