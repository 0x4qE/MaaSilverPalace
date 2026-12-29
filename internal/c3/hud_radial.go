package c3

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// HasRadialWheel 检测左下角编队轮盘是否真实存在（兼容 1/2/3/4 人编队并过滤 2D 菜单与全屏过场）。
func (s *CombatHUDSensor) HasRadialWheel(img *image.RGBA, vp viewportMapper) bool {
	if !s.hasRadialCenterDark(img, vp) {
		return false
	}
	portraits, slot0Solo := s.inspectRadialSlots(img, vp)
	return portraits >= 2 || slot0Solo
}

func (s *CombatHUDSensor) hasRadialCenterDark(img *image.RGBA, vp viewportMapper) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	pt := contract.Point{X: 138, Y: 595}
	if vp != nil {
		pt = vp.MapPoint(pt, w, h, contract.AnchorLeft)
	}
	rad := max(int(math.Round(14.0*scale)), 4)
	step := max(int(math.Round(2.0*scale)), 1)
	r2Max := rad * rad
	var dark, total int
	for dy := -rad; dy <= rad; dy += step {
		sy := pt.Y + dy
		if sy < 0 || sy >= h {
			continue
		}
		off := sy * img.Stride
		for dx := -rad; dx <= rad; dx += step {
			if dx*dx+dy*dy > r2Max {
				continue
			}
			sx := pt.X + dx
			if sx < 0 || sx >= w {
				continue
			}
			total++
			p := off + sx*4
			luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			if luma <= 85 {
				dark++
			}
		}
	}
	return total > 0 && dark*100 >= total*60
}

