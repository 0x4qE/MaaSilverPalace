package c3

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// RadarCueKind 表示小地图战斗雷达提示类型。
type RadarCueKind string

const (
	RadarCueNone        RadarCueKind = "none"
	RadarCueAttackAlert RadarCueKind = "attack_alert"
	RadarCueParryAlert  RadarCueKind = "parry_alert"
	RadarCueTarget      RadarCueKind = "target"
)

// RadarReading 封装小地图战斗雷达单帧敌情与外圈预警读数。
type RadarReading struct {
	Cue             RadarCueKind
	HasEnemy        bool
	HasDistantEnemy bool
	Attacking       bool
	ParryAlert      bool
	InMelee         bool
	BearingDeg      float64
	DistancePx      float64
}

// RadarSensor 解析小地图内外环敌情与来袭预警，并复用掩码与 CC8 工作区实现稳态零堆分配。
type RadarSensor struct {
	layout          Layout
	rimRedMask      []uint8
	rimOrangeMask   []uint8
	innerRedMask    []uint8
	innerYellowMask []uint8
	rimYellowMask   []uint8
	ccWS            vision.CC8Workspace
}

// NewRadarSensor 创建小地图战斗雷达传感器。
func NewRadarSensor(layout Layout) *RadarSensor {
	rad := int(math.Ceil(layout.Minimap.Radar.RimOuterRadiusPx)) + 2
	side := 2*rad + 1
	n := side * side
	return &RadarSensor{
		layout:          layout,
		rimRedMask:      make([]uint8, n),
		rimOrangeMask:   make([]uint8, n),
		innerRedMask:    make([]uint8, n),
		innerYellowMask: make([]uint8, n),
		rimYellowMask:   make([]uint8, n),
	}
}

func (rs *RadarSensor) ensureScratch(n int) {
	if len(rs.rimRedMask) != n {
		rs.rimRedMask = make([]uint8, n)
		rs.rimOrangeMask = make([]uint8, n)
		rs.innerRedMask = make([]uint8, n)
		rs.innerYellowMask = make([]uint8, n)
		rs.rimYellowMask = make([]uint8, n)
		return
	}
	clear(rs.rimRedMask)
	clear(rs.rimOrangeMask)
	clear(rs.innerRedMask)
	clear(rs.innerYellowMask)
	clear(rs.rimYellowMask)
}

// ReadMode 在指定模式下读取小地图雷达，并自动屏蔽大世界彩色地形图造成的误报。
func (rs *RadarSensor) ReadMode(img *image.RGBA, vp interface {
	MapPoint(contract.Point, int, int, contract.AnchorMode) contract.Point
}, arena bool) RadarReading {
	if rs == nil || img == nil {
		return RadarReading{Cue: RadarCueNone}
	}
	b := img.Bounds()
	cArr := rs.layout.Minimap.CenterFor(arena)
	center := contract.Point{X: cArr[0], Y: cArr[1]}
	if vp != nil {
		center = vp.MapPoint(center, b.Dx(), b.Dy(), rs.layout.Minimap.Anchor)
	}
	rad := int(math.Ceil(rs.layout.Minimap.Radar.RimOuterRadiusPx)) + 2
	side, spec := 2*rad+1, rs.layout.Minimap.Radar
	rs.ensureScratch(side * side)
	rimRedMask, rimOrangeMask := rs.rimRedMask, rs.rimOrangeMask
	innerRedMask, innerYellowMask, rimYellowMask := rs.innerRedMask, rs.innerYellowMask, rs.rimYellowMask

	chromaticMinDist := min(spec.InnerExcludeRadiusPx, 4.5)
	minDist2 := chromaticMinDist * chromaticMinDist
	rimInner2 := spec.RimInnerRadiusPx * spec.RimInnerRadiusPx
	rimOuter2 := spec.RimOuterRadiusPx * spec.RimOuterRadiusPx
	const bgInner2 = 18.0 * 18.0
	const bgOuter2 = 50.0 * 50.0
	var rimRedCnt, rimOrangeCnt, innerRedCnt, innerYellowCnt, rimYellowCnt int
	var bgSumV, bgDarkCnt, bgCnt int

	for y := range side {
		sy := center.Y - rad + y
		if sy < 0 || sy >= b.Dy() {
			continue
		}
		dy := float64(y - rad)
		dy2 := dy * dy
		off := sy * img.Stride
		rowIdx := y * side
		for x := range side {
			sx := center.X - rad + x
			if sx < 0 || sx >= b.Dx() {
				continue
			}
			dx := float64(x - rad)
			d2 := dx*dx + dy2
			if d2 < minDist2 || d2 > rimOuter2 {
				continue
			}
			p := off + sx*4
			h, s, v := vision.RGBToHSV(img.Pix[p], img.Pix[p+1], img.Pix[p+2])
			if d2 >= bgInner2 && d2 <= bgOuter2 {
				bgSumV += int(v)
				bgCnt++
				if v <= 60 {
					bgDarkCnt++
				}
			}
			idx := rowIdx + x
			isRed := matchHSV(h, s, v, spec.DodgeRed, true)
			isOrange := !isRed && spec.ParryOrange.MinPixels > 0 && matchHSV(h, s, v, spec.ParryOrange, false)
			isYellow := !isRed && !isOrange && (matchHSV(h, s, v, spec.CalmYellow, false) || matchHSV(h, s, v, spec.RimArcGold, false))
			inRim := d2 >= rimInner2
			switch {
			case inRim && isRed:
				rimRedMask[idx] = 1
				rimRedCnt++
			case inRim && isOrange:
				rimOrangeMask[idx] = 1
				rimOrangeCnt++
			case inRim && isYellow:
				rimYellowMask[idx] = 1
				rimYellowCnt++
			case isRed:
				innerRedMask[idx] = 1
				innerRedCnt++
			case isOrange || isYellow:
				innerYellowMask[idx] = 1
				innerYellowCnt++
			}
		}
	}

	if bgCnt > 0 && isOverworldMinimapStats(float64(bgSumV)/float64(bgCnt), bgDarkCnt*100/bgCnt) {
		return RadarReading{Cue: RadarCueNone}
	}
	return rs.selectRadarReading(side, rad, spec, rimRedCnt, rimOrangeCnt, innerRedCnt, innerYellowCnt, rimYellowCnt)
}

