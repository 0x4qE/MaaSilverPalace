package coffeehouse

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type TileObservation struct {
	Index    int
	Center   contract.Point
	Selected bool
	BestSlot int
	Score    float64
}

// ClassifyState determines the active lobby, in-match, or settlement state in <0.5ms using pure pixel statistics.
func ClassifyState(img *image.RGBA, lay UILayout) State {
	if img == nil {
		return StateUnknown
	}
	if isSettlementScreen(img, lay) {
		return StateSettlementReward
	}
	if IsRefillGuardFrame(img, lay) {
		return StateRefillGuard
	}
	if IsExitConfirmModal(img, lay) {
		return StateMatchEndConfirm
	}
	if IsLobbyPeak(img, lay) {
		return StateLobbyPeak
	}
	if isMatchStepPanel(img, lay) {
		step := lay.Match.StepDetector
		row0 := vision.MeanLuma(img, contract.RectFromArray(step.Row0LabelROI))
		row2 := maxRow2LabelLuma(img, contract.RectFromArray(step.Row2LabelROI))
		if row0 >= step.Row0MeanMin {
			if row2 >= step.Row2MixMeanMin {
				return StateMatchStepMix
			}
			return StateMatchStepBeans
		}
	}
	if IsHeatQTEActive(img, lay) {
		return StateMatchQTEHeat
	}
	if _, ok := DetectFoamGoldBandCenter(img, lay); ok {
		return StateMatchQTEFoam
	}
	if IsLobbyDaily(img, lay) {
		return StateLobbyDaily
	}
	return StateUnknown
}

// isMatchStepPanel 校验右侧暗灰底抽屉面板的上下与左侧边界（实测 14e/14f/14i topDark>=0.84、sideDark>=0.83；
// 14j_back_world.png 加载帧顶部天空 topDark=0.00、sideDark=0.33，避免暗屋顶+亮天误判为 Step1 选豆面板）。
func isMatchStepPanel(img *image.RGBA, lay UILayout) bool {
	step := lay.Match.StepDetector
	panelDark := vision.MeanLuma(img, contract.RectFromArray(step.PanelDarkROI))
	if step.PanelDarkMeanMax > 0 && panelDark > step.PanelDarkMeanMax {
		return false
	}
	return darkFraction(img, contract.Rect{X: 970, Y: 95, W: 250, H: 30}, 48, 1) >= 0.60 &&
		darkFraction(img, contract.Rect{X: 958, Y: 120, W: 10, H: 500}, 52, 4) >= 0.60
}

