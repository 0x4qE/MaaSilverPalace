package c3

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// MinimapMode 表示实机小地图的四种状态。
type MinimapMode string

const (
	MinimapNorthLocked      MinimapMode = "north_locked"
	MinimapCameraLocked     MinimapMode = "camera_locked"
	MinimapTransparentArena MinimapMode = "transparent_arena"
	MinimapAbsent           MinimapMode = "map_absent"
)

// MinimapReading 封装小地图多通道解码输出的镜头航向、角色朝向与置信度。
type MinimapReading struct {
	Mode             MinimapMode
	CameraYawDeg     float64
	BodyYawDeg       float64
	Confidence       float64
	PSR              float64
	HasCameraYaw     bool
	HasBodyYaw       bool
	MeanV            float64
	CardinalAngleDeg float64
}

// minimapDecoder 维护时序最小背景缓冲与 72 方向玩家箭头模板核。
type minimapDecoder struct {
	layout      Layout
	bgSide      int
	minBg       []float32
	bgSamples   int
	dartRad     int
	dartKernels [72][]float32
}

func newMinimapDecoder(layout Layout) *minimapDecoder {
	rad := max(layout.Minimap.CropRadius, 28)
	d := &minimapDecoder{
		layout:  layout,
		bgSide:  2*rad + 1,
		dartRad: 14,
	}
	d.initDartKernels()
	return d
}

func (d *minimapDecoder) centerAndScale(img *image.RGBA, vp interface {
	MapPoint(contract.Point, int, int, contract.AnchorMode) contract.Point
}, arena bool) (contract.Point, float64) {
	b := img.Bounds()
	cArr := d.layout.Minimap.CenterFor(arena)
	pt := contract.Point{X: cArr[0], Y: cArr[1]}
	if vp != nil {
		pt = vp.MapPoint(pt, b.Dx(), b.Dy(), d.layout.Minimap.Anchor)
	}
	scale := float64(b.Dy()) / 720.0
	if scale <= 0 {
		scale = 1.0
	}
	return pt, scale
}

// Decode 判别小地图模式并提取镜头偏航角与角色箭头朝向。
func (d *minimapDecoder) Decode(img *image.RGBA, vp interface {
	MapPoint(contract.Point, int, int, contract.AnchorMode) contract.Point
}, arena bool) MinimapReading {
	if img == nil {
		return MinimapReading{Mode: MinimapAbsent}
	}
	center, scale := d.centerAndScale(img, vp, arena)
	meanV := sampleInnerRingMeanV(img, center, 18.0*scale, 50.0*scale)
	bodyYaw, dartScore := d.readBodyYaw(img, center, scale)
	bezelR := d.layout.Minimap.BezelRadiusPx
	if bezelR <= 0 {
		bezelR = 55.7
	}
	cardDeg, cardPSR := detectCardinalBezel(img, center, bezelR*scale)
	arenaVMax := d.layout.Minimap.ArenaVMax
	if arenaVMax <= 0 {
		arenaVMax = 45.0
	}

	out := MinimapReading{
		BodyYawDeg:       bodyYaw,
		HasBodyYaw:       dartScore >= 0.34,
		MeanV:            meanV,
		CardinalAngleDeg: cardDeg,
	}

	switch {
	case cardPSR >= 2.8 && meanV >= arenaVMax:
		if math.Abs(ShortestAngleDiff(0, cardDeg)) > 4.0 {
			out.Mode = MinimapCameraLocked
			out.CameraYawDeg = math.Mod(-cardDeg+360.0, 360.0)
			out.HasCameraYaw = true
			out.Confidence = min(cardPSR/8.0, 1.0)
			out.PSR = cardPSR
			if out.HasBodyYaw {
				out.BodyYawDeg = math.Mod(out.CameraYawDeg+bodyYaw, 360.0)
			}
			return out
		}
		out.Mode = MinimapNorthLocked
	case meanV < arenaVMax && dartScore >= 0.45:
		out.Mode = MinimapTransparentArena
	case meanV >= arenaVMax && dartScore >= 0.36:
		out.Mode = MinimapNorthLocked
	default:
		out.Mode = MinimapAbsent
		return out
	}

	yaw, psr, ok := d.readPolarFrustum90(img, center, scale)
	if ok {
		out.CameraYawDeg = yaw
		out.HasCameraYaw = true
		out.PSR = psr
		out.Confidence = min(psr/6.0, 1.0)
	}
	return out
}

// detectCardinalBezel 在小地图外框定位 90 度四重对称 N/E/S/W 方位刻度相位。
func detectCardinalBezel(img *image.RGBA, center contract.Point, r float64) (float64, float64) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var energy [180]float64
	for i := range 180 {
		ang := float64(i*2) * math.Pi / 180.0
		sx := center.X + int(math.Round(r*math.Sin(ang)))
		sy := center.Y - int(math.Round(r*math.Cos(ang)))
		if sx < 3 || sx >= w-3 || sy < 3 || sy >= h-3 {
			continue
		}
		var maxL, minL float64 = 0, 255
		for dy := -2; dy <= 2; dy++ {
			off := (sy + dy) * img.Stride
			for dx := -2; dx <= 2; dx++ {
				p := off + (sx+dx)*4
				l := 0.299*float64(img.Pix[p]) + 0.587*float64(img.Pix[p+1]) + 0.114*float64(img.Pix[p+2])
				if l > maxL {
					maxL = l
				}
				if l < minL {
					minL = l
				}
			}
		}
		if maxL >= 175 {
			energy[i] = (maxL - minL) * (maxL / 255.0)
		}
	}
	var scores [180]float64
	bestIdx := 0
	bestVal := -1.0
	for i := range 180 {
		s := 0.25 * (energy[i] + energy[(i+45)%180] + energy[(i+90)%180] + energy[(i+135)%180])
		scores[i] = s
		if s > bestVal {
			bestVal = s
			bestIdx = i
		}
	}
	if bestVal <= 12.0 {
		return 0, 0
	}
	var sideSum, sideSq, sideCnt float64
	for i := range 180 {
		dIdx := min(absInt(i-bestIdx), 180-absInt(i-bestIdx))
		if dIdx%45 <= 8 || 45-(dIdx%45) <= 8 {
			continue
		}
		sideSum += scores[i]
		sideSq += scores[i] * scores[i]
		sideCnt++
	}
	if sideCnt < 10 {
		return float64(bestIdx * 2), 0
	}
	mean := sideSum / sideCnt
	std := math.Sqrt(max(sideSq/sideCnt-mean*mean, 1e-6))
	psr := (bestVal - mean) / std
	return float64(bestIdx * 2), psr
}

func sampleInnerRingMeanV(img *image.RGBA, center contract.Point, rIn, rOut float64) float64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rad := int(math.Ceil(rOut))
	rIn2, rOut2 := rIn*rIn, rOut*rOut
	var sum float64
	var cnt int
	for dy := -rad; dy <= rad; dy += 2 {
		sy := center.Y + dy
		if sy < 0 || sy >= h {
			continue
		}
		off := sy * img.Stride
		for dx := -rad; dx <= rad; dx += 2 {
			d2 := float64(dx*dx + dy*dy)
			if d2 < rIn2 || d2 > rOut2 {
				continue
			}
			sx := center.X + dx
			if sx < 0 || sx >= w {
				continue
			}
			p := off + sx*4
			sum += float64(max(img.Pix[p], max(img.Pix[p+1], img.Pix[p+2])))
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return sum / float64(cnt)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
