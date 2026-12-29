package c3

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// initDartKernels 预计算 72 个 5 度步进的零均值单位范数燕尾箭头模板。
func (d *minimapDecoder) initDartKernels() {
	side := 2*d.dartRad + 1
	c := float64(d.dartRad)
	for bin := range 72 {
		ang := float64(bin*5) * math.Pi / 180.0
		sinA, cosA := math.Sin(ang), math.Cos(ang)
		k := make([]float32, side*side)
		var sum, cnt float64
		for y := range side {
			for x := range side {
				rx, ry := float64(x)-c, float64(y)-c
				if rx*rx+ry*ry > float64(d.dartRad*d.dartRad) {
					continue
				}
				fwd := rx*sinA - ry*cosA
				lat := math.Abs(rx*cosA + ry*sinA)
				var v float64
				switch {
				case fwd >= -4.5 && fwd <= 10.0 && lat <= (10.5-fwd)*0.48 && !(fwd < -1.0 && lat < (-fwd)*0.85):
					v = 1.0
				case fwd >= -6.5 && fwd <= 12.0 && lat <= (12.5-fwd)*0.56:
					v = -0.6
				}
				k[y*side+x] = float32(v)
				sum += v
				cnt++
			}
		}
		if cnt > 0 {
			mean := sum / cnt
			var sq float64
			for y := range side {
				for x := range side {
					rx, ry := float64(x)-c, float64(y)-c
					if rx*rx+ry*ry > float64(d.dartRad*d.dartRad) {
						k[y*side+x] = 0
						continue
					}
					v := float64(k[y*side+x]) - mean
					k[y*side+x] = float32(v)
					sq += v * v
				}
			}
			if norm := float32(math.Sqrt(sq)); norm > 1e-6 {
				for i := range k {
					k[i] /= norm
				}
			}
		}
		d.dartKernels[bin] = k
	}
}

// readPolarFrustum90 通过时序最小背景差分与 90 度正交边缘相关提取镜头偏航角。
func (d *minimapDecoder) readPolarFrustum90(img *image.RGBA, center contract.Point, scale float64) (float64, float64, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rad := d.bgSide / 2
	nPix := d.bgSide * d.bgSide
	curLuma := make([]float32, nPix)
	satMask := make([]bool, nPix)
	for y := range d.bgSide {
		sy := center.Y + int(math.Round(float64(y-rad)*scale))
		if sy < 0 || sy >= h {
			continue
		}
		off := sy * img.Stride
		for x := range d.bgSide {
			sx := center.X + int(math.Round(float64(x-rad)*scale))
			if sx < 0 || sx >= w {
				continue
			}
			p := off + sx*4
			r, g, bl := img.Pix[p], img.Pix[p+1], img.Pix[p+2]
			idx := y*d.bgSide + x
			curLuma[idx] = 0.299*float32(r) + 0.587*float32(g) + 0.114*float32(bl)
			_, s, _ := vision.RGBToHSV(r, g, bl)
			if s > 140 {
				satMask[idx] = true
			}
		}
	}
	if len(d.minBg) != nPix {
		d.minBg = make([]float32, nPix)
		copy(d.minBg, curLuma)
		d.bgSamples = 1
	} else {
		d.bgSamples++
		for i, v := range curLuma {
			if v < d.minBg[i] {
				d.minBg[i] = v
			} else if d.bgSamples > 12 {
				d.minBg[i] = 0.96*d.minBg[i] + 0.04*v
			}
		}
	}

	f := d.layout.Minimap.Frustum
	rMin := max(int(math.Ceil(max(f.ArrowMaskRadiusPx, f.InnerRadiusPx))), 10)
	rMax := min(int(math.Floor(max(f.OuterDepthPx, 24.0))), rad-1)
	if rMax <= rMin+2 {
		return 0, 0, false
	}
	var ringProf [360]float64
	useBg := d.bgSamples >= 3
	for deg := range 360 {
		ang := float64(deg) * math.Pi / 180.0
		sinA, cosA := math.Sin(ang), math.Cos(ang)
		var sum, cnt float64
		for r := rMin; r <= rMax; r++ {
			px := rad + int(math.Round(float64(r)*sinA))
			py := rad - int(math.Round(float64(r)*cosA))
			if px < 0 || px >= d.bgSide || py < 0 || py >= d.bgSide {
				continue
			}
			idx := py*d.bgSide + px
			if satMask[idx] {
				continue
			}
			val := float64(curLuma[idx])
			if useBg {
				val = max(val-float64(d.minBg[idx]), 0)
			}
			sum += val
			cnt++
		}
		if cnt > 0 {
			ringProf[deg] = sum / cnt
		}
	}

	var lPos, rNeg [360]float64
	for deg := range 360 {
		prev := ringProf[(deg+357)%360]
		next := ringProf[(deg+3)%360]
		grad := next - prev
		if grad > 4.0 {
			lPos[deg] = grad - 4.0
		} else if grad < -4.0 {
			rNeg[deg] = -grad - 4.0
		}
	}
	var qScore [360]float64
	bestDeg, bestQ := 0, -1.0
	for deg := range 360 {
		leftEdge := lPos[(deg+315)%360]
		var sum float64
		for delta := -3; delta <= 3; delta++ {
			wTri := float64(4-absInt(delta)) / 4.0
			rightEdge := rNeg[(deg+45+delta+360)%360]
			sum += wTri * leftEdge * rightEdge
		}
		qScore[deg] = sum
		if sum > bestQ {
			bestQ = sum
			bestDeg = deg
		}
	}
	if bestQ <= 1e-3 {
		return 0, 0, false
	}
	var sSum, sSq, sCnt float64
	for deg := range 360 {
		if math.Abs(ShortestAngleDiff(float64(deg), float64(bestDeg))) <= 20.0 {
			continue
		}
		sSum += qScore[deg]
		sSq += qScore[deg] * qScore[deg]
		sCnt++
	}
	mean := sSum / max(sCnt, 1)
	std := math.Sqrt(max(sSq/max(sCnt, 1)-mean*mean, 1e-6))
	psr := (bestQ - mean) / std
	if psr < 2.2 {
		return 0, psr, false
	}
	prevQ := qScore[(bestDeg+359)%360]
	nextQ := qScore[(bestDeg+1)%360]
	offset := 0.0
	if denom := 2.0 * (2.0*bestQ - prevQ - nextQ); math.Abs(denom) > 1e-6 {
		offset = clampFloat((prevQ-nextQ)/denom, -0.5, 0.5)
	}
	return math.Mod(float64(bestDeg)+offset+360.0, 360.0), psr, true
}

