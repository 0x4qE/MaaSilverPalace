package coffeehouse

import (
	"image"
	"math"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type tileAnalysisSpec struct {
	tileCount  int
	cols       int
	scale      float64
	rw, rh     int
	trim       int
	kw, kh     int
	startSlot  int
	slotCount  int
	strideX    float64
	searchOff  int
	searchW    int
	isMixStep  bool
	minSat     float64
	cupThresh  float64
	primaryCnt int
}

func buildTileAnalysisSpec(lay UILayout, isMixStep bool) tileAnalysisSpec {
	grid := lay.Match.TileGrid
	tileCount := grid.StepTileCounts.Beans
	if isMixStep {
		tileCount = grid.StepTileCounts.Mix
	}
	scale := lay.Match.SelfTemplateScale
	if scale <= 0 {
		scale = 0.50
	}
	rw := max(int(math.Round(float64(lay.Match.TemplateResizeWH[0])*scale)), 6)
	rh := max(int(math.Round(float64(lay.Match.TemplateResizeWH[1])*scale)), 6)
	trim := 0
	if lay.Match.TemplateTrimPx > 0 {
		trim = max(int(math.Round(float64(lay.Match.TemplateTrimPx)*scale)), 1)
	}
	startSlot := 0
	if isMixStep {
		startSlot = 1
	}
	searchOff := max(int(math.Round(float64(lay.Match.OrderSlotHSVBoxXYWH[0])*scale))-4, 0)
	minSat := lay.Match.Thresholds.HSVMinSaturationMean
	if minSat <= 0 {
		minSat = 18.0
	}
	cupThresh := lay.Match.Thresholds.BeansSecondary
	if cupThresh <= 0 {
		cupThresh = 0.71
	}
	return tileAnalysisSpec{
		tileCount:  tileCount,
		cols:       max(grid.Cols, 1),
		scale:      scale,
		rw:         rw,
		rh:         rh,
		trim:       trim,
		kw:         max(rw-2*trim, 4),
		kh:         max(rh-2*trim, 4),
		startSlot:  startSlot,
		slotCount:  max(lay.Match.OrderSlotCount, 4),
		strideX:    lay.Match.OrderSlotStrideX * scale,
		searchOff:  searchOff,
		searchW:    max(int(math.Round(float64(lay.Match.OrderSlotStrideX)*scale*0.6)), 6),
		isMixStep:  isMixStep,
		minSat:     minSat,
		cupThresh:  cupThresh,
		primaryCnt: grid.BeansPrimaryCount,
	}
}

func buildSkipSlotMask(slotCount int, isMixStep bool, orderCtx *OrderContext) []bool {
	skipSlot := make([]bool, slotCount)
	if !isMixStep || orderCtx == nil {
		return skipSlot
	}
	if orderCtx.BeanSlot >= 0 && orderCtx.BeanSlot < slotCount {
		skipSlot[orderCtx.BeanSlot] = true
	}
	if orderCtx.CupSlot >= 0 && orderCtx.CupSlot < slotCount {
		skipSlot[orderCtx.CupSlot] = true
	}
	for _, s := range orderCtx.SkipSlots {
		if s >= 0 && s < slotCount {
			skipSlot[s] = true
		}
	}
	return skipSlot
}

func scanOrderSlots(img *image.RGBA, lay UILayout, slotCount, startSlot int, skipSlot []bool) ([]bool, int, [][]float64, []float64) {
	stripRect := contract.RectFromArray(lay.Match.OrderStripROI)
	hsvBox := lay.Match.OrderSlotHSVBoxXYWH
	slotOccupied := make([]bool, slotCount)
	slotHSV := make([][]float64, slotCount)
	slotSat := make([]float64, slotCount)
	occupiedCount := 0
	for s := range slotCount {
		sx := stripRect.X + int(math.Round(float64(s)*lay.Match.OrderSlotStrideX))
		box := contract.Rect{X: sx + hsvBox[0], Y: stripRect.Y + hsvBox[1], W: hsvBox[2], H: hsvBox[3]}
		slotOccupied[s] = isOrderSlotOccupied(img, box)
		if slotOccupied[s] {
			occupiedCount++
			if s >= startSlot && !skipSlot[s] {
				slotHSV[s], slotSat[s] = tileHSVHist(img, box)
			}
		}
	}
	return slotOccupied, occupiedCount, slotHSV, slotSat
}

func scoreOrderSlot(
	stripSmall *image.RGBA,
	s int,
	spec tileAnalysisSpec,
	tpls, step1Templates []CachedTileTemplate,
	slotHSV []float64,
	slotSat float64,
) []float64 {
	nxMax := max(stripSmall.Bounds().Dx()-spec.kw+1, 0)
	nyMax := max(stripSmall.Bounds().Dy()-spec.kh+1, 0)
	scores := make([]float64, spec.tileCount)
	x0 := max(int(math.Round(float64(s)*spec.strideX)), 0)
	if s == 0 && spec.searchOff >= 0 {
		x0 = 0
	}
	x1 := min(int(math.Round(float64(s)*spec.strideX))+spec.searchW, nxMax)
	if x1 <= x0 {
		x1 = min(x0+1, nxMax)
	}
	step1Best := make([]float64, len(step1Templates))
	for y := range nyMax {
		for x := x0; x < x1; x++ {
			pVec, ok := normalizeRGBPatch(stripSmall, x, y, spec.kw, spec.kh)
			if !ok {
				continue
			}
			updateMaxTileDots(pVec, tpls, scores)
			if spec.isMixStep && len(step1Templates) > 0 {
				updateMaxTileDots(pVec, step1Templates, step1Best)
			}
		}
	}
	bestMix := fuseSlotScores(scores, tpls, slotHSV, slotSat, spec.minSat, spec.isMixStep, spec.primaryCnt)
	if spec.isMixStep && len(step1Templates) > 0 && isStep1SlotMatch(step1Best, step1Templates, slotHSV, slotSat, spec.minSat, spec.cupThresh, bestMix, spec.primaryCnt) {
		clear(scores)
	}
	return scores
}

func updateMaxTileDots(pVec []float32, tpls []CachedTileTemplate, maxDots []float64) {
	for idx, tpl := range tpls {
		if !tpl.Valid || tpl.IsLocked || len(tpl.RGB) != len(pVec) {
			continue
		}
		if dot := float64(dotF32(pVec, tpl.RGB)); dot > maxDots[idx] {
			maxDots[idx] = dot
		}
	}
}

func fuseSlotScores(scores []float64, tpls []CachedTileTemplate, slotHSV []float64, slotSat, minSat float64, isMixStep bool, primaryCnt int) float64 {
	best := 0.0
	for idx, ncc := range scores {
		if ncc <= 0 {
			continue
		}
		// Step 1 第 2 排杯型（小杯/中杯/大杯）为低饱和灰黑玻璃轮廓，跨暖棕订单底与纯黑面板做 HSV 融合会产生误惩罚，直接采用纯 RGB 形状 NCC。
		fused := ncc
		if isMixStep || idx < primaryCnt {
			fused = FuseNCCHSV(ncc, slotSat, tpls[idx].MeanSat, cosineSim(slotHSV, tpls[idx].HSV), minSat)
		}
		scores[idx] = fused
		if fused > best {
			best = fused
		}
	}
	return best
}

func isStep1SlotMatch(step1Best []float64, step1Templates []CachedTileTemplate, slotHSV []float64, slotSat, minSat, cupThresh, bestMix float64, primaryCnt int) bool {
	bestStep1 := 0.0
	for j, stpl := range step1Templates {
		if step1Best[j] <= 0 {
			continue
		}
		fused := step1Best[j]
		if j < primaryCnt {
			fused = FuseNCCHSV(step1Best[j], slotSat, stpl.MeanSat, cosineSim(slotHSV, stpl.HSV), minSat)
		}
		if fused > bestStep1 {
			bestStep1 = fused
		}
	}
	return bestStep1 >= cupThresh && bestStep1 >= bestMix*0.98
}

func detectCupSlot(bestTileScore []float64, bestTileSlot []int, spec tileAnalysisSpec) int {
	if spec.isMixStep {
		return -1
	}
	cupSlot := -1
	bestCupScore := 0.0
	for idx := spec.primaryCnt; idx < spec.tileCount; idx++ {
		if bestTileSlot[idx] >= 1 && bestTileScore[idx] >= spec.cupThresh && bestTileScore[idx] > bestCupScore {
			bestCupScore = bestTileScore[idx]
			cupSlot = bestTileSlot[idx]
		}
	}
	return cupSlot
}

func buildTileObservations(img *image.RGBA, lay UILayout, tpls []CachedTileTemplate, bestScore []float64, bestSlot []int) []TileObservation {
	out := make([]TileObservation, len(tpls))
	for idx, tpl := range tpls {
		score, slot, selected := bestScore[idx], bestSlot[idx], false
		if tpl.IsLocked {
			score, slot = 0, -1
		} else {
			selected = isTileSelected(img, tpl.Center.X, tpl.Center.Y, lay)
		}
		out[idx] = TileObservation{
			Index:    idx,
			Center:   tpl.Center,
			Selected: selected,
			BestSlot: slot,
			Score:    score,
		}
	}
	return out
}

// AnalyzeTilesWithOrder 执行 Step 1/Step 2 订单栏匹配，维护每单 Step 1 槽位状态、
// Step 2 咖啡豆/杯型模板消歧，并抑制带锁配料格。
func AnalyzeTilesWithOrder(img *image.RGBA, lay UILayout, isMixStep bool, orderCtx *OrderContext) TileAnalysisResult {
	spec := buildTileAnalysisSpec(lay, isMixStep)
	stripRect := contract.RectFromArray(lay.Match.OrderStripROI)
	swStrip := max(int(math.Round(float64(stripRect.W)*spec.scale)), spec.kw)
	shStrip := max(int(math.Round(float64(stripRect.H)*spec.scale)), spec.kh)
	stripSmall := vision.ResizeRGBA(vision.CropRGBA(img, stripRect), swStrip, shStrip)

	skipSlot := buildSkipSlotMask(spec.slotCount, isMixStep, orderCtx)
	slotOccupied, occupiedCount, slotHSV, slotSat := scanOrderSlots(img, lay, spec.slotCount, spec.startSlot, skipSlot)
	var cachedClean []CachedTileTemplate
	if orderCtx != nil {
		cachedClean = orderCtx.CleanTemplates
	}
	tpls, cleanOut := ExtractTileTemplatesWithCache(img, lay, spec.tileCount, spec.cols, spec.rw, spec.rh, spec.trim, spec.kw, spec.kh, cachedClean)

	var step1Templates []CachedTileTemplate
	if orderCtx != nil {
		step1Templates = orderCtx.Step1Templates
	}
	slotScores := make([][]float64, spec.slotCount)
	for s := range spec.slotCount {
		if s >= spec.startSlot && slotOccupied[s] && !skipSlot[s] {
			slotScores[s] = scoreOrderSlot(stripSmall, s, spec, tpls, step1Templates, slotHSV[s], slotSat[s])
		} else {
			slotScores[s] = make([]float64, spec.tileCount)
		}
	}

	bestTileScore, bestTileSlot := assignSlotWinners(slotScores, slotOccupied, spec.tileCount, spec.startSlot, spec.primaryCnt, isMixStep)
	res := TileAnalysisResult{
		Tiles:          buildTileObservations(img, lay, tpls, bestTileScore, bestTileSlot),
		OccupiedMask:   slotOccupied,
		OccupiedCount:  occupiedCount,
		CupSlot:        detectCupSlot(bestTileScore, bestTileSlot, spec),
		CleanTemplates: cleanOut,
	}
	if !isMixStep {
		res.Step1Templates = cleanOut
	}
	return res
}

// ExtractTileTemplatesWithCache 仅对未选中格子刷新模板；已选中格子优先复用先前缓存的干净未选中模板，
// 防止点击后出现的右上角亮色勾选框（✓）污染 RGB NCC 与 HSV 直方图导致分数骤降触发误取消或横跳。
func ExtractTileTemplatesWithCache(img *image.RGBA, lay UILayout, tileCount, cols, rw, rh, trim, kw, kh int, cached []CachedTileTemplate) ([]CachedTileTemplate, []CachedTileTemplate) {
	grid := lay.Match.TileGrid
	out := make([]CachedTileTemplate, tileCount)
	clean := make([]CachedTileTemplate, tileCount)
	for idx := range tileCount {
		if idx < len(cached) && cached[idx].Valid {
			clean[idx] = cached[idx]
		}
		r := idx / cols
		c := idx % cols
		cx := int(math.Round(grid.OriginXY[0] + float64(c)*grid.StepXY[0]))
		cy := int(math.Round(grid.OriginXY[1] + float64(r)*grid.StepXY[1]))
		locked := IsTileLocked(img, cx, cy, lay)
		selected := !locked && isTileSelected(img, cx, cy, lay)
		if selected && clean[idx].Valid && !clean[idx].IsLocked && len(clean[idx].RGB) == kw*kh*3 {
			reused := clean[idx]
			reused.Center = contract.Point{X: cx, Y: cy}
			out[idx] = reused
			continue
		}
		tileROI := contract.Rect{
			X: cx - grid.HalfSizeXY[0],
			Y: cy - grid.HalfSizeXY[1],
			W: grid.HalfSizeXY[0] * 2,
			H: grid.HalfSizeXY[1] * 2,
		}
		resized := vision.ResizeRGBA(vision.CropRGBA(img, tileROI), rw, rh)
		cropped := vision.CropRGBA(resized, contract.Rect{X: trim, Y: trim, W: kw, H: kh})
		vec, ok := normalizeRGBVec(cropped, kw, kh)
		innerHalfX := max(grid.HalfSizeXY[0]-10, 12)
		innerHalfY := max(grid.HalfSizeXY[1]-11, 12)
		hsv, sat := tileHSVHist(img, contract.Rect{
			X: cx - innerHalfX, Y: cy - innerHalfY, W: innerHalfX * 2, H: innerHalfY * 2,
		})
		tpl := CachedTileTemplate{
			Index:    idx,
			Center:   contract.Point{X: cx, Y: cy},
			RGB:      vec,
			Valid:    ok,
			HSV:      hsv,
			MeanSat:  sat,
			IsLocked: locked,
		}
		out[idx] = tpl
		if !selected && !locked && ok {
			clean[idx] = tpl
		}
	}
	return out, clean
}

// ScanQueuedOrder2 在第 1 单（OrderStripROI）正下方扫描队列第 2 单的订单条，
// 复用已缓存的干净 Step 1（咖啡豆/杯型）模板提前预判下一杯需求，消除 2->1 滑动动画等待。
func ScanQueuedOrder2(img *image.RGBA, lay UILayout, step1Clean []CachedTileTemplate) QueuedOrderHint {
	if img == nil || len(step1Clean) < lay.Match.TileGrid.BeansPrimaryCount {
		return QueuedOrderHint{BeanIdx: -1, CupIdx: -1}
	}
	spec := buildTileAnalysisSpec(lay, false)
	validBeans := 0
	for i := 0; i < min(spec.primaryCnt, len(step1Clean)); i++ {
		if step1Clean[i].Valid && !step1Clean[i].IsLocked && len(step1Clean[i].RGB) == spec.kw*spec.kh*3 {
			validBeans++
		}
	}
	if validBeans == 0 {
		return QueuedOrderHint{BeanIdx: -1, CupIdx: -1}
	}

	strip1 := contract.RectFromArray(lay.Match.OrderStripROI)
	b := img.Bounds()
	// 订单卡片高度约 80~96px，队列第 2 单位于第 1 单底缘下方（y ∈ [strip1.Bottom()+8, strip1.Bottom()+130]）。
	yStart := strip1.Bottom() + 8
	yLimit := min(strip1.Bottom()+130, b.Dy()-strip1.H)
	if yLimit < yStart {
		return QueuedOrderHint{BeanIdx: -1, CupIdx: -1}
	}

	hsvBox := lay.Match.OrderSlotHSVBoxXYWH
	beanThreshold := max(lay.Match.Thresholds.BeansPrimary+0.03, 0.72)
	cupThreshold := max(lay.Match.Thresholds.BeansSecondary+0.04, 0.72)

	bestHint := QueuedOrderHint{BeanIdx: -1, CupIdx: -1}
	for y := yStart; y <= yLimit; y += 4 {
		// 使用不受右侧槽位内容影响的上下暗框边缘检测订单卡，避免 3/4 槽订单覆盖卡片右侧误漏检第 2 单。
		topDark := darkFraction(img, contract.Rect{X: strip1.X + 8, Y: y + 5, W: strip1.W - 20, H: 8}, 52, 2)
		botDark := darkFraction(img, contract.Rect{X: strip1.X + 8, Y: y + 70, W: strip1.W - 20, H: 8}, 52, 2)
		if topDark < 0.55 || botDark < 0.45 {
			continue
		}
		slot0Box := contract.Rect{X: strip1.X + hsvBox[0], Y: y + hsvBox[1], W: hsvBox[2], H: hsvBox[3]}
		if !isOrderSlotOccupied(img, slot0Box) {
			continue
		}
		stripRect := contract.Rect{X: strip1.X, Y: y, W: strip1.W, H: strip1.H}
		swStrip := max(int(math.Round(float64(stripRect.W)*spec.scale)), spec.kw)
		shStrip := max(int(math.Round(float64(stripRect.H)*spec.scale)), spec.kh)
		stripSmall := vision.ResizeRGBA(vision.CropRGBA(img, stripRect), swStrip, shStrip)

		slot0HSV, slot0Sat := tileHSVHist(img, slot0Box)
		scores0 := scoreOrderSlot(stripSmall, 0, spec, step1Clean, nil, slot0HSV, slot0Sat)
		bIdx, bScore := -1, 0.0
		for i := 0; i < min(spec.primaryCnt, len(scores0)); i++ {
			if scores0[i] > bScore {
				bIdx, bScore = i, scores0[i]
			}
		}
		if bIdx < 0 || bScore < beanThreshold || bScore <= bestHint.BeanScore {
			continue
		}
		// 顺便检查队列第 2 单是否存在其他槽位及最高分达标杯型（槽位 1..3）。
		cIdx, cScore := -1, 0.0
		hasOtherSlots := false
		for s := 1; s < spec.slotCount; s++ {
			sx := stripRect.X + int(math.Round(float64(s)*lay.Match.OrderSlotStrideX))
			sBox := contract.Rect{X: sx + hsvBox[0], Y: y + hsvBox[1], W: hsvBox[2], H: hsvBox[3]}
			if !isOrderSlotOccupied(img, sBox) {
				continue
			}
			hasOtherSlots = true
			sHSV, sSat := tileHSVHist(img, sBox)
			sScores := scoreOrderSlot(stripSmall, s, spec, step1Clean, nil, sHSV, sSat)
			for i := spec.primaryCnt; i < len(sScores); i++ {
				if sScores[i] >= cupThreshold && sScores[i] > cScore {
					cIdx, cScore = i, sScores[i]
				}
			}
		}
		bestHint = QueuedOrderHint{
			Valid:         true,
			BeanIdx:       bIdx,
			CupIdx:        cIdx,
			HasOtherSlots: hasOtherSlots,
			StripY:        y,
			BeanScore:     bScore,
			CupScore:      cScore,
		}
	}
	return bestHint
}

// IsTileLocked 检测暗化背景上居中的白色锁头图标
