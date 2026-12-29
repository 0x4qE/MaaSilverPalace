package coffeehouse

import (
	"fmt"
	"image"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func isHeatFillPixel(r, g, b, redMin uint8) bool {
	if r >= redMin && int(r) > int(g)+35 {
		return true
	}
	// 实机火候蓄力条为暖奶黄/淡金色（实测 RGB 约 234~252, 219~241, 177~202）。
	return r >= 185 && g >= 160 && int(r) >= int(b)+20
}

func isHeatMeniscusPixel(r, g, b uint8) bool {
	// 蓄力条顶部高光前沿（实测 RGB 约 255, 254, 253）。
	return r >= 230 && g >= 225 && b >= 200
}

// DetectHeatMarkY 在 mark_search_roi [880,183,93,354] 中按连续行聚类定位「精确火候」暗底白字刻度标中心 Y，
// 避免下方「达标」反馈文案或背景噪点将目标均值下拉；同时优先匹配竖槽内齐平灰白刻度线。
func DetectHeatMarkY(img *image.RGBA, lay UILayout) (float64, bool) {
	if img == nil {
		return 0, false
	}
	roi := contract.RectFromArray(lay.Match.QTE.Heat.MarkSearchROI)
	b := img.Bounds()
	// 精确火候标只出现在竖槽中上部 [195..470]，排除底缘反光造成 goal_y≈518/527 误报。
	x0, y0 := max(roi.X, 0), max(roi.Y, 195)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, min(b.Dy(), 470))
	if x1 <= x0 || y1 <= y0 {
		return 0, false
	}
	barX0 := max(lay.Match.QTE.Heat.BarXSlice[0]+2, 0)
	barX1 := min(lay.Match.QTE.Heat.BarXSlice[1]-2, b.Dx())

	type markCluster struct {
		yStart, yEnd int
		sumY         float64
		rows         int
		score        int
		barTickHits  int
	}
	var clusters []markCluster
	cur := markCluster{yEnd: -10}
	flush := func() {
		if cur.rows >= 4 && cur.rows <= 44 {
			clusters = append(clusters, cur)
		}
		cur = markCluster{yEnd: -10}
	}

	for y := y0; y < y1; y++ {
		off := y * img.Stride
		var dark, white int
		for x := x0; x < x1; x++ {
			p := off + x*4
			luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			if luma <= 55 {
				dark++
			} else if luma >= 180 {
				white++
			}
		}
		if dark >= 20 && white >= 8 {
			if cur.rows > 0 && y-cur.yEnd > 2 {
				flush()
			}
			if cur.rows == 0 {
				cur.yStart = y
			}
			cur.yEnd = y
			cur.sumY += float64(y)
			cur.rows++
			cur.score += dark + white*2
			if barX1 > barX0 {
				neutral := 0
				for bx := barX0; bx < barX1; bx++ {
					bp := off + bx*4
					r, g, bl := int(img.Pix[bp]), int(img.Pix[bp+1]), int(img.Pix[bp+2])
					mx, mn := max(r, max(g, bl)), min(r, min(g, bl))
					if mx >= 38 && mx <= 190 && mx-mn <= 22 {
						neutral++
					}
				}
				if neutral*2 >= barX1-barX0 {
					cur.barTickHits++
				}
			}
		}
	}
	flush()
	if len(clusters) == 0 {
		return 0, false
	}
	best := clusters[0]
	bestRank := best.score + best.barTickHits*600
	for _, cl := range clusters[1:] {
		rank := cl.score + cl.barTickHits*600
		if rank > bestRank {
			best = cl
			bestRank = rank
		}
	}
	return best.sumY / float64(best.rows), true
}