func darkFraction(img *image.RGBA, roi contract.Rect, lumaMax, stepY int) float64 {
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.Right(), b.Dx()), min(roi.Bottom(), b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	stepY = max(stepY, 1)
	var dark, total int
	for y := y0; y < y1; y += stepY {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			l := (299*int(img.Pix[p]) + 587*int(img.Pix[p+1]) + 114*int(img.Pix[p+2])) / 1000
			if l <= lumaMax {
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

// IsExitConfirmModal 基于 14g_exit_modal.png 像素特征识别「结束经营」退出确认弹窗，
// 防止其奶金色「确认」按钮 (754,428) 重叠 foam.bar_roi 导致误判为奶泡 QTE。
func IsExitConfirmModal(img *image.RGBA, _ UILayout) bool {
	if img == nil {
		return false
	}
	if countGoldClaimPixels(img, contract.Rect{X: 655, Y: 412, W: 195, H: 30}, 115) < 1800 {
		return false
	}
	if vision.MeanLuma(img, contract.Rect{X: 425, Y: 412, W: 195, H: 30}) > 42.0 {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(580, 0), max(265, 0)
	x1, y1 := min(700, b.Dx()), min(305, b.Dy())
	var whitePx int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= 180 && img.Pix[p+1] >= 180 && img.Pix[p+2] >= 180 {
				whitePx++
			}
		}
	}
	return whitePx >= 60
}

// IsRefillGuardFrame 基于实机标定识别「空闲行程补充」弹窗（同时兼容步骤 1 选卡页 y≈503 与步骤 2 兑换次数确认页 y≈478）：
// 右下确认钮为高饱和奶金色（>=1500 px）、左下取消钮暗底（mean<=42）、顶部「空闲行程补充」区存在白字（>=100 px）。
func IsRefillGuardFrame(img *image.RGBA, _ UILayout) bool {
	if img == nil {
		return false
	}
	step1Btns := countGoldClaimPixels(img, contract.Rect{X: 655, Y: 488, W: 195, H: 30}, 115) >= 1500 &&
		vision.MeanLuma(img, contract.Rect{X: 425, Y: 488, W: 195, H: 30}) <= 42.0
	step2Btns := countGoldClaimPixels(img, contract.Rect{X: 655, Y: 463, W: 195, H: 30}, 115) >= 1500 &&
		vision.MeanLuma(img, contract.Rect{X: 425, Y: 463, W: 195, H: 30}) <= 42.0
	if !step1Btns && !step2Btns {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(310, 0), max(178, 0)
	x1, y1 := min(530, b.Dx()), min(244, b.Dy())
	var whitePx int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= 185 && img.Pix[p+1] >= 185 && img.Pix[p+2] >= 185 {
				whitePx++
			}
		}
	}
	return whitePx >= 100
}

// IsHeatQTEActive 检测「Step3 布粉/火候控制」QTE 界面：
// 要求命中右侧「精确火候」暗底刻度标，且竖槽 [205..520] 由纯黑空槽与暖黄/红色蓄力条组成（避免奶泡 QTE 红闪误串态，也避免暖黄条升过 22% 时误判退出）。
func IsHeatQTEActive(img *image.RGBA, lay UILayout) bool {
	if img == nil {
		return false
	}
	if _, ok := DetectHeatMarkY(img, lay); !ok {
		return false
	}
	b := img.Bounds()
	x0 := max(lay.Match.QTE.Heat.BarXSlice[0], 0)
	x1 := min(lay.Match.QTE.Heat.BarXSlice[1], b.Dx())
	y0, y1 := max(205, 0), min(520, b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	redMin := uint8(lay.Match.QTE.Heat.ReleaseRedMin)
	var trackPx, darkPx, fillPx, total int
	for y := y0; y < y1; y += 2 {
		off := y * img.Stride
		for x := x0 + 2; x < x1-2; x++ {
			p := off + x*4
			r, g, bl := img.Pix[p], img.Pix[p+1], img.Pix[p+2]
			mx := max(r, max(g, bl))
			mn := min(r, min(g, bl))
			switch {
			case mx <= 45:
				darkPx++
				trackPx++
			case isHeatFillPixel(r, g, bl, redMin) || isHeatMeniscusPixel(r, g, bl):
				fillPx++
				trackPx++
			case mx-mn <= 22 && mx <= 185:
				// 竖槽内与「精确火候」齐平的中性灰白刻度线。
				trackPx++
			}
			total++
		}
	}
	if total == 0 || float64(trackPx)/float64(total) < 0.72 {
		return false
	}
	return float64(darkPx)/float64(total) >= 0.15 || float64(fillPx)/float64(total) >= 0.10
}

func isSettlementScreen(img *image.RGBA, lay UILayout) bool {
	sd := lay.Match.SettlementDetector
	skipMean := vision.MeanLuma(img, contract.RectFromArray(sd.SkipBtnROI))
	if sd.SkipMeanMax > 0 && skipMean > sd.SkipMeanMax {
		return false
	}
	mr, mg, mb := meanRGB(img, contract.RectFromArray(sd.GoldClaimROI))
	if mr >= sd.GoldRMin && mg >= sd.GoldGMin && mb >= sd.GoldBMin {
		return true
	}
	// 兼容 2 钮结算页（领取奖励居中 x≈803，跨 [695..910]）与 3 钮结算页（x≈865，跨 [755..975]），
	// 按金像素总数判定，避免右侧暗背景或深色按钮文字拉低均值导致漏检。
	return countGoldClaimPixels(img, contract.Rect{X: 705, Y: 640, W: 265, H: 38}, 115) >= 2000
}

// IsThreeButtonSettlement 区分 3 钮结算页（14w_check.png：跳过并退出 322 / 重新挑战 640 / 领取奖励 865）
// 与 2 钮结算页（14z_stage5_result.png：跳过 485 / 领取奖励 803）；3 钮右侧 [915,644,50,28] 实测 1366 金像素，2 钮为 0。
func IsThreeButtonSettlement(img *image.RGBA, _ UILayout) bool {
	if img == nil {
		return false
	}
	return countGoldClaimPixels(img, contract.Rect{X: 915, Y: 644, W: 50, H: 28}, 120) >= 400
}

// IsStageSelected checks the bright green selected-stage left border in the coffeehouse lobby.
func IsStageSelected(img *image.RGBA, lay UILayout, stageIdx int) bool {
	lb := lay.Lobby
	if img == nil || lb.SelectedBorderXSlice[1] <= lb.SelectedBorderXSlice[0] || lb.SelectedBorderGreenMin <= 0 {
		return false
	}
	cy := int(math.Round(lb.StageCardY0 + float64(stageIdx)*lb.StageCardDY))
	b := img.Bounds()
	x0, x1 := max(lb.SelectedBorderXSlice[0], 0), min(lb.SelectedBorderXSlice[1], b.Dx())
	y0, y1 := max(cy-lb.SelectedBorderYHalf, 0), min(cy+lb.SelectedBorderYHalf, b.Dy())
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			if int(img.Pix[off+x*4+1]) >= lb.SelectedBorderGreenMin {
				return true
			}
		}
	}
	return false
}

