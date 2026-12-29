package vision

import (
	"image"
	"math"
	"slices"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// DoorwayCandidate 描述主角遮挡区外检测到的多线索开启门洞候选。
type DoorwayCandidate struct {
	CenterX    int
	CenterY    int
	Box        contract.Rect
	MistPixels int
	DarkRatio  float64
	Score      float64
}

// DetectDoorways 在主角遮挡区外结合暖金色门槛薄雾与门洞上方低饱和暗腔特征定位开启的 3D 房间门。
func DetectDoorways(img *image.RGBA, avatarMask contract.Rect) []DoorwayCandidate {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 160 || h < 120 {
		return nil
	}
	if avatarMask.Empty() {
		avatarMask = DefaultAvatarMask(w, h)
	}
	step := max(w/320, 2)
	y0, y1 := h*22/100, h*68/100
	xMin, xMax := w*12/100, w*95/100
	nCols := w/step + 1
	mistCols := make([]int, nCols)
	mistYSum := make([]int, nCols)

	for y := y0; y < y1; y += step {
		off := y * img.Stride
		for x := xMin; x < xMax; x += step {
			if avatarMask.Contains(x, y) {
				continue
			}
			p := off + x*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			if r >= 175 && g >= 135 && bl <= 135 && (r-bl) >= 55 && (g-bl) >= 32 {
				xi := x / step
				mistCols[xi]++
				mistYSum[xi] += y
			}
		}
	}

	var out []DoorwayCandidate
	var curPx, curXSum, curYSum, startXi, endXi int
	flush := func() {
		if curPx >= 6 && endXi >= startXi {
			cx := curXSum / curPx
			cy := curYSum / curPx
			bw := max((endXi-startXi+1)*step, w*36/1280)
			coreH := min(max(bw*2, h*80/720), h*240/720)
			coreBox := contract.Rect{
				X: max(cx-bw/2, 0),
				Y: max(cy-coreH, h*14/100),
				W: min(bw, w-max(cx-bw/2, 0)),
				H: max(cy-max(cy-coreH, h*14/100), 1),
			}
			darkRatio := measureDarkCoreRatio(img, coreBox, avatarMask, step)
			mistScore := min(float64(curPx)/36.0, 1.0)
			score := 0.50*mistScore + 0.50*darkRatio
			if curPx >= 10 || (curPx >= 6 && darkRatio >= 0.45) {
				out = append(out, DoorwayCandidate{
					CenterX:    cx,
					CenterY:    coreBox.Y + coreBox.H/2,
					Box:        coreBox,
					MistPixels: curPx,
					DarkRatio:  darkRatio,
					Score:      score,
				})
			}
		}
		curPx, curXSum, curYSum, startXi, endXi = 0, 0, 0, 0, 0
	}
	for xi, c := range mistCols {
		if c >= 1 {
			if curPx == 0 {
				startXi = xi
			}
			endXi = xi
			curPx += c
			curXSum += c * (xi * step)
			curYSum += mistYSum[xi]
		} else {
			flush()
		}
	}
	flush()
	slices.SortFunc(out, func(a, b DoorwayCandidate) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return 0
	})
	return out
}

