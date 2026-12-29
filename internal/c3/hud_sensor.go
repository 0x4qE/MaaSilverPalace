package c3

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type viewportMapper interface {
	MapPoint(contract.Point, int, int, contract.AnchorMode) contract.Point
	MapRect(contract.Rect, int, int, contract.AnchorMode) contract.Rect
}

// HUDState classifies Silver Palace's zero-OCR, language-independent 3D/2D HUD state.
type HUDState string

const (
	HUDUnknown     HUDState = "unknown"      // 2D 菜单、弹窗、过场动画或黑屏加载
	HUDOverworld   HUDState = "overworld"    // 大世界漫游（彩色地形小地图 + 四人轮盘 + 无血条）
	HUDInstanceNav HUDState = "instance_nav" // 旅馆/副本非战走廊（有血条与轮盘，但无战斗雷达与战斗技能）
	HUDCombat      HUDState = "combat"       // 真实战斗态（血条 + 轮盘/早期技能 + 暗底战斗雷达或战斗技能图标）
)

// HUDSnapshot aggregates zero-OCR HUD signals from a single frame (<0.3ms).
type HUDSnapshot struct {
	State           HUDState
	HasHP           bool
	HPPercent       float64
	HasRadialWheel  bool
	RadialPortraits int
	BezelEdgePct    int
	HasCombatRadar  bool
	HasWorldMinimap bool
	MinimapMeanV    float64
	MinimapDarkPct  int
	HasSkillBadge   bool
}

// CombatHUDSensor reads zero-OCR combat telemetry: bottom-center HP bar [524,668,232,6],
// Ult Q glow ring (1127,637), Skill E readiness (1200,582), bottom-left radial squad wheel,
// and top-left minimap bezel/background mode (colored overworld map vs dark translucent combat radar vs absent).
type CombatHUDSensor struct {
	spec          CombatHUDSpec
	minimapCenter [2]int
	minimapAnchor contract.AnchorMode
	bezelRadius   float64
}

func NewCombatHUDSensor(lay Layout) *CombatHUDSensor {
	center := lay.Minimap.CenterFor(false)
	anchor := lay.Minimap.Anchor
	if anchor == "" {
		anchor = contract.AnchorLeft
	}
	bezelR := lay.Minimap.BezelRadiusPx
	if bezelR <= 0 {
		bezelR = 55.7
	}
	return &CombatHUDSensor{
		spec:          lay.CombatHUD,
		minimapCenter: center,
		minimapAnchor: anchor,
		bezelRadius:   bezelR,
	}
}

func (s *CombatHUDSensor) LowHPThreshold() float64 {
	if s.spec.LowHPThreshold > 0 && s.spec.LowHPThreshold < 1 {
		return s.spec.LowHPThreshold
	}
	return 0.38
}

func (s *CombatHUDSensor) mapROI(img *image.RGBA, vp viewportMapper, raw [4]int, anchor contract.AnchorMode) (int, int, int, int) {
	b := img.Bounds()
	roi := contract.RectFromArray(raw)
	if vp != nil {
		roi = vp.MapRect(roi, b.Dx(), b.Dy(), anchor)
	}
	return max(roi.X, 0), max(roi.Y, 0), min(roi.Right(), b.Dx()), min(roi.Bottom(), b.Dy())
}

