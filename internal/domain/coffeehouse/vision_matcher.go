package coffeehouse

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// （720p 第 1 关 Step 2 实测：bodyWhite ∈ [32..43]、ringBright ∈ [202..242]；未锁定格 ringBright >= 569）。
func IsTileLocked(img *image.RGBA, cx, cy int, _ UILayout) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(cx-26, 0), max(cy-26, 0)
	x1, y1 := min(cx+26, b.Dx()), min(cy+26, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	var bodyWhite, ringBright int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			R, G, B := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			mn := min(R, min(G, B))
			mx := max(R, max(G, B))
			if x >= cx-5 && x <= cx+5 && y >= cy-1 && y <= cy+7 {
				if mn >= 205 && mx-mn <= 25 {
					bodyWhite++
				}
			} else if x < cx-5 || x > cx+5 || y < cy-8 || y > cy+7 {
				l := (299*R + 587*G + 114*B) / 1000
				if l >= 120 {
					ringBright++
				}
			}
		}
	}
	return bodyWhite >= 24 && ringBright <= 360
}

func assignSlotWinners(slotScores [][]float64, slotOccupied []bool, tileCount, startSlot, primaryCount int, isMixStep bool) ([]float64, []int) {
	bestScore := make([]float64, tileCount)
	bestSlot := make([]int, tileCount)
	for i := range bestSlot {
		bestSlot[i] = -1
	}
	slotCount := len(slotScores)
	if !isMixStep {
		for idx := 0; idx < min(primaryCount, tileCount); idx++ {
			bestSlot[idx], bestScore[idx] = 0, slotScores[0][idx]
		}
		for s := 1; s < slotCount; s++ {
			if !slotOccupied[s] {
				continue
			}
			winIdx, winScore := -1, 0.0
			for idx := primaryCount; idx < tileCount; idx++ {
				if slotScores[s][idx] > winScore {
					winIdx, winScore = idx, slotScores[s][idx]
				}
			}
			if winIdx >= 0 && winScore > bestScore[winIdx] {
				bestScore[winIdx], bestSlot[winIdx] = winScore, s
			}
		}
		return bestScore, bestSlot
	}
	for s := startSlot; s < slotCount; s++ {
		if !slotOccupied[s] {
			continue
		}
		winIdx, winScore := -1, 0.0
		for idx := range tileCount {
			if slotScores[s][idx] > winScore {
				winIdx, winScore = idx, slotScores[s][idx]
			}
		}
		if winIdx >= 0 && winScore > bestScore[winIdx] {
			bestScore[winIdx], bestSlot[winIdx] = winScore, s
		}
	}
	return bestScore, bestSlot
}

func normalizeRGBVec(img *image.RGBA, w, h int) ([]float32, bool) {
	return normalizeRGBPatch(img, 0, 0, w, h)
}