// IsStageUnlocked 基于左侧关卡卡面亮度判定日常营业关卡是否已解锁（实机标定：已解锁 ~208–215 vs 未解锁 ~104，阈值 155）。
func IsStageUnlocked(img *image.RGBA, lay UILayout, stageIdx int) bool {
	if img == nil || stageIdx < 0 || stageIdx >= lay.Lobby.StageCount {
		return false
	}
	lb := lay.Lobby
	if lb.UnlockedXSlice[1] <= lb.UnlockedXSlice[0] || lb.UnlockedMeanMin <= 0 {
		return stageIdx == 0
	}
	yCenter := int(math.Round(lb.StageCardY0 + float64(stageIdx)*lb.StageCardDY))
	cardROI := contract.Rect{
		X: lb.UnlockedXSlice[0],
		Y: yCenter + lb.UnlockedYOffsets[0],
		W: lb.UnlockedXSlice[1] - lb.UnlockedXSlice[0],
		H: max(lb.UnlockedYOffsets[1]-lb.UnlockedYOffsets[0], 12),
	}
	return vision.MeanLuma(img, cardROI) >= lb.UnlockedMeanMin
}

// DetectHighestUnlockedStage 扫描全部日常营业关卡卡片，返回当前已解锁的最高关卡索引（0-based，至少返回 0）。
func DetectHighestUnlockedStage(img *image.RGBA, lay UILayout) int {
	for i := lay.Lobby.StageCount - 1; i >= 0; i-- {
		if IsStageUnlocked(img, lay, i) {
			return i
		}
	}
	return 0
}