// ReadHPPercent 扫描底部居中血条 [524,668,232,6]（跳过中央数字区 x=[615..665]），
// 同时兼容受击暖色抗锯齿边缘（S<=62）与金色护盾覆盖层（16_wolf_clean_110s.png 实测 (242,208,140)）。
func (s *CombatHUDSensor) ReadHPPercent(img *image.RGBA, vp viewportMapper) (float64, bool) {
	if img == nil {
		return 0, false
	}
	x0, y0, x1, y1 := s.mapROI(img, vp, s.spec.HPBarROI, contract.AnchorCenter)
	if x1 <= x0 || y1 <= y0 {
		return 0, false
	}
	b := img.Bounds()
	igMin, igMax := s.spec.HPCenterIgnoreX[0], s.spec.HPCenterIgnoreX[1]
	if vp != nil && igMax > igMin {
		igMin = vp.MapPoint(contract.Point{X: igMin, Y: s.spec.HPBarROI[1]}, b.Dx(), b.Dy(), contract.AnchorCenter).X
		igMax = vp.MapPoint(contract.Point{X: igMax, Y: s.spec.HPBarROI[1]}, b.Dx(), b.Dy(), contract.AnchorCenter).X
	}
	sMax := max(s.spec.HPFilledSMax, 62)
	vMin := min(s.spec.HPFilledVMin, 175)
	var filledCols, validCols, brightPx, totalPx int
	rows := y1 - y0
	for x := x0; x < x1; x++ {
		if x >= igMin && x <= igMax {
			continue
		}
		var colFilled, colEmpty int
		for y := y0; y < y1; y++ {
			p := y*img.Stride + x*4
			r, g, bl := img.Pix[p], img.Pix[p+1], img.Pix[p+2]
			totalPx++
			if int(r) >= 245 && int(g) >= 245 && int(bl) >= 245 {
				brightPx++
			}
			_, sat, val := vision.RGBToHSV(r, g, bl)
			isWhiteHP := int(sat) <= sMax && int(val) >= vMin
			isShield := int(r) >= 180 && int(g) >= 135 && int(val) >= 175 && int(sat) <= 145
			if isWhiteHP || isShield {
				colFilled++
			} else if int(val) <= s.spec.HPEmptyVMax {
				colEmpty++
			}
		}
		if colFilled*2 >= rows {
			filledCols++
			validCols++
		} else if colEmpty*2 >= rows {
			validCols++
		}
	}
	// White-flash overexposed frame (>95% saturated pure white inside bar AND surrounding HUD margin)
	// must be treated as Unknown, without misclassifying a legitimate 100%-full white HP bar on dark HUD background.
	if totalPx > 0 && brightPx*100 > totalPx*95 {
		var marginWhite, marginTotal int
		pad := max(rows, 4)
		for _, my := range []int{y0 - pad, y0 - 2, y1 + 1, y1 + pad - 1} {
			if my < 0 || my >= b.Dy() {
				continue
			}
			for x := x0; x < x1; x += 2 {
				p := my*img.Stride + x*4
				marginTotal++
				if int(img.Pix[p]) >= 245 && int(img.Pix[p+1]) >= 245 && int(img.Pix[p+2]) >= 245 {
					marginWhite++
				}
			}
		}
		if marginTotal > 0 && marginWhite*100 > marginTotal*90 {
			return 0, false
		}
	}
	if validCols < 20 || filledCols == 0 {
		return 0, false
	}
	if !hasHPBarDarkFrame(img, x0, y0, x1, y1, igMin, igMax) {
		return 0, false
	}
	return float64(filledCols) / float64(validCols), true
}

// hasHPBarDarkFrame rejects bright solid 2D menu panels crossing y=668..674 (ESC menu, shop, pass, city trends):
// real HP bars always sit inside a thin dark frame 2-3px above/below [y0..y1) (real combat >=12%, bright menus 0%).
func hasHPBarDarkFrame(img *image.RGBA, x0, y0, x1, y1, igMin, igMax int) bool {
	h := img.Bounds().Dy()
	var borderDark, borderTotal int
	for _, by := range []int{y0 - 3, y0 - 2, y1 + 1, y1 + 2} {
		if by < 0 || by >= h {
			continue
		}
		off := by * img.Stride
		for x := x0 + 4; x < x1-4; x += 2 {
			if x >= igMin && x <= igMax {
				continue
			}
			p := off + x*4
			luma := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			borderTotal++
			if luma <= 90 {
				borderDark++
			}
		}
	}
	return borderTotal == 0 || borderDark*100 >= borderTotal*6
}

func (s *CombatHUDSensor) UltReady(img *image.RGBA, vp viewportMapper) bool {
	if img == nil {
		return false
	}
	x0, y0, x1, y1 := s.mapROI(img, vp, s.spec.UltROI, contract.AnchorRight)
	var count int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if h, sat, val := vision.RGBToHSV(img.Pix[p], img.Pix[p+1], img.Pix[p+2]); matchHSV(h, sat, val, s.spec.UltGlow, false) {
				count++
			}
		}
	}
	return count >= max(s.spec.UltGlow.MinPixels, 1)
}

func (s *CombatHUDSensor) SkillReady(img *image.RGBA, vp viewportMapper) bool {
	if img == nil {
		return false
	}
	x0, y0, x1, y1 := s.mapROI(img, vp, s.spec.SkillROI, contract.AnchorRight)
	var bright int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if int(max(img.Pix[p], max(img.Pix[p+1], img.Pix[p+2]))) >= s.spec.SkillReadyVMin {
				bright++
			}
		}
	}
	return bright >= 12
}

// HasRadialWheel 检测左下角轮盘是否真实存在（完整支持 1/2/3/4 人编队）：
//  1. 中央暗圆盘 (138, 595) 保持正常暗底态（>=60% 暗像素），过滤大招全屏火光过场；
//  2. 2/3/4 人队满足至少 2 个头像槽存在人物亮度特征（切任意槽位均成立）；
//     1 人单人队满足 1 号主槽 (130, 533) 存在头像亮度且带出战亮白外环（halo >= 120*scale²），
//     同时彻底过滤纯黑加载帧与 2D 暗底结算/选卡/邮件/设置/商店菜单。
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

