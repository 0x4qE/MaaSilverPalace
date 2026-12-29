package scarletgambit

import (
	"image"
	"math"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// DetectWhiteCardSpans 在手牌扫描带内按纸白像素连续区间切分每张手牌的水平范围。
func DetectWhiteCardSpans(img *image.RGBA, band contract.Rect, whiteMin uint8, maxCards, expectedCount int, cardW float64) [][2]int {
	if img == nil || band.W <= 0 || band.H <= 0 {
		return nil
	}
	if cardW <= 0 {
		cardW = 74.0
	}
	b := img.Bounds()
	x0, y0 := max(band.X, 0), max(band.Y, 0)
	x1, y1 := min(band.X+band.W, b.Dx()), min(band.Y+band.H, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return nil
	}
	colHits := make([]int, x1-x0)
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= whiteMin && img.Pix[p+1] >= whiteMin && img.Pix[p+2] >= whiteMin {
				colHits[x-x0]++
			}
		}
	}
	minColPx := max((y1-y0)/5, 12)
	var raw [][2]int
	inRun := false
	start := 0
	gap := 0
	for i, hits := range colHits {
		if hits >= minColPx {
			if !inRun {
				inRun = true
				start = x0 + i
			}
			gap = 0
		} else if inRun {
			gap++
			if gap >= 5 {
				end := x0 + i - gap + 1
				if end-start >= 26 {
					raw = append(raw, [2]int{start, end})
				}
				inRun = false
			}
		}
	}
	if inRun {
		end := x1 - gap
		if end-start >= 26 {
			raw = append(raw, [2]int{start, end})
		}
	}
	mergedThreshold := int(math.Round(cardW * 1.45))
	singles := 0
	mergedCount := 0
	for _, seg := range raw {
		if seg[1]-seg[0] > mergedThreshold {
			mergedCount++
		} else {
			singles++
		}
	}
	var spans [][2]int
	for _, seg := range raw {
		segW := seg[1] - seg[0]
		if segW > mergedThreshold {
			n := max(int(math.Round(float64(segW)/cardW)), 2)
			// 优先采用手牌底部数量（如 9/9、10/10）结合叠牌几何步长 (segW-cardW)/(n-1)，
			// 同时通过步长合理范围 [36, cardW*1.25] 过滤发牌中途尚未落齐的半幅残影。
			if mergedCount == 1 && expectedCount > singles && expectedCount <= maxCards {
				candN := expectedCount - singles
				if candN >= 2 {
					candStep := (float64(segW) - cardW) / float64(candN-1)
					if candStep >= 36.0 && candStep <= cardW*1.25 {
						n = candN
					}
				}
			}
			if float64(segW) <= float64(n)*cardW {
				step := max(float64(segW)-cardW, 0) / float64(n-1)
				for i := range n {
					sx := seg[0] + int(math.Round(float64(i)*step))
					ex := seg[1]
					if i < n-1 {
						ex = seg[0] + int(math.Round(float64(i+1)*step))
					}
					spans = append(spans, [2]int{sx, ex})
				}
			} else {
				for i := range n {
					sx := seg[0] + i*segW/n
					ex := seg[0] + (i+1)*segW/n
					spans = append(spans, [2]int{sx, ex})
				}
			}
		} else {
			spans = append(spans, seg)
		}
		if len(spans) >= maxCards {
			spans = spans[:maxCards]
			break
		}
	}
	return spans
}

func parseRankString(raw string) int {
	up := strings.ToUpper(strings.TrimSpace(raw))
	switch {
	case strings.Contains(up, "10"):
		return 10
	case strings.Contains(up, "A"):
		return 14
	case strings.Contains(up, "K"):
		return 13
	case strings.Contains(up, "Q"):
		return 12
	case strings.Contains(up, "J"):
		return 11
	}
	for r := 9; r >= 2; r-- {
		if strings.Contains(up, strconv.Itoa(r)) {
			return r
		}
	}
	return 0
}

func parseRankText(eng *vision.Engine, img *image.RGBA, roi contract.Rect) int {
	txt, _ := eng.OCRText(img, roi, contract.AnchorCenter, true)
	if r := parseRankString(txt); r > 0 {
		return r
	}
	// Single-card glyph OCR fallback for common font confusions (0/O -> Q, I/L -> J, T -> 10).
	// Never fabricate a default rank like 8: return 0 so waitForSettledHand retries cleanly.
	up := strings.ToUpper(strings.TrimSpace(txt))
	switch up {
	case "0", "O", "D":
		return 12
	case "I", "L", "|":
		return 11
	case "T":
		return 10
	default:
		return 0
	}
}

