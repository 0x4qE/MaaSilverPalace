package coffeehouse

import (
	"image"
	"math"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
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