// RadialPortraitCount 统计左下轮盘 4 个头像槽中具备可见人物/外框亮度像素的槽位数（0..4）。
// 实机 1/2/3/4 人队分别对应 1/2/3/4；暗底 2D 菜单/结算/商店/胜利页为 0..1 且 1 号位无出战外环。
func (s *CombatHUDSensor) RadialPortraitCount(img *image.RGBA, vp viewportMapper) int {
	portraits, _ := s.inspectRadialSlots(img, vp)
	return portraits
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

// slotHaloBrightPixels 统计单槽位外环 r∈[22..31]*scale 的高光像素数（用于 1 人单人队识别 1 号出战白光环）。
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

// SampleMinimapBackground 采样左上小地图内环 r∈[18..50] 的均值亮度与暗底像素占比（<0.05ms），
// 区分大世界彩色地形小地图（meanV 72..123, darkPct 7..28%）与战斗暗底雷达（meanV 16..51, darkPct 72..100%）。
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

// minimapBezelEdgePct 沿左上小地图圆环（r≈55.7px）采样 120 个方向的径向亮度跃变占比（<0.01ms）。
// 实机大世界小地图圆形金属边框跃变占比 82%..98%，无小地图的过场亮墙/菜单仅 6%..10%。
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

// ObserveHUD 综合血条、左下四人轮盘（暗心+头像槽）、左上小地图圆环底态及可选战斗技能图标，
// 在零 OCR 下给出互斥的权威 HUD 状态（overworld / instance_nav / combat / unknown）。
func (s *CombatHUDSensor) ObserveHUD(img *image.RGBA, vp viewportMapper, hasSkillBadge bool) HUDSnapshot {
	if img == nil {
		return HUDSnapshot{State: HUDUnknown}
	}
	hp, hasHP := s.ReadHPPercent(img, vp)
	centerDark := s.hasRadialCenterDark(img, vp)
	portraits, slot0Solo := s.inspectRadialSlots(img, vp)
	hasWheel := centerDark && (portraits >= 2 || slot0Solo)
	meanV, darkPct := s.SampleMinimapBackground(img, vp)
	bezelEdgePct := s.minimapBezelEdgePct(img, vp)
	// 仅当左上圆形小地图边框存在（bezelEdgePct >= 55%）且内环为亮底彩色地形时，才判为大世界小地图，
	// 彻底杜绝剧情过场无小地图时的亮色墙面/建筑背景误触发 HUDOverworld。
	hasWorldMap := isOverworldMinimapStats(meanV, darkPct) && bezelEdgePct >= 55
	hasCombatRadar := isCombatRadarStats(meanV, darkPct)

	state := HUDUnknown
	switch {
	case hasHP && hasWheel && (hasCombatRadar || hasSkillBadge):
		state = HUDCombat
	case hasHP && hasSkillBadge && !hasWorldMap:
		// 序章单人早期战斗（尚未解锁左下四人轮盘，但具备血条 + 早期 E 技能图标且非大世界地形图）。
		state = HUDCombat
	case !hasHP && hasWheel && hasWorldMap:
		state = HUDOverworld
	case hasHP && hasWheel:
		// 例如希尔伯特旅馆非战走廊：有血条与轮盘，但顶部为房间进度而非暗底战斗雷达、且无战斗 E 技能。
		state = HUDInstanceNav
	}
	return HUDSnapshot{
		State:           state,
		HasHP:           hasHP,
		HPPercent:       hp,
		HasRadialWheel:  hasWheel,
		RadialPortraits: portraits,
		BezelEdgePct:    bezelEdgePct,
		HasCombatRadar:  hasCombatRadar,
		HasWorldMinimap: hasWorldMap,
		MinimapMeanV:    meanV,
		MinimapDarkPct:  darkPct,
		HasSkillBadge:   hasSkillBadge,
	}
}

// InCombatHUD 判断当前帧是否处于真实战斗 HUD：要求左下四人轮盘与底部血条同时成立，
// 不再以高误报的 UltReady 单独放行 2D 选卡/确认按钮界面，也过滤掉无头像槽的 2D 结算/商店/胜利暗底页。
func (s *CombatHUDSensor) InCombatHUD(img *image.RGBA, vp viewportMapper) bool {
	if !s.HasRadialWheel(img, vp) {
		return false
	}
	_, ok := s.ReadHPPercent(img, vp)
	return ok
}

// ActiveSlot 结合左下角轮盘外圈亮环与序号角标（当前出战槽无数字角标，后台槽有暗底序号框）返回出战槽位 1..4。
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

// IsLockedOn detects Silver Palace's real lock-on reticle: a crisp bright white center dot
// surrounded by two opposite symmetric white arcs (separated by 140..220 deg) at ring r in [11s..24s].
// Eliminates ~100% false positives caused by naive single-dot detectors.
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
			// Verify compact center white dot (not large white wall/skill flash).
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
			// Verify two opposite bright white arc sectors in ring [rIn..rOut] separated by 140..220 deg.
			var sectors [18]int // 20-deg bins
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
					for dBin := 7; dBin <= 11; dBin++ { // 140..220 deg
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