func classifySuitRGB(img *image.RGBA, roi contract.Rect, protos map[Suit][3]float64) Suit {
	if img == nil || len(protos) == 0 {
		return SuitMoon
	}
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.X+roi.W, b.Dx()), min(roi.Y+roi.H, b.Dy())
	var sumR, sumG, sumB float64
	var cnt int
	var vMoon, vRose, vSnow, vFeather int
	// OpenCV-style HSV hue voting (H in 0..179, S/V in 0..255), with RGB prototype fallback.
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			mx, mn := max(r, max(g, bl)), min(r, min(g, bl))
			chroma := mx - mn
			if chroma > 22 && (r+g+bl)/3 < 230 {
				sumR, sumG, sumB, cnt = sumR+float64(r), sumG+float64(g), sumB+float64(bl), cnt+1
			}
			if mx >= 60 && chroma > 0 && (chroma*255)/mx >= 65 {
				var h float64
				switch mx {
				case r:
					h = 30.0 * float64(g-bl) / float64(chroma)
					if h < 0 {
						h += 180.0
					}
				case g:
					h = 60.0 + 30.0*float64(bl-r)/float64(chroma)
				default:
					h = 120.0 + 30.0*float64(r-g)/float64(chroma)
				}
				switch {
				case h < 9 || h >= 162:
					vRose++
				case h >= 12 && h <= 34:
					vMoon++
				case h >= 40 && h <= 92:
					vFeather++
				case h >= 94 && h <= 136:
					vSnow++
				}
			}
		}
	}
	hsvTotal := vMoon + vRose + vSnow + vFeather
	if hsvTotal >= 20 {
		votes := [4]struct {
			s Suit
			v int
		}{{SuitMoon, vMoon}, {SuitRose, vRose}, {SuitFeather, vFeather}, {SuitSnowflake, vSnow}}
		best := votes[0]
		for _, cand := range votes[1:] {
			if cand.v > best.v {
				best = cand
			}
		}
		if float64(best.v)/float64(hsvTotal) >= 0.55 {
			return best.s
		}
	}
	if cnt == 0 {
		return SuitMoon
	}
	mr, mg, mb := sumR/float64(cnt), sumG/float64(cnt), sumB/float64(cnt)
	bestSuit := SuitMoon
	bestDist := 1e18
	for s, proto := range protos {
		dr, dg, db := mr-proto[0], mg-proto[1], mb-proto[2]
		d := dr*dr + dg*dg + db*db
		if d < bestDist {
			bestDist = d
			bestSuit = s
		}
	}
	return bestSuit
}

// IsCardLifted 判断手牌上方抬起区域是否呈现中性纸白特征，用于检测选中抬起状态。
func IsCardLifted(img *image.RGBA, x0, w int, liftY [2]int, whiteMin uint8) bool {
	// 抬起手牌顶部在 [y0+8..y1] 呈 >85% 中性纸白，对手袖口/高光通常 <5%。
	if img == nil {
		return false
	}
	b := img.Bounds()
	rx0 := max(x0+10, 0)
	ry0 := max(liftY[0]+8, 0)
	rx1 := min(x0+max(w-10, 20), b.Dx())
	ry1 := min(max(liftY[1], ry0+8), b.Dy())
	if rx1 <= rx0 || ry1 <= ry0 {
		return false
	}
	var hit, total int
	for y := ry0; y < ry1; y++ {
		off := y * img.Stride
		for x := rx0; x < rx1; x++ {
			p := off + x*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			mx := max(r, max(g, bl))
			mn := min(r, min(g, bl))
			if mn >= int(whiteMin) && (mx-mn) <= 22 {
				hit++
			}
			total++
		}
	}
	return total > 0 && float64(hit)/float64(total) >= 0.45
}

func readRoundPair(eng *vision.Engine, img *image.RGBA, roi [4]int) (int, int) {
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false)
	if err != nil {
		return 1, 0
	}
	if m := reRoundPair.FindStringSubmatch(txt); len(m) == 3 {
		cur, e1 := strconv.Atoi(m[1])
		tot, e2 := strconv.Atoi(m[2])
		if e1 == nil && e2 == nil && cur >= 1 {
			return cur, tot
		}
	}
	if m := reFirstInt.FindString(txt); m != "" {
		if cur, err := strconv.Atoi(m); err == nil && cur >= 1 {
			return cur, 0
		}
	}
	return 1, 0
}

func readROIInt(eng *vision.Engine, img *image.RGBA, roi [4]int, fallback int) int {
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false)
	if err != nil {
		return fallback
	}
	m := reFirstInt.FindString(txt)
	if m == "" {
		return fallback
	}
	v, err := strconv.Atoi(m)
	if err != nil {
		return fallback
	}
	return v
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