func normalizeRGBPatch(img *image.RGBA, x0, y0, w, h int) ([]float32, bool) {
	dim := w * h * 3
	out := make([]float32, dim)
	cx := float64(w-1) * 0.5
	cy := float64(h-1) * 0.5
	radSq := (min(float64(w), float64(h)) * 0.46)
	radSq *= radSq
	var sum float64
	var active int
	activeMask := make([]bool, w*h)
	k := 0
	for y := range h {
		off := (y0 + y) * img.Stride
		dy := float64(y) - cy
		for x := range w {
			dx := float64(x) - cx
			if dx*dx+dy*dy <= radSq {
				p := off + (x0+x)*4
				r, g, b := float64(img.Pix[p]), float64(img.Pix[p+1]), float64(img.Pix[p+2])
				out[k] = float32(r)
				out[k+1] = float32(g)
				out[k+2] = float32(b)
				sum += r + g + b
				activeMask[y*w+x] = true
				active++
			}
			k += 3
		}
	}
	if active == 0 {
		return nil, false
	}
	mean := float32(sum / float64(active*3))
	var normSq float64
	k = 0
	for i := range w * h {
		if activeMask[i] {
			for c := range 3 {
				v := out[k+c] - mean
				out[k+c] = v
				normSq += float64(v * v)
			}
		}
		k += 3
	}
	if normSq < 1e-4 {
		return nil, false
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for i := range dim {
		out[i] *= inv
	}
	return out, true
}

func dotF32(a, b []float32) float32 {
	var sum float32
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// PlanTileClicks decides the next click while enforcing radio-group exclusivity:
//   - Step 1 (BEANS): Row 0 (beans 0..2) and Row 1 (cup sizes 3..5) are each single-select radio groups.
//   - Step 2 (MIX): Row 0 (base 0..2) are multi-select checkboxes; Row 1 (syrups 3..5) is a single-select
//     radio group (at most one winner -> prevents infinite ping-pong); Row 2 (snow-top 6) is optional.
func PlanTileClicks(tiles []TileObservation, lay UILayout, isMixStep bool) TileDecision {
	th := lay.Match.Thresholds
	cols := max(lay.Match.TileGrid.Cols, 3)
	primaryCount := lay.Match.TileGrid.BeansPrimaryCount

	if !isMixStep && len(tiles) >= primaryCount {
		bestPrimary := bestInRange(tiles, 0, primaryCount)
		hasConfidentBean := bestPrimary >= 0 && tiles[bestPrimary].Score >= th.BeansPrimary
		if hasConfidentBean {
			for i := range primaryCount {
				if i != bestPrimary && tiles[i].Selected {
					return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
				}
			}
			if !tiles[bestPrimary].Selected {
				return TileDecision{Kind: DecisionClickTile, TileIndex: bestPrimary, ClickXY: tiles[bestPrimary].Center, Score: tiles[bestPrimary].Score}
			}
		}
		// 第 2 排杯型（3..5）互斥单选：仅在当前单已命中有效咖啡豆时执行取消误选，防止 2->1 动画过渡期间误撤回预选豆子/杯型。
		bestCup := bestInRange(tiles, primaryCount, len(tiles))
		if bestCup >= 0 && tiles[bestCup].Score >= th.BeansSecondary {
			if !tiles[bestCup].Selected {
				return TileDecision{Kind: DecisionClickTile, TileIndex: bestCup, ClickXY: tiles[bestCup].Center, Score: tiles[bestCup].Score}
			}
		} else if hasConfidentBean {
			for i := primaryCount; i < len(tiles); i++ {
				if tiles[i].Selected {
					return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
				}
			}
		}
	} else {
		// 第 1 排（基础配料：牛奶/冰块/热水）：多选复选框；优先取消因干扰误选的非目标格，再补选缺失配料。
		row1Start := min(cols, len(tiles))
		for i := range row1Start {
			if tiles[i].Selected && tiles[i].Score < th.MixItem*0.80 {
				return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
			}
		}
		for i := range row1Start {
			if tiles[i].Score >= th.MixItem && !tiles[i].Selected {
				return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
			}
		}
		// 第 2 排（糖浆：香草/榛果/焦糖）：互斥单选，仅点选最高分达标糖浆（自动切换选中项，避免反复横跳）。
		row2Start := min(cols*2, len(tiles))
		if bestSyrup := bestInRange(tiles, row1Start, row2Start); bestSyrup >= 0 &&
			tiles[bestSyrup].Score >= th.MixItem && !tiles[bestSyrup].Selected {
			return TileDecision{Kind: DecisionClickTile, TileIndex: bestSyrup, ClickXY: tiles[bestSyrup].Center, Score: tiles[bestSyrup].Score}
		}
		// 第 3 排（雪顶）：可选配料，先取消误选再补选。
		for i := row2Start; i < len(tiles); i++ {
			if tiles[i].Selected && tiles[i].Score < th.MixItem*0.80 {
				return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
			}
		}
		for i := row2Start; i < len(tiles); i++ {
			if tiles[i].Score >= th.MixItem && !tiles[i].Selected {
				return TileDecision{Kind: DecisionClickTile, TileIndex: i, ClickXY: tiles[i].Center, Score: tiles[i].Score}
			}
		}
	}

	nxt := lay.Match.NextButton.ClickXY
	return TileDecision{
		Kind:      DecisionServeNext,
		TileIndex: -1,
		ClickXY:   contract.Point{X: nxt[0], Y: nxt[1]},
	}
}

func bestInRange(tiles []TileObservation, lo, hi int) int {
	lo, hi = max(lo, 0), min(hi, len(tiles))
	bestIdx, bestScore := -1, -1.0
	for i := lo; i < hi; i++ {
		if tiles[i].Score > bestScore {
			bestScore, bestIdx = tiles[i].Score, i
		}
	}
	return bestIdx
}

func maxRow2LabelLuma(img *image.RGBA, base contract.Rect) float64 {
	best := vision.MeanLuma(img, base)
	for _, dy := range []int{-6, 6, 12, 18} {
		r := contract.Rect{X: base.X, Y: max(base.Y+dy, 0), W: base.W, H: base.H}
		if m := vision.MeanLuma(img, r); m > best {
			best = m
		}
	}
	return best
}

func isOrderSlotOccupied(img *image.RGBA, roi contract.Rect) bool {
	if img == nil || roi.Empty() {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	var sumL, sumL2 float64
	var bright, n int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			l := (299*float64(img.Pix[p]) + 587*float64(img.Pix[p+1]) + 114*float64(img.Pix[p+2])) / 1000.0
			sumL += l
			sumL2 += l * l
			if l >= 140.0 {
				bright++
			}
			n++
		}
	}
	if n == 0 {
		return false
	}
	mean := sumL / float64(n)
	std := math.Sqrt(max(sumL2/float64(n)-mean*mean, 0))
	return std >= 20.0 || bright >= 24
}

func tileHSVHist(img *image.RGBA, roi contract.Rect) ([]float64, float64) {
	hist := make([]float64, 18*8)
	if img == nil || roi.Empty() {
		return hist, 0
	}
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	var sumS float64
	var n int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			h, s, v := vision.RGBToHSV(img.Pix[p], img.Pix[p+1], img.Pix[p+2])
			sumS += float64(s)
			n++
			if s < 30 || v < 40 {
				continue
			}
			hb := min(int(h)*18/180, 17)
			sb := min(int(s)*8/256, 7)
			hist[hb*8+sb]++
		}
	}
	var normSq float64
	for _, v := range hist {
		normSq += v * v
	}
	if norm := math.Sqrt(normSq); norm > 1e-6 {
		for i := range hist {
			hist[i] /= norm
		}
	}
	return hist, sumS / float64(max(n, 1))
}

