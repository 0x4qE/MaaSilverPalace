package coffeehouse

import (
	"image"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

var rePillDigits = regexp.MustCompile(`\d+`)

func isScheduleItemPolicy(policy string) bool {
	return strings.EqualFold(strings.TrimSpace(policy), "schedule_item")
}

// ParseFreeTimeCounter 解析大厅右上角「当前/300」空闲行程计数器（委托 ariadne 共享实现）。
func ParseFreeTimeCounter(raw string) (cur, capVal int, ok bool) {
	return ariadne.ParseFreeTimeCounter(raw)
}

// ParseStageCostPill 解析咖啡工坊关卡标题旁（日常）或横线下（峰值）药丸中的单局空闲行程消耗。
func ParseStageCostPill(raw string) (int, bool) {
	matches := rePillDigits.FindAllString(strings.TrimSpace(raw), -1)
	for _, matche := range slices.Backward(matches) {
		v, err := strconv.Atoi(matche)
		if err == nil && v >= 1 && v <= 100 {
			return v, true
		}
	}
	return 0, false
}

// ShouldSkipCoffeeEntry 依据领奖策略、补体策略与当前空闲行程余量决定是否在开局前直接跳过咖啡工坊。
// 在 spend_remaining（清光行程）模式下强制禁用补体道具（allowRefill = false），只要 balance >= cost 就允许开局。
func ShouldSkipCoffeeEntry(params SessionParams, freeTime, stageCost int, hasFreeTime, hasCost, refillExhausted bool) (bool, string) {
	if !params.ClaimRewards {
		return false, ""
	}
	if refillExhausted {
		return true, "refill_exhausted"
	}
	allowRefill := !params.SpendRemaining && isScheduleItemPolicy(params.FreeTimeRefill)
	if allowRefill {
		return false, ""
	}
	if hasFreeTime && hasCost && freeTime < stageCost {
		return true, "insufficient_freetime"
	}
	if hasFreeTime && !hasCost && freeTime == 0 {
		return true, "zero_freetime"
	}
	return false, ""
}

func (a *MatchAction) readLobbyFreeTimeAndCost(sess *platform.Session, img *image.RGBA, lay UILayout, isPeak bool) (freeTime int, hasFreeTime bool, stageCost int, hasCost bool) {
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())
	ftROI := rectOrDefault(lay.Lobby.FreeTimeROI, contract.Rect{X: 1045, Y: 22, W: 145, H: 36})
	if rawFT, err := eng.OCRText(img, ftROI, contract.AnchorRight, false); err == nil {
		if cur, _, ok := ParseFreeTimeCounter(rawFT); ok {
			freeTime, hasFreeTime = cur, true
		}
	}
	pillROI := rectOrDefault(lay.Lobby.DailyCostPillROI, contract.Rect{X: 365, Y: 150, W: 440, H: 40})
	pillAnchor := contract.AnchorLeft
	if isPeak {
		pillROI = rectOrDefault(lay.Lobby.PeakCostPillROI, contract.Rect{X: 1135, Y: 192, W: 110, H: 36})
		pillAnchor = contract.AnchorRight
	}
	if rawPill, err := eng.OCRText(img, pillROI, pillAnchor, false); err == nil {
		if c, ok := ParseStageCostPill(rawPill); ok {
			stageCost, hasCost = c, true
		}
	}
	return freeTime, hasFreeTime, stageCost, hasCost
}

