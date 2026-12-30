package coffeehouse

import (
	"image"
	"math"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

type matchOrderState struct {
	beanSlot        int
	cupSlot         int
	preclickedReady bool
	step1Templates  []CachedTileTemplate
	step2Templates  []CachedTileTemplate
	queuedNext      QueuedOrderHint
	orderSpan       *platform.PerfSpan
}

func (ord *matchOrderState) resetForNextOrder() {
	*ord = matchOrderState{
		beanSlot:       0,
		cupSlot:        -1,
		step1Templates: ord.step1Templates,
		step2Templates: ord.step2Templates,
		queuedNext:     ord.queuedNext,
	}
}

// RefineMatchDecision 在原始选格决策上执行多单安全守卫：
// 当存在当前步骤占用的订单槽位但命中数为 0（或 Step 1 未选定任何咖啡豆）时，等待新单到位而不强行出餐。
func RefineMatchDecision(st State, lay UILayout, analysis TileAnalysisResult, dec TileDecision, orderCtx *OrderContext) (TileDecision, int, int) {
	selectedCnt, matchedCnt := 0, 0
	th := lay.Match.Thresholds
	primaryCount := lay.Match.TileGrid.BeansPrimaryCount
	for _, t := range analysis.Tiles {
		if t.Selected {
			selectedCnt++
		}
		minScore := th.MixItem
		if st == StateMatchStepBeans {
			if t.Index < primaryCount {
				minScore = th.BeansPrimary
			} else {
				minScore = th.BeansSecondary
			}
		}
		if t.BestSlot >= 0 && t.Score >= minScore {
			matchedCnt++
		}
	}
	stepOccupied := 0
	for s, occ := range analysis.OccupiedMask {
		if !occ {
			continue
		}
		if st == StateMatchStepBeans {
			if s == 0 || (orderCtx != nil && s == orderCtx.CupSlot) {
				stepOccupied++
			}
		} else {
			if s == 0 || (orderCtx != nil && (s == orderCtx.BeanSlot || s == orderCtx.CupSlot)) {
				continue
			}
			stepOccupied++
		}
	}
	if dec.Kind == DecisionServeNext {
		if stepOccupied > 0 && matchedCnt == 0 {
			return TileDecision{Kind: DecisionWait, TileIndex: -1}, selectedCnt, matchedCnt
		}
		if st == StateMatchStepBeans && len(analysis.OccupiedMask) > 0 && analysis.OccupiedMask[0] {
			beanSelected := false
			for i := 0; i < min(3, len(analysis.Tiles)); i++ {
				if analysis.Tiles[i].Selected {
					beanSelected = true
					break
				}
			}
			if !beanSelected {
				return TileDecision{Kind: DecisionWait, TileIndex: -1}, selectedCnt, matchedCnt
			}
		}
	}
	return dec, selectedCnt, matchedCnt
}

func (a *MatchAction) tryPreclickQueuedOrder(
	sess *platform.Session,
	img *image.RGBA,
	lay UILayout,
	stepTileClicks *int,
	ord *matchOrderState,
	source string,
) bool {
	if !ord.queuedNext.Valid || *stepTileClicks != 0 {
		return false
	}
	grid := lay.Match.TileGrid
	cols := max(grid.Cols, 3)
	tileCenter := func(idx int) contract.Point {
		r, c := idx/cols, idx%cols
		return contract.Point{
			X: int(math.Round(grid.OriginXY[0] + float64(c)*grid.StepXY[0])),
			Y: int(math.Round(grid.OriginXY[1] + float64(r)*grid.StepXY[1])),
		}
	}
	hint := ord.queuedNext
	ord.queuedNext = QueuedOrderHint{BeanIdx: -1, CupIdx: -1}
	if hint.BeanIdx < 0 || hint.BeanIdx >= grid.BeansPrimaryCount {
		return false
	}
	pt := tileCenter(hint.BeanIdx)
	if !isTileSelected(img, pt.X, pt.Y, lay) {
		_ = a.bus.ClickRef(sess, pt.X, pt.Y, contract.AnchorCenter, false)
		*stepTileClicks++
	}
	if hint.CupIdx >= grid.BeansPrimaryCount && hint.CupIdx < grid.StepTileCounts.Beans {
		cupPt := tileCenter(hint.CupIdx)
		if !isTileSelected(img, cupPt.X, cupPt.Y, lay) {
			_ = sess.SleepInterruptible(65 * time.Millisecond)
			_ = a.bus.ClickRef(sess, cupPt.X, cupPt.Y, contract.AnchorCenter, false)
			*stepTileClicks++
		}
	}
	ord.preclickedReady = hint.CupIdx >= 0 || !hint.HasOtherSlots
	a.diag.Emit("coffeehouse", "queued_order_preclick", map[string]any{
		"source":          source,
		"bean_idx":        hint.BeanIdx,
		"cup_idx":         hint.CupIdx,
		"has_other_slots": hint.HasOtherSlots,
		"preclick_ready":  ord.preclickedReady,
		"bean_score":      hint.BeanScore,
		"cup_score":       hint.CupScore,
		"strip_y":         hint.StripY,
	})
	_ = sess.SleepInterruptible(90 * time.Millisecond)
	return true
}

func (a *MatchAction) handleMatchStep(
	sess *platform.Session,
	img *image.RGBA,
	lay UILayout,
	st State,
	prevStep *State,
	stepTileClicks, nextWaitStreak, emptyWaitStreak *int,
	ord *matchOrderState,
) {
	if st != *prevStep {
		*stepTileClicks, *nextWaitStreak, *emptyWaitStreak = 0, 0, 0
	}
	*prevStep = st

	if st == StateMatchStepBeans && ord.orderSpan == nil {
		ord.orderSpan = platform.StartPerfSpan(a.diag, "coffee.order_total")
	}
	// 上一杯出餐前若已预判队列第 2 单，进入 Step 1 面板后立即抢先点选豆子与杯型，不等 2->1 滑动动画结束。
	if st == StateMatchStepBeans && a.tryPreclickQueuedOrder(sess, img, lay, stepTileClicks, ord, "pre_serve") {
		return
	}

	isMix := st == StateMatchStepMix
	cleanCache := ord.step1Templates
	if isMix {
		cleanCache = ord.step2Templates
	}
	orderCtx := &OrderContext{
		BeanSlot:       ord.beanSlot,
		CupSlot:        ord.cupSlot,
		Step1Templates: ord.step1Templates,
		CleanTemplates: cleanCache,
	}

	analysis := AnalyzeTilesWithOrder(img, lay, isMix, orderCtx)
	if !isMix {
		if len(analysis.CleanTemplates) > 0 {
			ord.step1Templates = analysis.CleanTemplates
		}
		if analysis.CupSlot >= 1 {
			ord.cupSlot = analysis.CupSlot
		}
	} else if len(analysis.CleanTemplates) > 0 {
		ord.step2Templates = analysis.CleanTemplates
	}

	rawDec := PlanTileClicks(analysis.Tiles, lay, isMix)
	dec, selectedCnt, matchedCnt := RefineMatchDecision(st, lay, analysis, rawDec, orderCtx)
	if st == StateMatchStepBeans && matchedCnt > 0 {
		ord.preclickedReady = false
	}
	nextActive := IsNextButtonActive(img, lay)
	a.diag.Emit("coffeehouse", "step_decision", map[string]any{
		"step":           st,
		"decision":       dec.Kind,
		"tile_index":     dec.TileIndex,
		"score":          dec.Score,
		"selected_tiles": selectedCnt,
		"matched_tiles":  matchedCnt,
		"occupied_slots": analysis.OccupiedCount,
		"cup_slot":       ord.cupSlot,
		"step_clicks":    *stepTileClicks,
		"next_active":    nextActive,
	})

	if dec.Kind == DecisionWait {
		if st == StateMatchStepBeans && matchedCnt == 0 {
			if *stepTileClicks == 0 {
				if liveHint := ScanQueuedOrder2(img, lay, ord.step1Templates); liveHint.Valid {
					ord.queuedNext = liveHint
					if a.tryPreclickQueuedOrder(sess, img, lay, stepTileClicks, ord, "step1_wait_live") {
						return
					}
				}
			}
			if ord.preclickedReady && selectedCnt > 0 && nextActive {
				dec = TileDecision{
					Kind:      DecisionServeNext,
					TileIndex: -1,
					ClickXY:   contract.Point{X: lay.Match.NextButton.ClickXY[0], Y: lay.Match.NextButton.ClickXY[1]},
				}
				ord.preclickedReady = false
				a.diag.Emit("coffeehouse", "queued_order_early_next", map[string]any{"selected_tiles": selectedCnt})
			}
		}
	}
	if dec.Kind == DecisionWait {
		*emptyWaitStreak++
		if st == StateMatchStepMix && *emptyWaitStreak >= 4 && selectedCnt == 0 && matchedCnt == 0 && nextActive {
			dec = TileDecision{
				Kind:      DecisionServeNext,
				TileIndex: -1,
				ClickXY:   contract.Point{X: lay.Match.NextButton.ClickXY[0], Y: lay.Match.NextButton.ClickXY[1]},
			}
			a.diag.Emit("coffeehouse", "serve_implicit_zero_mix", map[string]any{"occupied_slots": analysis.OccupiedCount})
			*emptyWaitStreak = 0
		} else {
			_ = sess.SleepInterruptible(45 * time.Millisecond)
			return
		}
	}
	*emptyWaitStreak = 0

	if dec.Kind == DecisionServeNext && !nextActive {
		*nextWaitStreak++
		if st != StateMatchStepMix || *nextWaitStreak < 3 {
			_ = sess.SleepInterruptible(60 * time.Millisecond)
			return
		}
	}
	if dec.Kind == DecisionServeNext && st == StateMatchStepMix {
		// 出餐前趁第 2 单静止在下方，提前预判下一杯的豆子与杯型。
		ord.queuedNext = ScanQueuedOrder2(img, lay, ord.step1Templates)
	}
	_ = a.bus.ClickRef(sess, dec.ClickXY.X, dec.ClickXY.Y, contract.AnchorCenter, false)
	if dec.Kind == DecisionServeNext {
		*stepTileClicks, *nextWaitStreak = 0, 0
		if st == StateMatchStepBeans {
			_ = sess.SleepInterruptible(200 * time.Millisecond)
		} else {
			if ord.orderSpan != nil {
				ord.orderSpan.End("served")
				ord.orderSpan = nil
			}
			ord.resetForNextOrder()
			_ = sess.SleepInterruptible(140 * time.Millisecond)
		}
		return
	}
	*stepTileClicks++
	*nextWaitStreak = 0
	_ = sess.SleepInterruptible(100 * time.Millisecond)
}