// IsLobbyPeak 识别咖啡工坊「峰值营业」页签大厅（实机标定：峰值页签白底亮度 ~210、白像素 ~3900，日常页签暗底亮度 ~10）。
func IsLobbyPeak(img *image.RGBA, lay UILayout) bool {
	if img == nil {
		return false
	}
	peakROI := rectOrDefault(lay.Lobby.TabPeakROI, contract.Rect{X: 210, Y: 62, W: 145, H: 36})
	dailyROI := rectOrDefault(lay.Lobby.TabDailyROI, contract.Rect{X: 50, Y: 62, W: 145, H: 36})
	if vision.MeanLuma(img, peakROI) < 150.0 || vision.MeanLuma(img, dailyROI) > 45.0 {
		return false
	}
	b := img.Bounds()
	x0, y0 := max(peakROI.X, 0), max(peakROI.Y, 0)
	x1, y1 := min(peakROI.Right(), b.Dx()), min(peakROI.Bottom(), b.Dy())
	var whitePx int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if img.Pix[p] >= 185 && img.Pix[p+1] >= 185 && img.Pix[p+2] >= 185 {
				whitePx++
			}
		}
	}
	return whitePx >= 1500
}

// IsPeakStartUnlocked 判断峰值营业右下「开始制作」按钮是否为已解锁金色（实机标定：已解锁 ~4779 金色像素 vs 未解锁红底 ~136）。
func IsPeakStartUnlocked(img *image.RGBA, lay UILayout) bool {
	if img == nil {
		return false
	}
	startPt, ok := lay.Lobby.Points["peak_start"]
	if !ok {
		startPt = [2]int{1097, 627}
	}
	goldROI := contract.Rect{X: startPt[0] - 75, Y: startPt[1] - 18, W: 150, H: 36}
	return countGoldClaimPixels(img, goldROI, 115) >= 1200
}

func rectOrDefault(arr [4]int, def contract.Rect) contract.Rect {
	if arr[2] > 0 && arr[3] > 0 {
		return contract.RectFromArray(arr)
	}
	return def
}

// IsLobbyDaily identifies the coffeehouse daily lobby by verifying bright unlocked stage cards
// and a golden bottom-right start button while excluding dark active-match panels.
func IsLobbyDaily(img *image.RGBA, lay UILayout) bool {
	if img == nil || IsLobbyPeak(img, lay) {
		return false
	}
	lb := lay.Lobby
	startPt, ok := lb.Points["daily_start"]
	if !ok {
		return false
	}
	goldROI := contract.Rect{X: startPt[0] - 75, Y: startPt[1] - 18, W: 150, H: 36}
	if countGoldClaimPixels(img, goldROI, 115) < 120 {
		return false
	}
	if lb.UnlockedXSlice[1] > lb.UnlockedXSlice[0] && lb.UnlockedMeanMin > 0 {
		yCenter := int(math.Round(lb.StageCardY0))
		cardROI := contract.Rect{
			X: lb.UnlockedXSlice[0],
			Y: yCenter + lb.UnlockedYOffsets[0],
			W: lb.UnlockedXSlice[1] - lb.UnlockedXSlice[0],
			H: max(lb.UnlockedYOffsets[1]-lb.UnlockedYOffsets[0], 12),
		}
		if vision.MeanLuma(img, cardROI) < lb.UnlockedMeanMin*0.65 {
			return false
		}
	}
	return true
}

// IsNextButtonActive checks whether the Serve/Next button text is illuminated and clickable.
func IsNextButtonActive(img *image.RGBA, lay UILayout) bool {
	nb := lay.Match.NextButton
	if nb.ActiveROI[2] <= 0 || nb.ActiveROI[3] <= 0 || nb.ActiveGreenMaxMin <= 0 {
		return true
	}
	b := img.Bounds()
	x0, y0 := max(nb.ActiveROI[0], 0), max(nb.ActiveROI[1]-10, 0)
	x1, y1 := min(nb.ActiveROI[0]+nb.ActiveROI[2]+8, b.Dx()), min(nb.ActiveROI[1]+nb.ActiveROI[3]+20, b.Dy())
	var brightGreen int
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			if int(img.Pix[p+1]) >= nb.ActiveGreenMaxMin {
				brightGreen++
			}
		}
	}
	return brightGreen >= 10
}