func (a *MatchAction) handleLobbyState(
	sess *platform.Session,
	img *image.RGBA,
	lay UILayout,
	st State,
	params SessionParams,
	completed, runsTarget int,
	refillExhausted bool,
	lobbyRetries *int,
	lastBalance *int,
) (bool, bool) {
	if !params.SpendRemaining && completed >= runsTarget {
		a.diag.Emit("coffeehouse", "runs_finished", map[string]any{"completed": completed, "target": runsTarget})
		return true, true
	}
	if *lobbyRetries >= 4 {
		a.diag.Emit("coffeehouse", "lobby_start_retries_exhausted", map[string]any{"completed": completed})
		return true, false
	}
	if params.Mode == ModePeak {
		if st != StateLobbyPeak {
			if pt, ok := lay.Lobby.Points["tab_peak"]; ok {
				_ = a.bus.ClickRef(sess, pt[0], pt[1], contract.AnchorLeft, false)
				_ = sess.SleepInterruptible(550 * time.Millisecond)
			}
			return false, false
		}
		start, hasStart := lay.Lobby.Points["peak_start"]
		var exact *contract.Point
		if !IsPeakStartUnlocked(img, lay) {
			eng := vision.NewEngine(sess, a.paths.ActiveLocale())
			roi := contract.Rect{X: 950, Y: 600, W: 315, H: 91}
			if button, _, found := eng.MatchKeywords(img, roi, contract.AnchorRight, platform.LocaleTermsMap("coffeehouse.peak_start")); found {
				target := button.Box.Center()
				exact = &target
			}
			if exact == nil {
				if _, _, locked := eng.MatchKeywords(img, roi, contract.AnchorRight, platform.LocaleTermsMap("coffeehouse.peak_locked")); locked && !params.SpendRemaining {
					a.diag.Emit("coffeehouse", "peak_mode_locked", map[string]any{"completed": completed})
					return true, true
				}
				a.diag.Emit("coffeehouse", "peak_start_unavailable", map[string]any{"completed": completed})
				return true, false
			}
		}
		freeTime, hasFT, stageCost, hasCost := a.readLobbyFreeTimeAndCost(sess, img, lay, true)
		if params.SpendRemaining {
			if !hasFT || !hasCost {
				a.diag.Emit("coffeehouse", "budget_unreadable", map[string]any{"balance_known": hasFT, "cost_known": hasCost})
				return true, false
			}
			*lastBalance = freeTime
			if freeTime < stageCost {
				a.finishSpending(sess, completed, freeTime, stageCost)
				return true, true
			}
		}
		if skip, reason := ShouldSkipCoffeeEntry(params, freeTime, stageCost, hasFT, hasCost, refillExhausted); skip {
			a.diag.Emit("coffeehouse", "precheck_skip_insufficient_freetime", map[string]any{
				"mode":             params.Mode,
				"reason":           reason,
				"free_time":        freeTime,
				"stage_cost":       stageCost,
				"refill_policy":    params.FreeTimeRefill,
				"refill_exhausted": refillExhausted,
				"completed":        completed,
			})
			return true, true
		}
		*lobbyRetries++
		var clickErr error
		switch {
		case exact != nil:
			clickErr = sess.ClickActual(exact.X, exact.Y, false)
		case hasStart:
			clickErr = a.bus.ClickRef(sess, start[0], start[1], contract.AnchorRight, false)
		default:
			return true, false
		}
		if clickErr != nil {
			return true, false
		}
		_ = sess.SleepInterruptible(550 * time.Millisecond)
		return false, false
	}

	if st != StateLobbyDaily {
		if pt, ok := lay.Lobby.Points["tab_daily"]; ok {
			_ = a.bus.ClickRef(sess, pt[0], pt[1], contract.AnchorLeft, false)
			_ = sess.SleepInterruptible(550 * time.Millisecond)
		}
		return false, false
	}
	stageIdx := params.StageIndex
	if params.AutoMaxStage || stageIdx < 0 {
		stageIdx = DetectHighestUnlockedStage(img, lay)
		a.diag.Emit("coffeehouse", "auto_max_stage", map[string]any{"stage_index": stageIdx, "stage_number": stageIdx + 1})
	}
	stageIdx = min(max(stageIdx, 0), max(lay.Lobby.StageCount-1, 0))
	if lay.Lobby.StageCardX > 0 && lay.Lobby.StageCardDY > 0 && !IsStageSelected(img, lay, stageIdx) {
		sx := int(math.Round(lay.Lobby.StageCardX))
		sy := int(math.Round(lay.Lobby.StageCardY0 + float64(stageIdx)*lay.Lobby.StageCardDY))
		_ = a.bus.ClickRef(sess, sx, sy, contract.AnchorLeft, false)
		_ = sess.SleepInterruptible(550 * time.Millisecond)
		return false, false
	}
	freeTime, hasFT, stageCost, hasCost := a.readLobbyFreeTimeAndCost(sess, img, lay, false)
	if params.SpendRemaining {
		if !hasFT || !hasCost {
			a.diag.Emit("coffeehouse", "budget_unreadable", map[string]any{"balance_known": hasFT, "cost_known": hasCost})
			return true, false
		}
		*lastBalance = freeTime
		if freeTime < stageCost {
			a.finishSpending(sess, completed, freeTime, stageCost)
			return true, true
		}
	}
	if skip, reason := ShouldSkipCoffeeEntry(params, freeTime, stageCost, hasFT, hasCost, refillExhausted); skip {
		a.diag.Emit("coffeehouse", "precheck_skip_insufficient_freetime", map[string]any{
			"mode":             params.Mode,
			"stage_number":     stageIdx + 1,
			"reason":           reason,
			"free_time":        freeTime,
			"stage_cost":       stageCost,
			"refill_policy":    params.FreeTimeRefill,
			"refill_exhausted": refillExhausted,
			"completed":        completed,
		})
		return true, true
	}
	*lobbyRetries++
	if pt, ok := lay.Lobby.Points["daily_start"]; ok {
		_ = a.bus.ClickRef(sess, pt[0], pt[1], contract.AnchorRight, false)
		_ = sess.SleepInterruptible(2500 * time.Millisecond)
	}
	return false, false
}

// ResolveRefillAction 校验空闲行程补充策略与说明行 OCR 文本（委托 ariadne 共享红线守卫）：