func cosineSim(a, b []float64) float64 {
	var sum float64
	for i := 0; i < len(a) && i < len(b); i++ {
		sum += a[i] * b[i]
	}
	return sum
}

// FuseNCCHSV 按饱和度门控融合 NCC 形状相似度与 HSV 色彩相似度。
func FuseNCCHSV(ncc, slotSat, tileSat, hsvSim, minSat float64) float64 {
	if slotSat >= minSat {
		if tileSat >= minSat {
			return 0.60*ncc + 0.40*hsvSim
		}
		if slotSat >= minSat*2.0 {
			return ncc * 0.70
		}
		return ncc
	}
	if tileSat >= minSat*2.0 {
		return ncc * 0.80
	}
	return ncc
}

func isTileSelected(img *image.RGBA, cx, cy int, lay UILayout) bool {
	sb := lay.Match.SelectedBadge
	bx := cx + sb.OffsetXY[0]
	by := cy + sb.OffsetXY[1]
	b := img.Bounds()
	var greenPx int
	for y := max(by-sb.HalfSize, 0); y <= min(by+sb.HalfSize, b.Dy()-1); y++ {
		off := y * img.Stride
		for x := max(bx-sb.HalfSize, 0); x <= min(bx+sb.HalfSize, b.Dx()-1); x++ {
			p := off + x*4
			if int(img.Pix[p+1]) > sb.GreenMin {
				greenPx++
			}
		}
	}
	return greenPx >= sb.MinPixels
}

func meanRGB(img *image.RGBA, roi contract.Rect) (float64, float64, float64) {
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0, 0, 0
	}
	var sumR, sumG, sumB float64
	var cnt int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			sumR += float64(img.Pix[p])
			sumG += float64(img.Pix[p+1])
			sumB += float64(img.Pix[p+2])
			cnt++
		}
	}
	d := float64(cnt)
	return sumR / d, sumG / d, sumB / d
}

func countGoldClaimPixels(img *image.RGBA, roi contract.Rect, bMin uint8) int {
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	var cnt int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= 180 && img.Pix[p+1] >= 165 && img.Pix[p+2] >= bMin {
				cnt++
			}
		}
	}
	return cnt
}