func measureDarkCoreRatio(img *image.RGBA, box, avatarMask contract.Rect, step int) float64 {
	var dark, total int
	for y := box.Y; y < box.Bottom(); y += step {
		off := y * img.Stride
		for x := box.X; x < box.Right(); x += step {
			if avatarMask.Contains(x, y) {
				continue
			}
			p := off + x*4
			r, g, bl := img.Pix[p], img.Pix[p+1], img.Pix[p+2]
			_, sat, _ := RGBToHSV(r, g, bl)
			if int(g) < 92 || int(sat) < 42 {
				dark++
			}
			total++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(dark) / float64(total)
}

// MobiusBillboardCandidate 描述战后无 HUD 指示器时在 3D 场景中识别到的悬浮「∞」莫比乌斯环领奖信标。
type MobiusBillboardCandidate struct {
	Hit    bool
	Center contract.Point
	Box    contract.Rect
	Score  float64
}

// DetectMobiusRewardBillboard 基于冷白发光丝带、宽高比、空心双环填充率及中央交叉核高亮特征定位领奖信标。
func DetectMobiusRewardBillboard(img *image.RGBA, exclude []contract.Rect) MobiusBillboardCandidate {
	if img == nil {
		return MobiusBillboardCandidate{}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 160 || h < 120 {
		return MobiusBillboardCandidate{}
	}
	scale := max(float64(h)/720.0, 0.25)
	step := max(w/640, 1)
	gw, gh := (w+step-1)/step, (h+step-1)/step
	rawMask := buildMobiusCoolWhiteMask(img, exclude, step, gw, gh)
	dilated := dilateMask3x3(rawMask, gw, gh)

	best := MobiusBillboardCandidate{}
	for _, c := range ConnectedComponents8(dilated, gw, gh, 6) {
		cand := scoreMobiusComponent(rawMask, c.Box, gw, step, w, scale)
		if cand.Hit && cand.Score > best.Score {
			best = cand
		}
	}
	return best
}

func buildMobiusCoolWhiteMask(img *image.RGBA, exclude []contract.Rect, step, gw, gh int) []uint8 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rawMask := make([]uint8, gw*gh)
	yMin, yMax := h*10/100, h*74/100
	for gy := range gh {
		sy := gy * step
		if sy < yMin || sy >= yMax || sy >= h {
			continue
		}
		off := sy * img.Stride
		for gx := range gw {
			sx := gx * step
			if sx >= w || pointExcluded(sx, sy, exclude) {
				continue
			}
			p := off + sx*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			mx := max(r, max(g, bl))
			mn := min(r, min(g, bl))
			if mx >= 185 && mn >= 145 && bl >= r-10 && (mx-mn) <= 68 {
				rawMask[gy*gw+gx] = 1
			}
		}
	}
	return rawMask
}

func pointExcluded(x, y int, exclude []contract.Rect) bool {
	for _, ex := range exclude {
		if ex.Contains(x, y) {
			return true
		}
	}
	return false
}

// dilateMask3x3 用 1 格 3x3 膨胀桥接穿过丝带的细立柱或光柱遮挡。
func dilateMask3x3(src []uint8, gw, gh int) []uint8 {
	out := make([]uint8, gw*gh)
	for gy := range gh {
		for gx := range gw {
			if src[gy*gw+gx] == 0 {
				continue
			}
			y0, y1 := max(gy-1, 0), min(gy+1, gh-1)
			x0, x1 := max(gx-1, 0), min(gx+1, gw-1)
			for ny := y0; ny <= y1; ny++ {
				for nx := x0; nx <= x1; nx++ {
					out[ny*gw+nx] = 1
				}
			}
		}
	}
	return out
}

func maskRegionDensity(mask []uint8, gw, minGX, maxGX, minGY, maxGY int, x0f, x1f, y0f, y1f float64) (float64, int) {
	gridW, gridH := maxGX-minGX+1, maxGY-minGY+1
	rx0 := max(minGX+int(math.Floor(x0f*float64(gridW))), minGX)
	rx1 := min(minGX+int(math.Ceil(x1f*float64(gridW))), maxGX+1)
	ry0 := max(minGY+int(math.Floor(y0f*float64(gridH))), minGY)
	ry1 := min(minGY+int(math.Ceil(y1f*float64(gridH))), maxGY+1)
	if rx1 <= rx0 || ry1 <= ry0 {
		return 0, 0
	}
	hits, tot := 0, 0
	for gy := ry0; gy < ry1; gy++ {
		for gx := rx0; gx < rx1; gx++ {
			if mask[gy*gw+gx] != 0 {
				hits++
			}
			tot++
		}
	}
	return float64(hits) / float64(tot), hits
}

func scoreMobiusComponent(rawMask []uint8, box contract.Rect, gw, step, imgW int, scale float64) MobiusBillboardCandidate {
	minGX, maxGX, minGY, maxGY, rawCnt := gw, -1, box.Bottom(), -1, 0
	for gy := box.Y; gy < box.Bottom(); gy++ {
		for gx := box.X; gx < box.Right(); gx++ {
			if rawMask[gy*gw+gx] == 0 {
				continue
			}
			rawCnt++
			minGX, maxGX = min(minGX, gx), max(maxGX, gx)
			minGY, maxGY = min(minGY, gy), max(maxGY, gy)
		}
	}
	if rawCnt < 10 || maxGX <= minGX || maxGY <= minGY {
		return MobiusBillboardCandidate{}
	}
	gridW, gridH := maxGX-minGX+1, maxGY-minGY+1
	boxW, boxH := gridW*step, gridH*step
	if float64(boxW) < 32*scale || float64(boxW) > 680*scale || float64(boxH) < 6*scale || float64(boxH) > 220*scale {
		return MobiusBillboardCandidate{}
	}
	aspect := float64(boxW) / float64(boxH)
	fill := float64(rawCnt) / float64(gridW*gridH)
	if aspect < 2.0 || aspect > 7.5 || fill < 0.12 || fill > 0.62 {
		return MobiusBillboardCandidate{}
	}

	centerFill, centerHits := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.38, 0.62, 0.20, 0.80)
	leftEye, _ := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.16, 0.36, 0.30, 0.70)
	rightEye, _ := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.64, 0.84, 0.30, 0.70)
	_, leftWing := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.0, 0.24, 0.0, 1.0)
	_, rightWing := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.76, 1.0, 0.0, 1.0)
	_, topBand := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.0, 1.0, 0.0, 0.42)
	_, botBand := maskRegionDensity(rawMask, gw, minGX, maxGX, minGY, maxGY, 0.0, 1.0, 0.58, 1.0)
	avgEye := 0.5 * (leftEye + rightEye)
	minWing, minBand := 3, 4
	if gridH <= 6 {
		minWing, minBand = 2, 3
	}
	if centerHits < 3 || centerFill < 0.18 || leftWing < minWing || rightWing < minWing || topBand < minBand || botBand < minBand ||
		avgEye > 0.48 || (leftEye >= centerFill*0.90 && rightEye >= centerFill*0.90) {
		return MobiusBillboardCandidate{}
	}

	aspectScore := max(0.0, 1.0-math.Abs(aspect-4.5)/3.2)
	fillScore := max(0.0, 1.0-math.Abs(fill-0.29)/0.25)
	contrastScore := min(max(centerFill-avgEye, 0.0)*2.0, 1.0)
	rect := contract.Rect{
		X: minGX * step,
		Y: minGY * step,
		W: min(boxW, imgW-minGX*step),
		H: boxH,
	}
	return MobiusBillboardCandidate{
		Hit:    true,
		Center: rect.Center(),
		Box:    rect,
		Score:  0.35*aspectScore + 0.30*fillScore + 0.35*contrastScore,
	}
}