func (s *CombatHUDSensor) inspectRadialSlots(img *image.RGBA, vp viewportMapper) (portraits int, slot0Solo bool) {
	if img == nil {
		return 0, false
	}
	slots := s.spec.RadialSlots
	if slots[0][0] == 0 && slots[0][1] == 0 {
		slots = [4][2]int{{130, 533}, {81, 608}, {151, 657}, {198, 592}}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	rad := max(int(math.Round(20.0*scale)), 6)
	step := max(int(math.Round(3.0*scale)), 1)
	r2Max := rad * rad
	haloMin := max(int(math.Round(120.0*scale*scale)), 60)
	for i, c := range slots {
		pt := contract.Point{X: c[0], Y: c[1]}
		if vp != nil {
			pt = vp.MapPoint(pt, w, h, contract.AnchorLeft)
		}
		var bright, total int
		for dy := -rad; dy <= rad; dy += step {
			sy := pt.Y + dy
			if sy < 0 || sy >= h {
				continue
			}
			off := sy * img.Stride
			for dx := -rad; dx <= rad; dx += step {
				if dx*dx+dy*dy > r2Max {
					continue
				}
				sx := pt.X + dx
				if sx < 0 || sx >= w {
					continue
				}
				total++
				p := off + sx*4
				luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
				if luma >= 130 {
					bright++
				}
			}
		}
		if total > 0 && bright*100 >= total*12 {
			portraits++
			if i == 0 && s.slotHaloBrightPixels(img, pt, scale) >= haloMin {
				slot0Solo = true
			}
		}
	}
	return portraits, slot0Solo
}

func (s *CombatHUDSensor) slotHaloBrightPixels(img *image.RGBA, pt contract.Point, scale float64) int {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rIn := 22.0 * scale
	rOut := 31.0 * scale
	rIn2, rOut2 := rIn*rIn, rOut*rOut
	rad := int(math.Ceil(rOut))
	var bright int
	for dy := -rad; dy <= rad; dy++ {
		sy := pt.Y + dy
		if sy < 0 || sy >= h {
			continue
		}
		dy2 := float64(dy * dy)
		off := sy * img.Stride
		for dx := -rad; dx <= rad; dx++ {
			d2 := float64(dx*dx) + dy2
			if d2 < rIn2 || d2 > rOut2 {
				continue
			}
			sx := pt.X + dx
			if sx < 0 || sx >= w {
				continue
			}
			p := off + sx*4
			luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			if luma >= 180 {
				bright++
			}
		}
	}
	return bright
}

// SampleMinimapBackground 采样左上小地图内环均值亮度与暗底像素占比，区分大世界地形与战斗暗底雷达。
func (s *CombatHUDSensor) SampleMinimapBackground(img *image.RGBA, vp viewportMapper) (meanV float64, darkPct int) {
	if img == nil {
		return 0, 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	center := contract.Point{X: s.minimapCenter[0], Y: s.minimapCenter[1]}
	if center.X == 0 && center.Y == 0 {
		center = contract.Point{X: 127, Y: 95}
	}
	if vp != nil {
		center = vp.MapPoint(center, w, h, s.minimapAnchor)
	}
	rIn := 18.0 * scale
	rOut := 50.0 * scale
	rIn2, rOut2 := rIn*rIn, rOut*rOut
	rad := int(math.Ceil(rOut))
	step := max(int(math.Round(2.0*scale)), 1)
	var sumV, dark, count int
	for dy := -rad; dy <= rad; dy += step {
		sy := center.Y + dy
		if sy < 0 || sy >= h {
			continue
		}
		dy2 := float64(dy * dy)
		off := sy * img.Stride
		for dx := -rad; dx <= rad; dx += step {
			d2 := float64(dx*dx) + dy2
			if d2 < rIn2 || d2 > rOut2 {
				continue
			}
			sx := center.X + dx
			if sx < 0 || sx >= w {
				continue
			}
			p := off + sx*4
			v := int(max(img.Pix[p], max(img.Pix[p+1], img.Pix[p+2])))
			sumV += v
			count++
			if v <= 60 {
				dark++
			}
		}
	}
	if count == 0 {
		return 0, 0
	}
	return float64(sumV) / float64(count), dark * 100 / count
}

func isOverworldMinimapStats(meanV float64, darkPct int) bool {
	return meanV >= 68.0 && darkPct <= 42
}

func isCombatRadarStats(meanV float64, darkPct int) bool {
	return meanV <= 62.0 && darkPct >= 60
}

func (s *CombatHUDSensor) minimapBezelEdgePct(img *image.RGBA, vp viewportMapper) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	center := contract.Point{X: s.minimapCenter[0], Y: s.minimapCenter[1]}
	if center.X == 0 && center.Y == 0 {
		center = contract.Point{X: 127, Y: 95}
	}
	if vp != nil {
		center = vp.MapPoint(center, w, h, s.minimapAnchor)
	}
	rRim := s.bezelRadius
	if rRim <= 0 {
		rRim = 55.7
	}
	rIn := (rRim - 4.0) * scale
	rMid := rRim * scale
	rOut := (rRim + 4.0) * scale
	var edges, total int
	for deg := 0; deg < 360; deg += 3 {
		rad := float64(deg) * math.Pi / 180.0
		sinA, cosA := math.Sin(rad), math.Cos(rad)
		sampleL := func(r float64) (int, bool) {
			x := center.X + int(math.Round(r*sinA))
			y := center.Y - int(math.Round(r*cosA))
			if x < 0 || x >= w || y < 0 || y >= h {
				return 0, false
			}
			p := y*img.Stride + x*4
			return (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000, true
		}
		lIn, ok1 := sampleL(rIn)
		lMid, ok2 := sampleL(rMid)
		lOut, ok3 := sampleL(rOut)
		if !ok1 || !ok2 || !ok3 {
			continue
		}
		total++
		if absInt(lIn-lMid) >= 25 || absInt(lOut-lMid) >= 25 {
			edges++
		}
	}
	if total == 0 {
		return 0
	}
	return edges * 100 / total
}

// ActiveSlot 结合左下角轮盘外圈亮环与序号暗底角标返回当前出战槽位（1..4，无法判别时返回 0）。
func (s *CombatHUDSensor) ActiveSlot(img *image.RGBA, vp viewportMapper) int {
	if img == nil {
		return 1
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	rIn := 22.0 * scale
	rOut := 31.0 * scale
	rad := int(rOut) + 1
	bestSlot, bestScore, secondScore, bestBright := 1, -999999, -999999, -1
	for i, c := range s.spec.RadialSlots {
		pt := contract.Point{X: c[0], Y: c[1]}
		if vp != nil {
			pt = vp.MapPoint(pt, w, h, contract.AnchorLeft)
		}
		var bright, darkBadge int
		for dy := -rad; dy <= rad; dy++ {
			sy := pt.Y + dy
			if sy < 0 || sy >= h {
				continue
			}
			off := sy * img.Stride
			for dx := -rad; dx <= rad; dx++ {
				d2 := float64(dx*dx + dy*dy)
				if d2 < rIn*rIn || d2 > rOut*rOut {
					continue
				}
				sx := pt.X + dx
				if sx < 0 || sx >= w {
					continue
				}
				p := off + sx*4
				luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
				if luma >= 180 {
					bright++
				}
			}
		}
		bx0 := max(pt.X-int(math.Round(22*scale)), 0)
		bx1 := min(pt.X-int(math.Round(10*scale)), w-1)
		by0 := max(pt.Y+int(math.Round(10*scale)), 0)
		by1 := min(pt.Y+int(math.Round(22*scale)), h-1)
		for sy := by0; sy <= by1; sy++ {
			off := sy * img.Stride
			for sx := bx0; sx <= bx1; sx++ {
				p := off + sx*4
				luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
				if luma <= 45 {
					darkBadge++
				}
			}
		}
		score := bright - darkBadge*8
		if score > bestScore {
			secondScore = bestScore
			bestScore, bestSlot, bestBright = score, i+1, bright
		} else if score > secondScore {
			secondScore = score
		}
	}
	if bestBright < 120 || bestScore <= secondScore+40 {
		return 0
	}
	return bestSlot
}

// IsLockedOn 检测锁敌双弧白色准星（中心高亮点 + 对称 140..220 度双白弧扇区）。
func (s *CombatHUDSensor) IsLockedOn(img *image.RGBA, _ viewportMapper) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 160 || h < 120 {
		return false
	}
	scale := float64(h) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	x0, y0 := w*22/100, h*10/100
	x1, y1 := w*78/100, h*78/100
	step := max(int(math.Round(3.0*scale)), 2)
	rIn := 11.0 * scale
	rOut := 23.0 * scale

	for y := y0; y < y1; y += step {
		off := y * img.Stride
		for x := x0; x < x1; x += step {
			p := off + x*4
			if min(img.Pix[p], min(img.Pix[p+1], img.Pix[p+2])) < 235 {
				continue
			}
			var dotPx, darkGap int
			gapR := max(int(math.Round(7.0*scale)), 4)
			for dy := -gapR; dy <= gapR; dy += 2 {
				sy := y + dy
				if sy < 0 || sy >= h {
					continue
				}
				rowOff := sy * img.Stride
				for dx := -gapR; dx <= gapR; dx += 2 {
					sx := x + dx
					if sx < 0 || sx >= w {
						continue
					}
					d := math.Hypot(float64(dx), float64(dy))
					pp := rowOff + sx*4
					mn := min(img.Pix[pp], min(img.Pix[pp+1], img.Pix[pp+2]))
					if d <= 4.5*scale && mn >= 225 {
						dotPx++
					} else if d > 5.0*scale && d <= float64(gapR) && mn < 190 {
						darkGap++
					}
				}
			}
			if dotPx < 2 || dotPx > 28 || darkGap < 2 {
				continue
			}
			var sectors [18]int
			for bin := range 18 {
				ang := float64(bin*20) * math.Pi / 180.0
				sinA, cosA := math.Sin(ang), math.Cos(ang)
				for r := rIn; r <= rOut; r += max(2.0*scale, 1.5) {
					sx := x + int(math.Round(r*sinA))
					sy := y - int(math.Round(r*cosA))
					if sx < 0 || sx >= w || sy < 0 || sy >= h {
						continue
					}
					pp := sy*img.Stride + sx*4
					if min(img.Pix[pp], min(img.Pix[pp+1], img.Pix[pp+2])) >= 220 {
						sectors[bin]++
						break
					}
				}
			}
			activeBins := 0
			hasOppositePair := false
			for i := range 18 {
				if sectors[i] > 0 {
					activeBins++
					for dBin := 7; dBin <= 11; dBin++ {
						if sectors[(i+dBin)%18] > 0 {
							hasOppositePair = true
						}
					}
				}
			}
			if hasOppositePair && activeBins >= 2 && activeBins <= 12 {
				return true
			}
		}
	}
	return false
}