// DetectHeatFillTopY 从竖槽底部 y=524 向上追踪连续蓄力前沿 Y（兼容暖黄/奶金与红色蓄力条），
// 彻底免疫顶部背景红光、过热提示或竖槽灰白刻度线造成的提前误松手。
func DetectHeatFillTopY(img *image.RGBA, lay UILayout) (topY, ratio float64, ok bool) {
	if img == nil {
		return 0, 0, false
	}
	b := img.Bounds()
	x0 := max(lay.Match.QTE.Heat.BarXSlice[0], 0)
	x1 := min(lay.Match.QTE.Heat.BarXSlice[1], b.Dx())
	y0, y1 := max(185, 0), min(525, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0, 0, false
	}
	redMin := uint8(lay.Match.QTE.Heat.ReleaseRedMin)
	width := x1 - x0
	isFillRow := func(y int, allowMeniscus bool) bool {
		off := y * img.Stride
		hit := 0
		for x := x0; x < x1; x++ {
			p := off + x*4
			r, g, bl := img.Pix[p], img.Pix[p+1], img.Pix[p+2]
			if isHeatFillPixel(r, g, bl, redMin) || (allowMeniscus && isHeatMeniscusPixel(r, g, bl)) {
				hit++
			}
		}
		return hit*5 >= width*2
	}

	// 蓄力条必须从竖槽底部附近（y ∈ [490, y1-1]）连续升起，排除顶部散落暖色噪点。
	anchorBottom := -1
	anchorFloor := max(y1-35, y0)
	for y := y1 - 1; y >= anchorFloor; y-- {
		if isFillRow(y, false) {
			anchorBottom = y
			break
		}
	}
	if anchorBottom < 0 {
		return 0, 0, false
	}
	highest := anchorBottom
	filledRows := 0
	gap := 0
	for y := anchorBottom; y >= y0; y-- {
		if isFillRow(y, filledRows >= 2) {
			highest = y
			filledRows++
			gap = 0
		} else {
			gap++
			if gap >= 3 {
				break
			}
		}
	}
	if filledRows < 3 {
		return 0, 0, false
	}
	return float64(highest), float64(y1-highest) / float64(y1-y0), true
}

// PlanHeatRelease 基于当前蓄力前沿 Y、实时上升速度（px/s）与截屏/松键延迟预测精确松手时机：
// 若已到达或越过目标中心则返回立即松手；若距目标不足 1 帧采样周期则返回精确亚帧等待时长以命中目标带中心。
func PlanHeatRelease(curTopY, goalY, velPxPerSec, captureDurS float64) (releaseNow bool, subFrameWait time.Duration) {
	vel := min(max(velPxPerSec, 120.0), 420.0)
	// 有效提前量 = 半帧截屏耗时 + KeyUp IPC/系统消息与游戏帧锁存延迟 (~25ms)。
	leadS := max(captureDurS, 0.015)*0.5 + 0.025
	predictedTopY := curTopY - vel*leadS
	distPx := predictedTopY - goalY
	if distPx <= 1.0 {
		return true, 0
	}
	remS := distPx / vel
	frameBudgetS := max(captureDurS*1.15, 0.055)
	if remS <= frameBudgetS {
		return true, time.Duration(remS * float64(time.Second))
	}
	return false, 0
}

func trackHeatRise(
	img *image.RGBA,
	lay UILayout,
	capDur time.Duration,
	now time.Time,
	goalY float64,
	hasGoal bool,
	prevTopY *float64,
	prevTime *time.Time,
	hasPrev *bool,
	vel *float64,
) (done bool, subWait time.Duration, topY, fillRatio float64) {
	topY, fillRatio, okTop := DetectHeatFillTopY(img, lay)
	if !hasGoal {
		d, r := ShouldReleaseHeat(img, lay, goalY, false)
		return d, 0, topY, r
	}
	if !okTop {
		return false, 0, 0, 0
	}
	if *hasPrev {
		dtS := now.Sub(*prevTime).Seconds()
		dy := *prevTopY - topY
		if dy >= 2.0 && dtS >= 0.015 && dtS <= 0.25 {
			inst := min(max(dy/dtS, 120.0), 420.0)
			*vel = 0.45*(*vel) + 0.55*inst
		}
	}
	*prevTopY = topY
	*prevTime = now
	*hasPrev = true
	release, wait := PlanHeatRelease(topY, goalY, *vel, capDur.Seconds())
	return release, wait, topY, fillRatio
}