func (rs *RadarSensor) selectRadarReading(side, rad int, spec RadarSpec, rimRedCnt, rimOrangeCnt, innerRedCnt, innerYellowCnt, rimYellowCnt int) RadarReading {
	if rimRedCnt >= max(spec.DodgeRed.MinPixels, 1) {
		if c := vision.ConnectedComponents8Into(&rs.ccWS, rs.rimRedMask, side, side, spec.DodgeRed.MinPixels); len(c) > 0 {
			rd := componentToRadar(c[0], float64(rad), spec.MeleeRadiusPx, RadarCueAttackAlert)
			rd.Attacking, rd.InMelee = true, false
			return rd
		}
	}
	if spec.ParryOrange.MinPixels > 0 && rimOrangeCnt >= spec.ParryOrange.MinPixels {
		if c := vision.ConnectedComponents8Into(&rs.ccWS, rs.rimOrangeMask, side, side, spec.ParryOrange.MinPixels); len(c) > 0 {
			rd := componentToRadar(c[0], float64(rad), spec.MeleeRadiusPx, RadarCueParryAlert)
			rd.Attacking, rd.ParryAlert, rd.InMelee = true, true, false
			return rd
		}
	}
	innerRedMin := max(spec.DodgeRed.MinPixels, 24)
	if innerRedCnt >= innerRedMin {
		if c := vision.ConnectedComponents8Into(&rs.ccWS, rs.innerRedMask, side, side, innerRedMin); len(c) > 0 {
			rd := componentToRadar(c[0], float64(rad), spec.MeleeRadiusPx, RadarCueTarget)
			rd.Attacking = true
			return rd
		}
	}
	if innerYellowCnt >= max(spec.CalmYellow.MinPixels, 1) {
		if c := vision.ConnectedComponents8Into(&rs.ccWS, rs.innerYellowMask, side, side, spec.CalmYellow.MinPixels); len(c) > 0 {
			return componentToRadar(c[0], float64(rad), spec.MeleeRadiusPx, RadarCueTarget)
		}
	}
	if rimYellowCnt >= max(spec.RimArcGold.MinPixels, 1) {
		if c := vision.ConnectedComponents8Into(&rs.ccWS, rs.rimYellowMask, side, side, spec.RimArcGold.MinPixels); len(c) > 0 {
			rd := componentToRadar(c[0], float64(rad), spec.MeleeRadiusPx, RadarCueTarget)
			rd.HasDistantEnemy, rd.InMelee = true, false
			return rd
		}
	}
	return RadarReading{Cue: RadarCueNone}
}

func matchHSV(h, s, v uint8, rng HSVRange, wrapRed bool) bool {
	if int(s) < rng.SMin || int(v) < rng.VMin {
		return false
	}
	hi := int(h)
	if wrapRed {
		return hi <= rng.HLowMax || hi >= rng.HHighMin
	}
	return hi >= rng.HMin && hi <= rng.HMax
}

func componentToRadar(c vision.Component, center float64, meleeRad float64, cue RadarCueKind) RadarReading {
	dx, dy := c.CentroidX-center, c.CentroidY-center
	dist := math.Hypot(dx, dy)
	return RadarReading{
		Cue: cue, HasEnemy: true, InMelee: dist <= meleeRad,
		BearingDeg: math.Mod(math.Atan2(dx, -dy)*180.0/math.Pi+360.0, 360.0), DistancePx: dist,
	}
}