// readBodyYaw 通过局部高通 72 方向模板匹配中心玩家箭头朝向。
func (d *minimapDecoder) readBodyYaw(img *image.RGBA, center contract.Point, scale float64) (float64, float64) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	side := 2*d.dartRad + 1
	luma := make([]float64, side*side)
	for y := range side {
		sy := center.Y + int(math.Round(float64(y-d.dartRad)*scale))
		if sy < 0 || sy >= h {
			continue
		}
		off := sy * img.Stride
		for x := range side {
			sx := center.X + int(math.Round(float64(x-d.dartRad)*scale))
			if sx < 0 || sx >= w {
				continue
			}
			p := off + sx*4
			luma[y*side+x] = 0.299*float64(img.Pix[p]) + 0.587*float64(img.Pix[p+1]) + 0.114*float64(img.Pix[p+2])
		}
	}
	hp := make([]float32, side*side)
	var sum, cnt float64
	for y := range side {
		for x := range side {
			rx, ry := x-d.dartRad, y-d.dartRad
			if rx*rx+ry*ry > d.dartRad*d.dartRad {
				continue
			}
			var ls, lc float64
			for dy := -2; dy <= 2; dy++ {
				yy := min(max(y+dy, 0), side-1)
				for dx := -2; dx <= 2; dx++ {
					xx := min(max(x+dx, 0), side-1)
					ls += luma[yy*side+xx]
					lc++
				}
			}
			v := luma[y*side+x] - ls/lc
			hp[y*side+x] = float32(v)
			sum += v
			cnt++
		}
	}
	if cnt < 16 {
		return 0, 0
	}
	mean := sum / cnt
	var sq float64
	for y := range side {
		for x := range side {
			rx, ry := x-d.dartRad, y-d.dartRad
			if rx*rx+ry*ry > d.dartRad*d.dartRad {
				hp[y*side+x] = 0
				continue
			}
			v := float64(hp[y*side+x]) - mean
			hp[y*side+x] = float32(v)
			sq += v * v
		}
	}
	norm := float32(math.Sqrt(sq))
	if norm < 1e-3 {
		return 0, 0
	}
	var scores [72]float64
	bestBin, bestScore := 0, -1.0
	for bin := range 72 {
		k := d.dartKernels[bin]
		var dot float32
		for i, v := range hp {
			dot += v * k[i]
		}
		sc := float64(dot / norm)
		scores[bin] = sc
		if sc > bestScore {
			bestScore, bestBin = sc, bin
		}
	}
	prevS := scores[(bestBin+71)%72]
	nextS := scores[(bestBin+1)%72]
	off := 0.0
	if denom := 2.0 * (2.0*bestScore - prevS - nextS); math.Abs(denom) > 1e-6 {
		off = clampFloat((prevS-nextS)/denom, -0.5, 0.5)
	}
	return math.Mod((float64(bestBin)+off)*5.0+360.0, 360.0), bestScore
}