// ShouldReleaseHeat 判断火候蓄力前沿是否已升至「精确火候」释放区（考虑松手延迟提前 leadPx）。
func ShouldReleaseHeat(img *image.RGBA, lay UILayout, goalY float64, hasGoal bool) (bool, float64) {
	topY, fillRatio, okTop := DetectHeatFillTopY(img, lay)
	if hasGoal {
		if !okTop {
			return false, 0
		}
		leadPx := 12.0
		if len(lay.Match.QTE.Heat.ReleaseYOffsets) > 0 && lay.Match.QTE.Heat.ReleaseYOffsets[0] > 0 {
			leadPx = float64(lay.Match.QTE.Heat.ReleaseYOffsets[0])
		}
		return topY <= goalY+leadPx, fillRatio
	}
	if okTop {
		return fillRatio >= lay.Match.QTE.Heat.ReleaseRatioMin, fillRatio
	}
	ratio := MeasureHeatRedRatio(img, lay)
	return ratio >= lay.Match.QTE.Heat.ReleaseRatioMin, ratio
}

// MeasureHeatFillRatio 返回自底向上连续火候蓄力条高度占比。
func MeasureHeatFillRatio(img *image.RGBA, lay UILayout) float64 {
	_, ratio, ok := DetectHeatFillTopY(img, lay)
	if !ok {
		return 0
	}
	return ratio
}

// MeasureHeatRedRatio measures the fraction of vertical pixels in heat.bar_x_slice exceeding release_red_min.
func MeasureHeatRedRatio(img *image.RGBA, lay UILayout) float64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	x0 := max(lay.Match.QTE.Heat.BarXSlice[0], 0)
	x1 := min(lay.Match.QTE.Heat.BarXSlice[1], b.Dx())
	y0 := max(185, 0)
	y1 := min(525, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	redMin := uint8(lay.Match.QTE.Heat.ReleaseRedMin)
	var redCnt, total int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= redMin && img.Pix[p] > img.Pix[p+1]+35 {
				redCnt++
			}
			total++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(redCnt) / float64(total)
}

// DetectFoamGoldBandCenter 在 foam.bar_roi 竖条内定位奶泡 QTE 金色目标带中点 Y，
// 同时过滤左侧宽幅奶金弹窗确认钮（x=730..820 横向大面积高亮）与无暗底竖槽的背景误检。
func DetectFoamGoldBandCenter(img *image.RGBA, lay UILayout) (float64, bool) {
	if img == nil {
		return 0, false
	}
	f := lay.Match.QTE.Foam
	roi := contract.RectFromArray(f.BarROI)
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0, false
	}
	var sumY float64
	var rows, darkTrackRows int
	maxGoldY := -1
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		goldInRow, darkInRow := 0, 0
		for x := x0; x < x1; x++ {
			p := off + x*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			if r >= f.GoldRMin && g >= f.GoldGMin && bl <= f.GoldBMax && r > bl+25 {
				goldInRow++
			}
			if (299*r+587*g+114*bl)/1000 <= 70 {
				darkInRow++
			}
		}
		if darkInRow*2 >= (x1 - x0) {
			darkTrackRows++
		}
		if goldInRow*2 >= (x1-x0) && !isWideModalButtonRow(img, y, x0) {
			sumY += float64(y)
			rows++
			maxGoldY = y
		}
	}
	if rows < f.GoldBandMinPx || rows > f.GoldBandMaxPx || darkTrackRows < 60 {
		return 0, false
	}
	// 若金带紧贴竖槽最底端且右侧存在「精确火候」标，实为火候蓄力条起升而非奶泡悬浮目标带。
	if maxGoldY >= y1-10 {
		if _, isHeat := DetectHeatMarkY(img, lay); isHeat {
			return 0, false
		}
	}
	return sumY / float64(rows), true
}

func isWideModalButtonRow(img *image.RGBA, y, barX0 int) bool {
	lx0 := max(barX0-125, 0)
	lx1 := max(barX0-35, lx0)
	if lx1 <= lx0 {
		return false
	}
	off := y * img.Stride
	warm, total := 0, 0
	for x := lx0; x < lx1; x += 2 {
		p := off + x*4
		r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
		if r >= 175 && g >= 145 && bl <= 205 && r > bl+15 {
			warm++
		}
		total++
	}
	return total > 0 && warm*2 >= total
}

// DetectFoamArrowY estimates the moving indicator arrow Y in foam.arrow_search_roi by brightest horizontal row.
func DetectFoamArrowY(img *image.RGBA, lay UILayout) (float64, bool) {
	if img == nil {
		return 0, false
	}
	roi := contract.RectFromArray(lay.Match.QTE.Foam.ArrowSearchROI)
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0, false
	}
	bestY := -1
	bestBright := 0
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		bright := 0
		for x := x0; x < x1; x++ {
			p := off + x*4
			luma := (int(img.Pix[p]) + int(img.Pix[p+1]) + int(img.Pix[p+2])) / 3
			if luma >= 210 {
				bright++
			}
		}
		if bright > bestBright {
			bestBright = bright
			bestY = y
		}
	}
	if bestBright < 5 {
		return 0, false
	}
	return float64(bestY), true
}

// ShouldTriggerFoamSpace predicts next-frame arrow position with clipped velocity lead.
func ShouldTriggerFoamSpace(goldY, curArrowY, prevArrowY float64, hasPrev bool, lay UILayout) bool {
	f := lay.Match.QTE.Foam
	vel := 0.0
	if hasPrev {
		vel = curArrowY - prevArrowY
		if vel > f.SpeedClipPx {
			vel = f.SpeedClipPx
		} else if vel < -f.SpeedClipPx {
			vel = -f.SpeedClipPx
		}
	}
	predicted := curArrowY + vel*f.LeadFactor
	return math.Abs(predicted-goldY) <= f.TriggerTolerancePx
}

func hasRedSettlementCost(img *image.RGBA, lay UILayout) bool {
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

// MatchAction implements Coffeehouse_MatchLoop CustomAction.
type MatchAction struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream
	bus   *platform.InputBus
}

func NewMatchAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus) *MatchAction {
	return &MatchAction{cfg: cfg, paths: paths, diag: diag, bus: bus}
}

var _ maa.CustomActionRunner = (*MatchAction)(nil)

type matchOrderState struct {
	beanSlot       int
	cupSlot        int
	step1Templates []CachedTileTemplate
	step2Templates []CachedTileTemplate
	queuedNext     QueuedOrderHint
	orderSpan      *platform.PerfSpan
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

func (a *MatchAction) Run(ctx *maa.Context, arg *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	params := DefaultSessionParams()
	if arg != nil {
		_ = sess.DecodeActionParams(arg, &params)
	}
	if params.DryRun {
		return true
	}
	lay, err := LoadLayout(a.paths.DataPath())
	if err != nil {
		a.diag.Emit("coffeehouse", "layout_error", map[string]any{"err": err.Error()})
		return false
	}

	if params.FreeTimeRefill == "" {
		params.FreeTimeRefill = "none"
	}
	if params.SpendRemaining {
		params.ClaimRewards = true
	}
	runsTarget := max(params.Runs, 1)
	a.diag.Emit("coffeehouse", "match_started", map[string]any{
		"mode":             params.Mode,
		"stage_index":      params.StageIndex,
		"runs_target":      runsTarget,
		"claim_rewards":    params.ClaimRewards,
		"free_time_refill": params.FreeTimeRefill,
	})
	completed := 0
	settlementPending := false
	lastBalance := -1
	enteredMatch := false
	refillExhausted := false
	refillCancels := 0
	lastLoggedState := State("")
	prevStep := StateUnknown
	unknownStreak := 0
	lobbyRetries := 0
	stepTileClicks := 0
	nextWaitStreak := 0
	emptyWaitStreak := 0
	ord := &matchOrderState{beanSlot: 0, cupSlot: -1}
	deadline := time.Now().Add(220 * time.Second)
	var prevFoamY float64
	var hasPrevFoam bool

	defer func() {
		if ord.orderSpan != nil {
			ord.orderSpan.End("aborted")
			ord.orderSpan = nil
		}
	}()

	for time.Now().Before(deadline) {
		if sess.Stopping() {
			return true
		}
		frameSpan := platform.StartPerfSpan(a.diag, "coffee.frame")
		capStart := time.Now()
		img, capErr := sess.Capture()
		frameSpan.AddCapture(time.Since(capStart))
		if capErr != nil {
			frameSpan.End("capture_error")
			return false
		}
		st := ClassifyState(img, lay)
		if st != lastLoggedState {
			a.diag.Emit("coffeehouse", "state_changed", map[string]any{
				"from":          lastLoggedState,
				"to":            st,
				"completed":     completed,
				"entered_match": enteredMatch,
			})
			lastLoggedState = st
		}
		switch st {
		case StateLobbyDaily, StateLobbyPeak:
			if settlementPending {
				completed++
				settlementPending = false
				deadline = time.Now().Add(220 * time.Second)
				if params.SpendRemaining {
					balance, known, _, _ := a.readLobbyFreeTimeAndCost(sess, img, lay, st == StateLobbyPeak)
					if !known || (lastBalance >= 0 && balance >= lastBalance) {
						a.diag.Emit("coffeehouse", "settlement_unconfirmed", map[string]any{"remaining": balance, "previous": lastBalance})
						frameSpan.End("settlement_unconfirmed")
						return false
					}
				}
			}
			hasPrevFoam = false
			prevStep = StateUnknown
			unknownStreak = 0
			*ord = matchOrderState{beanSlot: 0, cupSlot: -1}
			if refillExhausted {
				a.diag.Emit("coffeehouse", "stopped_insufficient_freetime", map[string]any{"completed": completed, "state": st})
				frameSpan.End("lobby_stopped_freetime")
				return true
			}
			if done, ok := a.handleLobbyState(sess, img, lay, st, params, completed, runsTarget, refillExhausted, &lobbyRetries, &lastBalance); done {
				frameSpan.End("lobby_done")
				return ok
			}
			frameSpan.End("lobby")

		case StateMatchStepBeans, StateMatchStepMix:
			hasPrevFoam = false
			enteredMatch = true
			unknownStreak = 0
			lobbyRetries = 0
			a.handleMatchStep(sess, img, lay, st, &prevStep, &stepTileClicks, &nextWaitStreak, &emptyWaitStreak, ord)
			frameSpan.End(string(st))

		case StateMatchQTEHeat:
			enteredMatch = true
			prevStep = StateUnknown
			unknownStreak = 0
			a.runHeatQTE(sess, img, lay)
			frameSpan.End("qte_heat")

		case StateMatchQTEFoam:
			enteredMatch = true
			prevStep = StateUnknown
			unknownStreak = 0
			goldY, okG := DetectFoamGoldBandCenter(img, lay)
			arrowY, okA := DetectFoamArrowY(img, lay)
			if okG && okA && ShouldTriggerFoamSpace(goldY, arrowY, prevFoamY, hasPrevFoam, lay) {
				_ = a.bus.TapKey(sess, lay.Match.QTE.Foam.KeyVK, 40)
				a.diag.Emit("coffeehouse", "qte_foam_tap", map[string]any{
					"gold_y":  goldY,
					"arrow_y": arrowY,
				})
				hasPrevFoam = false
				_ = sess.SleepInterruptible(160 * time.Millisecond)
			} else {
				if okA {
					prevFoamY = arrowY
					hasPrevFoam = true
				}
				_ = sess.SleepInterruptible(18 * time.Millisecond)
			}
			frameSpan.End("qte_foam")

		case StateSettlementReward:
			a.handleSettlementReward(sess, img, lay, params, ord, &prevStep, &unknownStreak, &settlementPending, &refillExhausted, frameSpan)

		case StateRefillGuard:
			prevStep = StateUnknown
			unknownStreak = 0
			if a.handleRefillGuard(sess, img, lay, params.FreeTimeRefill) {
				refillExhausted = true
				refillCancels++
				frameSpan.End("refill_cancelled")
				if !enteredMatch || refillCancels >= 4 {
					return true
				}
				continue
			}
			frameSpan.End("refill_confirmed")

		case StateMatchEndConfirm:
			prevStep = StateUnknown
			unknownStreak = 0
			_ = a.bus.ClickRef(sess, 524, 428, contract.AnchorCenter, false)
			a.diag.Emit("coffeehouse", "exit_confirm_cancelled", map[string]any{"x": 524, "y": 428})
			_ = sess.SleepInterruptible(260 * time.Millisecond)
			frameSpan.End("exit_confirm_cancelled")

		default:
			prevStep = StateUnknown
			if a.handleUnknownState(sess, img, lay, enteredMatch, params, &settlementPending, &refillExhausted, &unknownStreak) {
				refillExhausted = true
				refillCancels++
				frameSpan.End("refill_cancelled")
				if !enteredMatch || refillCancels >= 2 {
					return true
				}
				continue
			}
			frameSpan.End("unknown")
		}
	}
	a.diag.Emit("coffeehouse", "runs_finished", map[string]any{"completed": completed, "target": runsTarget})
	return false
}

type settlementIntent string

const (
	settlementTriggerRefill settlementIntent = "trigger_refill"
	settlementClaim         settlementIntent = "claim"
	settlementSkip          settlementIntent = "skip"
	settlementWaitPending   settlementIntent = "wait_pending"
)

type settlementDecision struct {
	Intent               settlementIntent
	RedCost              bool
	ThreeButton          bool
	MarkPendingOnSuccess bool
	MarkRefillExhausted  bool
}

// planSettlementAction 统一收敛咖啡工坊结算页的补体、领奖、跳过与等待决策，
// 确保 spend_remaining 模式绝不触发自动补体，并保持 2 钮/3 钮与 OCR 兜底语义一致。
func planSettlementAction(params SessionParams, redCost, threeButton, pending, refillExhausted bool) settlementDecision {
	if pending {
		return settlementDecision{
			Intent:      settlementWaitPending,
			RedCost:     redCost,
			ThreeButton: threeButton,
		}
	}
	canTryRefill := !params.SpendRemaining && params.ClaimRewards && redCost && isScheduleItemPolicy(params.FreeTimeRefill) && !refillExhausted
	if canTryRefill {
		return settlementDecision{
			Intent:      settlementTriggerRefill,
			RedCost:     redCost,
			ThreeButton: threeButton,
		}
	}
	if params.ClaimRewards && !redCost {
		return settlementDecision{
			Intent:               settlementClaim,
			RedCost:              redCost,
			ThreeButton:          threeButton,
			MarkPendingOnSuccess: true,
		}
	}
	return settlementDecision{
		Intent:               settlementSkip,
		RedCost:              redCost,
		ThreeButton:          threeButton,
		MarkPendingOnSuccess: !params.ClaimRewards,
		MarkRefillExhausted:  redCost && params.ClaimRewards,
	}
}

func (a *MatchAction) applySettlementAction(
	sess *platform.Session,
	dec settlementDecision,
	claimClick func() (bool, error),
	skipClick func() (bool, error),
	pending *bool,
	refillExhausted *bool,
	claimWait, skipWait time.Duration,
) (handled bool, spanTag string) {
	switch dec.Intent {
	case settlementTriggerRefill:
		if clicked, _ := claimClick(); clicked {
			_ = sess.SleepInterruptible(900 * time.Millisecond)
			return true, "settlement_trigger_refill"
		}
		return false, "settlement_trigger_refill"
	case settlementClaim:
		if clicked, err := claimClick(); clicked {
			*pending = err == nil && dec.MarkPendingOnSuccess
			_ = sess.SleepInterruptible(claimWait)
			return true, "settlement"
		}
		return false, ""
	case settlementSkip:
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
	redCost := hasRedSettlementCost(img, lay)
	threeBtn := IsThreeButtonSettlement(img, lay)
	dec := planSettlementAction(params, redCost, threeBtn, *pending, *refillExhausted)
	if dec.Intent == settlementWaitPending {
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
		"can_try_refill":   dec.Intent == settlementTriggerRefill,
		"refill_exhausted": *refillExhausted,
	})
	clickLayoutBtn := func(key string) func() (bool, error) {
		return func() (bool, error) {
			pt, ok := buttonPoint(lay.Match.Buttons, key)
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
	holdPt, okBtn := buttonPoint(lay.Match.Buttons, "heat_hold_xy")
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

func (a *MatchAction) tryPreclickQueuedOrder(
	sess *platform.Session,
	img *image.RGBA,
	lay UILayout,
	stepTileClicks *int,
	ord *matchOrderState,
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
	a.diag.Emit("coffeehouse", "queued_order_preclick", map[string]any{
		"bean_idx":   hint.BeanIdx,
		"cup_idx":    hint.CupIdx,
		"bean_score": hint.BeanScore,
		"cup_score":  hint.CupScore,
		"strip_y":    hint.StripY,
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
	if st == StateMatchStepBeans && a.tryPreclickQueuedOrder(sess, img, lay, stepTileClicks, ord) {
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

var (
	rePillDigits = regexp.MustCompile(`\d+`)

	peakStartFallbackTerms = map[string][]string{
		"zh_cn": {"开始制作"},
		"en_us": {"Start Making", "Start Brewing"},
	}
	peakLockedFallbackTerms = map[string][]string{
		"zh_cn": {"需要通关经典模式"},
		"en_us": {"Clear Classic", "Complete Classic", "Classic Mode"},
	}
)

func coffeeTermsOrFallback(key string, fallback map[string][]string) map[string][]string {
	if terms := platform.LocaleTermsMap(key); len(terms) > 0 {
		return terms
	}
	return fallback
}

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
	for i := len(matches) - 1; i >= 0; i-- {
		v, err := strconv.Atoi(matches[i])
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
			if button, _, found := eng.MatchKeywords(img, roi, contract.AnchorRight, coffeeTermsOrFallback("coffeehouse.peak_start", peakStartFallbackTerms)); found {
				target := button.Box.Center()
				exact = &target
			}
			if exact == nil {
				if _, _, locked := eng.MatchKeywords(img, roi, contract.AnchorRight, coffeeTermsOrFallback("coffeehouse.peak_locked", peakLockedFallbackTerms)); locked && !params.SpendRemaining {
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

	cancelPt, okCancel := buttonPoint(lay.Match.Buttons, "refill_cancel")
	if !okCancel {
		cancelPt = contract.Point{X: 524, Y: 503}
	}
	cardPt, okCard := buttonPoint(lay.Match.Buttons, "refill_item_card")
	if !okCard {
		cardPt = contract.Point{X: 592, Y: 300}
	}
	confirmPt, okConfirm := buttonPoint(lay.Match.Buttons, "refill_confirm")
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
				exitPt, okExit := buttonPoint(lay.Match.Buttons, "failed_exit")
				if !okExit {
					exitPt = contract.Point{X: 468, Y: 652}
				}
				a.diag.Emit("coffeehouse", "unknown_recovery", map[string]any{"action": "exit_failed_modal", "x": exitPt.X, "y": exitPt.Y, "ocr": hdr})
				_ = a.bus.ClickRef(sess, exitPt.X, exitPt.Y, contract.AnchorCenter, false)
				_ = sess.SleepInterruptible(2500 * time.Millisecond)
				*unknownStreak = 0
				return false
			}
			// 结算页 OCR 兜底：复用 planSettlementAction/applySettlementAction 覆盖领奖前 2 钮/3 钮结算页，
			// 以及领奖后暗底双钮「退出 / 重新挑战」页。
			if _, isDone := eng.HasTerm(hdr, "coffeehouse.business_complete"); isDone {
				barROI := contract.Rect{X: 90, Y: 615, W: 1100, H: 95}
				redCost := hasRedSettlementCost(img, lay)
				skipLine, _, hasSkip := eng.MatchKeywords(img, barROI, contract.AnchorCenter, platform.LocaleTermsMap("coffeehouse.settlement_skip"))
				claimLine, _, hasClaim := eng.MatchKeywords(img, barROI, contract.AnchorCenter, platform.LocaleTermsMap("coffeehouse.settlement_claim"))
				dec := planSettlementAction(params, redCost, IsThreeButtonSettlement(img, lay), *pending, *refillExhausted)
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
				if dec.Intent == settlementTriggerRefill {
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
				if pt, ok := buttonPoint(lay.Match.Buttons, "rating_continue"); ok {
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

func buttonPoint(m map[string]any, key string) (contract.Point, bool) {
	raw, ok := m[key]
	if !ok {
		return contract.Point{}, false
	}
	arr, ok := raw.([]any)
	if !ok || len(arr) < 2 {
		return contract.Point{}, false
	}
	x, ok1 := arr[0].(float64)
	y, ok2 := arr[1].(float64)
	if !ok1 || !ok2 {
		return contract.Point{}, false
	}
	return contract.Point{X: int(math.Round(x)), Y: int(math.Round(y))}, true
}

// finishSpending 把玩家需要的结算摘要同时交给框架节点通知和诊断记录。
func (a *MatchAction) finishSpending(sess *platform.Session, completed, remaining, cost int) {
	a.diag.Emit("coffeehouse", "runs_finished", map[string]any{"completed": completed, "remaining": remaining, "next_cost": cost, "reason": "insufficient_freetime"})
	const node = "Coffeehouse_SpendingResult"
	msg := fmt.Sprintf("咖啡工坊完成 %d 局，剩余 %d 点空闲行程，下一局需 %d 点。", completed, remaining, cost)
	_, _ = sess.RunTask(node, map[string]any{node: map[string]any{"focus": map[string]any{"Node.Action.Succeeded": msg}}})
}
