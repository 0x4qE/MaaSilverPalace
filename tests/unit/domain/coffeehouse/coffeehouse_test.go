package coffeehouse_test

import (
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/coffeehouse"
)

func TestLoadCoffeehouseLayoutAndStateClassification(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatalf("LoadLayout(%s) failed: %v", dataDir, err)
	}
	if lay.Lobby.StageCount != 7 || len(lay.Lobby.Points) == 0 {
		t.Fatalf("expected 7 coffeehouse stages and lobby points, got count=%d", lay.Lobby.StageCount)
	}

	// 合成 720p 结算页帧（金色领奖按钮 + 暗色跳过按钮）。
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			frame.SetRGBA(x, y, color.RGBA{R: 30, G: 30, B: 30, A: 255})
		}
	}
	fillROI := func(arr [4]int, c color.RGBA) {
		for y := arr[1]; y < arr[1]+arr[3]; y++ {
			for x := arr[0]; x < arr[0]+arr[2]; x++ {
				frame.SetRGBA(x, y, c)
			}
		}
	}
	fillROI(lay.Match.SettlementDetector.GoldClaimROI, color.RGBA{R: 225, G: 195, B: 140, A: 255})
	fillROI(lay.Match.SettlementDetector.SkipBtnROI, color.RGBA{R: 25, G: 25, B: 28, A: 255})
	if st := coffeehouse.ClassifyState(frame, lay); st != coffeehouse.StateSettlementReward {
		t.Fatalf("ClassifyState(settlement frame) = %q, want %q", st, coffeehouse.StateSettlementReward)
	}
	// gold_claim_roi 内的小面积暖色噪点不得误判为结算页。
	speck := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			speck.SetRGBA(x, y, color.RGBA{R: 28, G: 24, B: 22, A: 255})
		}
	}
	gr := lay.Match.SettlementDetector.GoldClaimROI
	fillROI2 := func(x, y, w, h int, c color.RGBA) {
		for yy := y; yy < y+h; yy++ {
			for xx := x; xx < x+w; xx++ {
				speck.SetRGBA(xx, yy, c)
			}
		}
	}
	fillROI2(gr[0], gr[1], 12, 10, color.RGBA{R: 230, G: 200, B: 140, A: 255})
	if st := coffeehouse.ClassifyState(speck, lay); st == coffeehouse.StateSettlementReward {
		t.Fatalf("warm speck must NOT classify as StateSettlementReward")
	}
}

func TestTileClickPlanningAndHeatFoamQTEPhysics(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 未选中的命中格应点击该格；全部已选中则推进下一步。
	tiles := []coffeehouse.TileObservation{
		{Index: 0, Center: contract.Point{X: 1003, Y: 178}, Selected: false, BestSlot: 0, Score: 0.91},
		{Index: 1, Center: contract.Point{X: 1100, Y: 178}, Selected: false, BestSlot: -1, Score: 0.25},
	}
	d1 := coffeehouse.PlanTileClicks(tiles, lay, false)
	if d1.Kind != coffeehouse.DecisionClickTile || d1.ClickXY.X != 1003 {
		t.Fatalf("PlanTileClicks expected DecisionClickTile at (1003,178), got %+v", d1)
	}
	tiles[0].Selected = true
	d2 := coffeehouse.PlanTileClicks(tiles, lay, false)
	if d2.Kind != coffeehouse.DecisionServeNext {
		t.Fatalf("PlanTileClicks when all matched tiles selected expected DecisionServeNext, got %+v", d2)
	}

	// 奶泡 QTE 金色区间检测与速度提前量触发判定。
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			frame.SetRGBA(x, y, color.RGBA{R: 24, G: 24, B: 28, A: 255})
		}
	}
	bar := lay.Match.QTE.Foam.BarROI
	for y := 320; y < 352; y++ {
		for x := bar[0]; x < bar[0]+bar[2]; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: 235, G: 190, B: 90, A: 255})
		}
	}
	goldY, ok := coffeehouse.DetectFoamGoldBandCenter(frame, lay)
	if !ok || goldY < 330 || goldY > 342 {
		t.Fatalf("DetectFoamGoldBandCenter = (%.1f, %v), expected ~336", goldY, ok)
	}
	// 指针以 +10 px/帧向下逼近 goldY=336，从 329 预测落点位于容差内，应立即触发。
	if !coffeehouse.ShouldTriggerFoamSpace(goldY, 329.0, 319.0, true, lay) {
		t.Fatal("ShouldTriggerFoamSpace should fire when lead-compensated arrow enters gold band")
	}
	if coffeehouse.ShouldTriggerFoamSpace(goldY, 220.0, 210.0, true, lay) {
		t.Fatal("ShouldTriggerFoamSpace must not fire far away from gold band")
	}

	// 咖啡工坊标准营业大厅帧必须稳定识别为 StateLobbyDaily。
	lobby := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			lobby.SetRGBA(x, y, color.RGBA{R: 150, G: 145, B: 140, A: 255})
		}
	}
	for y := 605; y < 638; y++ {
		for x := 1040; x < 1185; x++ {
			lobby.SetRGBA(x, y, color.RGBA{R: 230, G: 198, B: 138, A: 255})
		}
	}
	for y := 142; y < 170; y++ {
		for x := 187; x < 225; x++ {
			lobby.SetRGBA(x, y, color.RGBA{R: 195, G: 190, B: 185, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(lobby, lay); st != coffeehouse.StateLobbyDaily {
		t.Fatalf("ClassifyState(lobby) = %q, want %q", st, coffeehouse.StateLobbyDaily)
	}
}

func TestPlanTileClicks_SyrupAndCupRadioExclusivityNoPingPong(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	// 调制步骤中糖浆格 3 与格 4 均高于阈值时，仅选择得分更高的格 4，选中后直接推进下一步避免来回互切。
	mixTiles := []coffeehouse.TileObservation{
		{Index: 0, Center: contract.Point{X: 1003, Y: 179}, Score: 0.35},
		{Index: 1, Center: contract.Point{X: 1100, Y: 179}, Score: 0.25},
		{Index: 2, Center: contract.Point{X: 1197, Y: 179}, Score: 0.30},
		{Index: 3, Center: contract.Point{X: 1003, Y: 329}, Selected: true, Score: 0.72},
		{Index: 4, Center: contract.Point{X: 1100, Y: 329}, Selected: false, Score: 0.84},
		{Index: 5, Center: contract.Point{X: 1197, Y: 329}, Selected: false, Score: 0.61},
		{Index: 6, Center: contract.Point{X: 1003, Y: 480}, Selected: false, Score: 0.20},
	}
	d1 := coffeehouse.PlanTileClicks(mixTiles, lay, true)
	if d1.Kind != coffeehouse.DecisionClickTile || d1.TileIndex != 4 {
		t.Fatalf("expected ClickTile(4) for best syrup, got %+v", d1)
	}
	// 点击格 4 会单选取消格 3，下一拍必须直接决策 DecisionServeNext。
	mixTiles[3].Selected = false
	mixTiles[4].Selected = true
	d2 := coffeehouse.PlanTileClicks(mixTiles, lay, true)
	if d2.Kind != coffeehouse.DecisionServeNext {
		t.Fatalf("expected DecisionServeNext after best syrup selected (no ping-pong), got %+v", d2)
	}
	// HSV 融合得分应清晰区分同色与异色糖浆。
	if coffeehouse.FuseNCCHSV(0.73, 88.0, 30.0, 0.89, 18.0) <= coffeehouse.FuseNCCHSV(0.72, 88.0, 20.0, 0.51, 18.0)+0.12 {
		t.Fatal("expected FuseNCCHSV to cleanly separate matching vs mismatched colored syrups")
	}
}

func loadTestPNG(t *testing.T, rel string) *image.RGBA {
	t.Helper()
	p := filepath.Clean(filepath.Join("..", "..", "..", "..", rel))
	f, err := os.Open(p)
	if err != nil {
		t.Skipf("capture %s unavailable: %v", p, err)
		return nil
	}
	defer func() { _ = f.Close() }()
	src, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	rgba := image.NewRGBA(src.Bounds())
	draw.Draw(rgba, rgba.Bounds(), src, src.Bounds().Min, draw.Src)
	return rgba
}

func TestHighDiffMultiOrder_Scale50_LockedSuppression_CupDisambiguation_AndResetUndo(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if lay.Match.SelfTemplateScale != 0.5 {
		t.Fatalf("expected self_template_scale=0.5, got %.2f", lay.Match.SelfTemplateScale)
	}

	// 1. 实机截图校验：锁定糖浆/雪顶（3..6）被抑制，未锁定格（0..2 及步骤 1 的 0..5）正常保留。
	if mixImg := loadTestPNG(t, "docs/captures/coffeehouse/live_match_03_step1_mix.png"); mixImg != nil {
		res := coffeehouse.AnalyzeTilesWithOrder(mixImg, lay, true, nil)
		for _, idx := range []int{3, 4, 5, 6} {
			if !coffeehouse.IsTileLocked(mixImg, res.Tiles[idx].Center.X, res.Tiles[idx].Center.Y, lay) || res.Tiles[idx].Score != 0 {
				t.Fatalf("locked mix tile %d must be detected as locked with Score=0, got score=%.3f", idx, res.Tiles[idx].Score)
			}
		}
		for _, idx := range []int{0, 1, 2} {
			if coffeehouse.IsTileLocked(mixImg, res.Tiles[idx].Center.X, res.Tiles[idx].Center.Y, lay) {
				t.Fatalf("unlocked mix tile %d falsely flagged as locked", idx)
			}
		}
		decLive := coffeehouse.PlanTileClicks(res.Tiles, lay, true)
		if res.Tiles[0].BestSlot != 1 || decLive.Kind != coffeehouse.DecisionClickTile || decLive.TileIndex != 0 {
			t.Fatalf("expected PlanTileClicks to click milk tile 0 on live_match_03_step1_mix, got tile=%+v dec=%+v", res.Tiles[0], decLive)
		}
	}
	if beansImg := loadTestPNG(t, "docs/captures/coffeehouse/live_match_01_step0_beans.png"); beansImg != nil {
		res := coffeehouse.AnalyzeTilesWithOrder(beansImg, lay, false, nil)
		for idx := range 6 {
			if coffeehouse.IsTileLocked(beansImg, res.Tiles[idx].Center.X, res.Tiles[idx].Center.Y, lay) {
				t.Fatalf("unlocked beans/cup tile %d falsely flagged as locked", idx)
			}
		}
	}

	// 2. 步骤 1 杯型模板消歧：禁止步骤 2 的调制格误匹配到步骤 1 已识别的杯型槽位。
	synth := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			synth.SetRGBA(x, y, color.RGBA{R: 28, G: 28, B: 32, A: 255})
		}
	}
	paintPattern := func(cx, cy int, isCup bool, sc float64) {
		rLim := int(math.Round(14.0 * sc))
		wLim := int(math.Round(11.0 * sc))
		hLim := int(math.Round(22.0 * sc))
		bLim := int(math.Round(24.0 * sc))
		for dy := -bLim; dy <= bLim; dy++ {
			for dx := -bLim; dx <= bLim; dx++ {
				if isCup {
					if dx*dx+dy*dy <= rLim*rLim && (dx < -4 || dx > 4 || dy > 6) {
						synth.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 180, G: 190, B: 210, A: 255})
					}
				} else {
					if dx >= -wLim && dx <= wLim && dy >= -hLim && dy <= hLim {
						synth.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 235, G: 235, B: 230, A: 255})
					}
				}
			}
		}
	}
	stripX := lay.Match.OrderStripROI[0] + lay.Match.OrderSlotHSVBoxXYWH[0] + lay.Match.OrderSlotHSVBoxXYWH[2]/2
	stripY := lay.Match.OrderStripROI[1] + lay.Match.OrderSlotHSVBoxXYWH[1] + lay.Match.OrderSlotHSVBoxXYWH[3]/2
	paintPattern(stripX, stripY, true, 0.75)
	paintPattern(stripX+int(lay.Match.OrderSlotStrideX), stripY, true, 0.75)
	paintPattern(stripX+2*int(lay.Match.OrderSlotStrideX), stripY, false, 0.75)
	paintPattern(1003, 179, false, 1.0)
	paintPattern(1100, 179, true, 1.0)

	step1Tpls, _ := coffeehouse.ExtractTileTemplatesWithCache(synth, lay, 6, 3, 26, 27, 2, 22, 23, nil)
	step1CupOnly := []coffeehouse.CachedTileTemplate{step1Tpls[1]}
	step1CupOnly[0].Index = 3
	analysis := coffeehouse.AnalyzeTilesWithOrder(synth, lay, true, &coffeehouse.OrderContext{
		BeanSlot:       0,
		CupSlot:        -1,
		Step1Templates: step1CupOnly,
	})
	if analysis.Tiles[1].BestSlot == 1 {
		t.Fatalf("Step 2 must not assign slot 1 (cup) to mix tile 1 when Step 1 cup template matches slot 1: %+v", analysis.Tiles[1])
	}
	if analysis.Tiles[0].BestSlot != 2 {
		t.Fatalf("expected milk tile 0 to match slot 2 cleanly, got %+v", analysis.Tiles[0])
	}

	// 3. RefineMatchDecision 门禁：存在已占用配料槽位但零命中时，禁止直接出杯。
	emptyAnalysis := coffeehouse.TileAnalysisResult{
		Tiles:         []coffeehouse.TileObservation{{Index: 0, BestSlot: -1, Score: 0.1}},
		OccupiedMask:  []bool{true, true, false, false},
		OccupiedCount: 2,
	}
	nxt := lay.Match.NextButton.ClickXY
	serveDec := coffeehouse.TileDecision{Kind: coffeehouse.DecisionServeNext, TileIndex: -1, ClickXY: contract.Point{X: nxt[0], Y: nxt[1]}}
	guarded, _, _ := coffeehouse.RefineMatchDecision(coffeehouse.StateMatchStepMix, lay, emptyAnalysis, serveDec, &coffeehouse.OrderContext{BeanSlot: 0, CupSlot: -1})
	if guarded.Kind != coffeehouse.DecisionWait {
		t.Fatalf("RefineMatchDecision must forbid ServeNext when occupiedSlots>0 && matchedCnt==0, got %+v", guarded)
	}
}

func TestCoffeehouse_InterferenceRecovery_WrongMixUnselect(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 外部干扰误选了低分调制格 1：应先取消选中格 1。
	mixTiles := []coffeehouse.TileObservation{
		{Index: 0, Center: contract.Point{X: 1003, Y: 179}, Selected: false, BestSlot: 1, Score: 0.80},
		{Index: 1, Center: contract.Point{X: 1100, Y: 179}, Selected: true, BestSlot: -1, Score: 0.25},
		{Index: 2, Center: contract.Point{X: 1197, Y: 179}, Selected: false, BestSlot: -1, Score: 0.20},
	}
	dUnselect := coffeehouse.PlanTileClicks(mixTiles, lay, true)
	if dUnselect.Kind != coffeehouse.DecisionClickTile || dUnselect.TileIndex != 1 {
		t.Fatalf("expected PlanTileClicks to unselect wrong Mix tile 1, got %+v", dUnselect)
	}

	// 2. 订单无需杯型但误选了杯型格 4：应优先取消选中格 4。
	beansTiles := []coffeehouse.TileObservation{
		{Index: 0, Center: contract.Point{X: 1003, Y: 179}, Selected: true, BestSlot: 0, Score: 0.92},
		{Index: 1, Center: contract.Point{X: 1100, Y: 179}, Selected: false, BestSlot: -1, Score: 0.15},
		{Index: 2, Center: contract.Point{X: 1197, Y: 179}, Selected: false, BestSlot: -1, Score: 0.20},
		{Index: 3, Center: contract.Point{X: 1003, Y: 329}, Selected: false, BestSlot: -1, Score: 0.20},
		{Index: 4, Center: contract.Point{X: 1100, Y: 329}, Selected: true, BestSlot: -1, Score: 0.22},
		{Index: 5, Center: contract.Point{X: 1197, Y: 329}, Selected: false, BestSlot: -1, Score: 0.18},
	}
	dCupUnselect := coffeehouse.PlanTileClicks(beansTiles, lay, false)
	if dCupUnselect.Kind != coffeehouse.DecisionClickTile || dCupUnselect.TileIndex != 4 {
		t.Fatalf("expected PlanTileClicks to unselect spurious cup tile 4, got %+v", dCupUnselect)
	}

	// 3. 2->1 滑动过渡帧（第 1 单无置信豆子命中）：严禁撤回已抢先点选的豆子或杯型。
	slidingTiles := []coffeehouse.TileObservation{
		{Index: 0, Center: contract.Point{X: 1003, Y: 179}, Selected: true, BestSlot: 0, Score: 0.30},
		{Index: 1, Center: contract.Point{X: 1100, Y: 179}, Selected: false, BestSlot: -1, Score: 0.42},
		{Index: 2, Center: contract.Point{X: 1197, Y: 179}, Selected: false, BestSlot: -1, Score: 0.20},
		{Index: 3, Center: contract.Point{X: 1003, Y: 329}, Selected: true, BestSlot: -1, Score: 0.15},
		{Index: 4, Center: contract.Point{X: 1100, Y: 329}, Selected: false, BestSlot: -1, Score: 0.10},
		{Index: 5, Center: contract.Point{X: 1197, Y: 329}, Selected: false, BestSlot: -1, Score: 0.12},
	}
	dKeep := coffeehouse.PlanTileClicks(slidingTiles, lay, false)
	if dKeep.Kind != coffeehouse.DecisionServeNext {
		t.Fatalf("expected PlanTileClicks to preserve preclicked bean/cup during 2->1 slide, got %+v", dKeep)
	}
}

func TestScanQueuedOrder2_FrameBandsAndOtherSlots(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	buildScene := func(fillSlots23 bool) (*image.RGBA, []coffeehouse.CachedTileTemplate) {
		img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
		for y := range 720 {
			for x := range 1280 {
				img.SetRGBA(x, y, color.RGBA{R: 130, G: 95, B: 75, A: 255})
			}
		}
		strip1 := lay.Match.OrderStripROI
		// 右侧 Step 1 选豆面板在实机中为深炭黑底（x >= 958, y >= 90），避免暖棕背景污染 tileHSVHist。
		for y := 90; y < 720; y++ {
			for x := 958; x < 1280; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 28, G: 24, B: 22, A: 255})
			}
		}
		// 画第 2 单暗底卡片（y=248..328）。
		cardY := 248
		for y := cardY; y < cardY+strip1[3]; y++ {
			for x := strip1[0]; x < strip1[0]+strip1[2]; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 28, G: 24, B: 22, A: 255})
			}
		}
		// 在格 0（1003,179）和第 2 单 slot0 按实机缩放比例（0.76x）绘制相同的蓝色豆袋图案。
		paintBean := func(cx, cy int, sc float64) {
			rx := int(math.Round(11.0 * sc))
			ry := int(math.Round(20.0 * sc))
			for dy := -ry; dy <= ry; dy++ {
				for dx := -rx; dx <= rx; dx++ {
					img.SetRGBA(cx+dx, cy+dy, color.RGBA{R: 45, G: 115, B: 235, A: 255})
				}
			}
		}
		paintBean(1003, 179, 1.0)
		hsvBox := lay.Match.OrderSlotHSVBoxXYWH
		s0cx := strip1[0] + hsvBox[0] + hsvBox[2]/2
		s0cy := cardY + hsvBox[1] + hsvBox[3]/2
		paintBean(s0cx, s0cy, 0.76)
		if fillSlots23 {
			// 填满 slot 2 与 slot 3 高亮像素（旧版 cardRightDark 会低于 0.55 而漏检）。
			for s := 2; s < 4; s++ {
				scx := strip1[0] + int(math.Round(float64(s)*lay.Match.OrderSlotStrideX)) + hsvBox[0] + hsvBox[2]/2
				for dy := -18; dy <= 18; dy++ {
					for dx := -22; dx <= 22; dx++ {
						img.SetRGBA(scx+dx, s0cy+dy, color.RGBA{R: 235, G: 220, B: 195, A: 255})
					}
				}
			}
		}
		tpls, _ := coffeehouse.ExtractTileTemplatesWithCache(img, lay, 6, 3, 26, 27, 2, 22, 23, nil)
		return img, tpls
	}

	img4, tpls4 := buildScene(true)
	h4 := coffeehouse.ScanQueuedOrder2(img4, lay, tpls4)
	if !h4.Valid || h4.BeanIdx != 0 || !h4.HasOtherSlots {
		t.Fatalf("expected 4-slot bright Order 2 detected with HasOtherSlots=true, got %+v", h4)
	}
	img1, tpls1 := buildScene(false)
	h1 := coffeehouse.ScanQueuedOrder2(img1, lay, tpls1)
	if !h1.Valid || h1.BeanIdx != 0 || h1.HasOtherSlots {
		t.Fatalf("expected 1-slot bean-only Order 2 detected with HasOtherSlots=false, got %+v", h1)
	}
}

func TestHeatQTE_InitialBlackBarDetection_AndGoalMarkRelease(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 全暗加载黑屏必须保持 StateUnknown，不得误判为火候 QTE。
	blankDark := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			blankDark.SetRGBA(x, y, color.RGBA{R: 12, G: 12, B: 14, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(blankDark, lay); st != coffeehouse.StateUnknown {
		t.Fatalf("blank dark frame classified as %q, want StateUnknown", st)
	}

	// 2. 火候 QTE 初始空条（零红像素、暗色竖轨 [845..859]、y=294..304 处存在「精确火候」标）。
	heatInit := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			heatInit.SetRGBA(x, y, color.RGBA{R: 90, G: 85, B: 80, A: 255})
		}
	}
	for y := 200; y <= 490; y++ {
		for x := 847; x <= 857; x++ {
			heatInit.SetRGBA(x, y, color.RGBA{R: 10, G: 10, B: 12, A: 255})
		}
	}
	for y := 293; y <= 305; y++ {
		for x := 882; x <= 955; x++ {
			c := color.RGBA{R: 25, G: 25, B: 28, A: 255}
			if x >= 895 && x <= 912 {
				c = color.RGBA{R: 235, G: 235, B: 235, A: 255}
			}
			heatInit.SetRGBA(x, y, c)
		}
	}
	if st := coffeehouse.ClassifyState(heatInit, lay); st != coffeehouse.StateMatchQTEHeat {
		t.Fatalf("initial heat QTE frame (0 red) = %q, want %q", st, coffeehouse.StateMatchQTEHeat)
	}
	goalY, okGoal := coffeehouse.DetectHeatMarkY(heatInit, lay)
	if !okGoal || math.Abs(goalY-299.0) > 2.0 {
		t.Fatalf("DetectHeatMarkY = (%.1f, %v), want ~299.0", goalY, okGoal)
	}
	if done, _ := coffeehouse.ShouldReleaseHeat(heatInit, lay, goalY, true); done {
		t.Fatal("ShouldReleaseHeat must be false when bar has zero red fill")
	}

	// 3. 上升红色填充到达 y=308（距 goalY=299 在 12px 提前量内）应触发松手。
	for y := 308; y <= 524; y++ {
		for x := 847; x <= 857; x++ {
			heatInit.SetRGBA(x, y, color.RGBA{R: 215, G: 50, B: 40, A: 255})
		}
	}
	if done, _ := coffeehouse.ShouldReleaseHeat(heatInit, lay, goalY, true); !done {
		t.Fatal("ShouldReleaseHeat should trigger once red top rises to goalY+12")
	}

	// 3b. 暖奶油色上升填充与顶部红色杂点共存时：保持火候态、忽略顶部杂点不误早放，上升至 goalY+12 后准确松手。
	heatCream := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			heatCream.SetRGBA(x, y, color.RGBA{R: 90, G: 85, B: 80, A: 255})
		}
	}
	for y := 185; y <= 524; y++ {
		for x := 847; x <= 857; x++ {
			heatCream.SetRGBA(x, y, color.RGBA{R: 8, G: 8, B: 10, A: 255})
		}
	}
	for y := 228; y <= 242; y++ {
		for x := 882; x <= 955; x++ {
			c := color.RGBA{R: 22, G: 22, B: 25, A: 255}
			if x >= 895 && x <= 918 {
				c = color.RGBA{R: 235, G: 235, B: 235, A: 255}
			}
			heatCream.SetRGBA(x, y, c)
		}
	}
	for y := 233; y <= 237; y++ {
		for x := 847; x <= 857; x++ {
			heatCream.SetRGBA(x, y, color.RGBA{R: 135, G: 135, B: 135, A: 255})
		}
	}
	for y := 188; y <= 194; y++ {
		for x := 847; x <= 857; x++ {
			heatCream.SetRGBA(x, y, color.RGBA{R: 215, G: 55, B: 45, A: 255})
		}
	}
	for y := 440; y <= 524; y++ {
		for x := 847; x <= 857; x++ {
			heatCream.SetRGBA(x, y, color.RGBA{R: 247, G: 236, B: 195, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(heatCream, lay); st != coffeehouse.StateMatchQTEHeat {
		t.Fatalf("cream fill at 25%% height classified as %q, want StateMatchQTEHeat", st)
	}
	creamGoalY, okCreamGoal := coffeehouse.DetectHeatMarkY(heatCream, lay)
	if !okCreamGoal || math.Abs(creamGoalY-235.0) > 2.0 {
		t.Fatalf("DetectHeatMarkY(cream top goal) = (%.1f, %v), want ~235", creamGoalY, okCreamGoal)
	}
	if done, ratio := coffeehouse.ShouldReleaseHeat(heatCream, lay, creamGoalY, true); done {
		t.Fatalf("ShouldReleaseHeat released prematurely at 25%% cream fill (ratio=%.2f) due to top noise!", ratio)
	}
	for y := 244; y <= 440; y++ {
		for x := 847; x <= 857; x++ {
			heatCream.SetRGBA(x, y, color.RGBA{R: 247, G: 236, B: 195, A: 255})
		}
	}
	if done, _ := coffeehouse.ShouldReleaseHeat(heatCream, lay, creamGoalY, true); !done {
		t.Fatal("ShouldReleaseHeat must release once contiguous cream fill reaches goalY+12")
	}

	// 3c. 双钮结算页带红色体力消耗数字应识别为 StateSettlementReward 且 HasRedSettlementCost=true。
	settle2Btn := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			settle2Btn.SetRGBA(x, y, color.RGBA{R: 24, G: 20, B: 16, A: 255})
		}
	}
	for y := 644; y <= 674; y++ {
		for x := 708; x <= 896; x++ {
			settle2Btn.SetRGBA(x, y, color.RGBA{R: 232, G: 215, B: 170, A: 255})
		}
	}
	for y := 615; y <= 628; y++ {
		for x := 770; x <= 786; x++ {
			settle2Btn.SetRGBA(x, y, color.RGBA{R: 210, G: 55, B: 48, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(settle2Btn, lay); st != coffeehouse.StateSettlementReward {
		t.Fatalf("2-button settlement screen classified as %q, want StateSettlementReward", st)
	}
	if !coffeehouse.HasRedSettlementCost(settle2Btn, lay) {
		t.Fatal("2-button settlement screen with red stamina cost at x=770..786 must set HasRedSettlementCost=true")
	}

	if pt, ok := coffeehouse.ButtonPoint(lay.Match.Buttons, "failed_exit"); !ok || pt.X != 468 || pt.Y != 652 {
		t.Fatalf("failed_exit button = (%+v, %v), want (468,652)", pt, ok)
	}
	if pt, ok := coffeehouse.ButtonPoint(lay.Match.Buttons, "heat_hold_xy"); !ok || pt.X != 1116 || pt.Y != 560 {
		t.Fatalf("heat_hold_xy button = (%+v, %v), want (1116,560)", pt, ok)
	}

	// 4. 纯意式浓缩 [豆] 与 [豆, 杯] 订单在步骤 2 无调制槽位时必须允许直接出杯。
	nxt := lay.Match.NextButton.ClickXY
	serveDec := coffeehouse.TileDecision{Kind: coffeehouse.DecisionServeNext, TileIndex: -1, ClickXY: contract.Point{X: nxt[0], Y: nxt[1]}}
	espressoOnly := coffeehouse.TileAnalysisResult{
		Tiles:         []coffeehouse.TileObservation{{Index: 0, BestSlot: -1, Score: 0.1}},
		OccupiedMask:  []bool{true, false, false, false},
		OccupiedCount: 1,
	}
	if got, _, _ := coffeehouse.RefineMatchDecision(coffeehouse.StateMatchStepMix, lay, espressoOnly, serveDec, &coffeehouse.OrderContext{BeanSlot: 0, CupSlot: -1}); got.Kind != coffeehouse.DecisionServeNext {
		t.Fatalf("pure espresso (0 Step 2 slots) must allow ServeNext, got %+v", got)
	}
	beanCupOnly := coffeehouse.TileAnalysisResult{
		Tiles:         []coffeehouse.TileObservation{{Index: 0, BestSlot: -1, Score: 0.1}},
		OccupiedMask:  []bool{true, true, false, false},
		OccupiedCount: 2,
	}
	if got, _, _ := coffeehouse.RefineMatchDecision(coffeehouse.StateMatchStepMix, lay, beanCupOnly, serveDec, &coffeehouse.OrderContext{BeanSlot: 0, CupSlot: 1}); got.Kind != coffeehouse.DecisionServeNext {
		t.Fatalf("[Bean, Cup] (0 Step 2 slots) must allow ServeNext, got %+v", got)
	}
}

func TestRefillGuard_Classification_SessionParam_AndSafetyPolicy(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 默认会话参数与 free_time_refill JSON 反序列化。
	def := coffeehouse.DefaultSessionParams()
	if def.FreeTimeRefill != "none" {
		t.Fatalf("DefaultSessionParams().FreeTimeRefill = %q, want \"none\"", def.FreeTimeRefill)
	}
	var parsed coffeehouse.SessionParams
	if err := json.Unmarshal([]byte(`{"mode":"daily","free_time_refill":"schedule_item"}`), &parsed); err != nil || parsed.FreeTimeRefill != "schedule_item" {
		t.Fatalf("unmarshal free_time_refill failed: parsed=%+v err=%v", parsed, err)
	}

	// 2. 合成补体弹窗特征：金色确认按钮、暗色取消按钮与左上白色标题。
	refillImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			refillImg.SetRGBA(x, y, color.RGBA{R: 18, G: 18, B: 22, A: 255})
		}
	}
	for y := 488; y < 518; y++ {
		for x := 655; x < 850; x++ {
			refillImg.SetRGBA(x, y, color.RGBA{R: 230, G: 205, B: 145, A: 255})
		}
	}
	for y := 190; y < 210; y++ {
		for x := 320; x < 345; x++ {
			refillImg.SetRGBA(x, y, color.RGBA{R: 230, G: 230, B: 230, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(refillImg, lay); st != coffeehouse.StateRefillGuard {
		t.Fatalf("ClassifyState(refill modal) = %q, want %q", st, coffeehouse.StateRefillGuard)
	}

	// 3. 补体策略与付费安全红线校验。
	if got := coffeehouse.ResolveRefillAction("none", "消耗 1 行程计划表补充 60 空闲行程"); got != "cancel" {
		t.Fatalf("policy=none must always cancel, got %q", got)
	}
	if got := coffeehouse.ResolveRefillAction("schedule_item", "消耗 1 行程计划表补充 60 空闲行程"); got != "confirm" {
		t.Fatalf("policy=schedule_item with 行程计划表 must confirm, got %q", got)
	}
	for _, danger := range []string{
		"消耗 1 反应釜晶体补充 60 空闲行程",
		"消耗 60 哲人石补充",
		"当前空闲行程已满",
		"立即充值 ¥30",
		"未知道具描述",
	} {
		if got := coffeehouse.ResolveRefillAction("schedule_item", danger); got != "cancel" {
			t.Fatalf("policy=schedule_item on %q must cancel safely, got %q", danger, got)
		}
	}
	for _, key := range []string{"refill_cancel", "refill_item_card", "refill_confirm"} {
		if _, ok := coffeehouse.ButtonPoint(lay.Match.Buttons, key); !ok {
			t.Fatalf("expected button %q in ui_layout.json", key)
		}
	}
}

func TestClassifyState_AdversarialNonFalsePositives(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 补体弹窗金色确认按钮与奶泡轨道重叠时，不得误判为奶泡 QTE。
	refillOverlap := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			refillOverlap.SetRGBA(x, y, color.RGBA{R: 18, G: 18, B: 22, A: 255})
		}
	}
	for y := 488; y < 518; y++ {
		for x := 648; x < 862; x++ {
			refillOverlap.SetRGBA(x, y, color.RGBA{R: 235, G: 210, B: 145, A: 255})
		}
	}
	for y := 185; y < 215; y++ {
		for x := 315; x < 340; x++ {
			refillOverlap.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	if _, ok := coffeehouse.DetectFoamGoldBandCenter(refillOverlap, lay); ok {
		t.Fatal("wide gold refill confirm button overlapping foam.bar_roi must NOT trigger DetectFoamGoldBandCenter")
	}
	if st := coffeehouse.ClassifyState(refillOverlap, lay); st != coffeehouse.StateRefillGuard {
		t.Fatalf("ClassifyState(refill modal overlap) = %q, want %q", st, coffeehouse.StateRefillGuard)
	}

	// 2. 退出确认弹窗金色按钮与奶泡轨道重叠时，应识别为 StateMatchEndConfirm。
	exitOverlap := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			exitOverlap.SetRGBA(x, y, color.RGBA{R: 18, G: 18, B: 22, A: 255})
		}
	}
	for y := 412; y < 442; y++ {
		for x := 648; x < 862; x++ {
			exitOverlap.SetRGBA(x, y, color.RGBA{R: 235, G: 210, B: 145, A: 255})
		}
	}
	for y := 270; y < 295; y++ {
		for x := 600; x < 625; x++ {
			exitOverlap.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	if _, ok := coffeehouse.DetectFoamGoldBandCenter(exitOverlap, lay); ok {
		t.Fatal("wide gold exit confirm button overlapping foam.bar_roi must NOT trigger DetectFoamGoldBandCenter")
	}
	if st := coffeehouse.ClassifyState(exitOverlap, lay); st != coffeehouse.StateMatchEndConfirm {
		t.Fatalf("ClassifyState(exit modal overlap) = %q, want %q", st, coffeehouse.StateMatchEndConfirm)
	}

	// 3. 返回大世界加载过渡画面不得误判为对局抽屉。
	loadingScreen := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			if y < 320 {
				loadingScreen.SetRGBA(x, y, color.RGBA{R: 155, G: 175, B: 195, A: 255})
			} else {
				loadingScreen.SetRGBA(x, y, color.RGBA{R: 24, G: 22, B: 20, A: 255})
			}
		}
	}
	if st := coffeehouse.ClassifyState(loadingScreen, lay); st != coffeehouse.StateUnknown {
		t.Fatalf("ClassifyState(14j_back_world loading screen) = %q, want %q", st, coffeehouse.StateUnknown)
	}

	// 4. 真实右侧对局配料抽屉应稳定识别为 StateMatchStepBeans。
	matchDrawer := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			matchDrawer.SetRGBA(x, y, color.RGBA{R: 110, G: 90, B: 70, A: 255})
		}
	}
	for y := 90; y < 650; y++ {
		for x := 955; x < 1240; x++ {
			matchDrawer.SetRGBA(x, y, color.RGBA{R: 22, G: 22, B: 24, A: 255})
		}
	}
	r0 := lay.Match.StepDetector.Row0LabelROI
	for y := r0[1]; y < r0[1]+r0[3]; y++ {
		for x := r0[0]; x < r0[0]+r0[2]; x++ {
			matchDrawer.SetRGBA(x, y, color.RGBA{R: 210, G: 210, B: 210, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(matchDrawer, lay); st != coffeehouse.StateMatchStepBeans {
		t.Fatalf("ClassifyState(valid match drawer) = %q, want %q", st, coffeehouse.StateMatchStepBeans)
	}

	// 5. 双钮与三钮结算布局区分。
	settle2 := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 644; y < 672; y++ {
		for x := 700; x < 906; x++ {
			settle2.SetRGBA(x, y, color.RGBA{R: 228, G: 202, B: 145, A: 255})
		}
	}
	if coffeehouse.IsThreeButtonSettlement(settle2, lay) {
		t.Fatal("2-button settlement (claim centered at 803) must return IsThreeButtonSettlement=false")
	}
	for y := 644; y < 672; y++ {
		for x := 906; x < 970; x++ {
			settle2.SetRGBA(x, y, color.RGBA{R: 228, G: 202, B: 145, A: 255})
		}
	}
	if !coffeehouse.IsThreeButtonSettlement(settle2, lay) {
		t.Fatal("3-button settlement (claim extending to 970) must return IsThreeButtonSettlement=true")
	}
	if pt, ok := coffeehouse.ButtonPoint(lay.Match.Buttons, "settlement_single_skip"); !ok || pt.X != 485 || pt.Y != 658 {
		t.Fatalf("settlement_single_skip = (%+v, %v), want (485,658)", pt, ok)
	}
	if pt, ok := coffeehouse.ButtonPoint(lay.Match.Buttons, "settlement_skip_exit"); !ok || pt.X != 322 || pt.Y != 658 {
		t.Fatalf("settlement_skip_exit = (%+v, %v), want (322,658)", pt, ok)
	}
}

func TestCoffeehouseAutoMaxStageDetection(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 合成大厅帧：关卡 0..4 为已解锁亮色数字（亮度 ~210），关卡 5..6 为锁定暗灰（亮度 ~104）。
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			frame.SetRGBA(x, y, color.RGBA{R: 40, G: 36, B: 32, A: 255})
		}
	}
	for idx := range lay.Lobby.StageCount {
		cy := int(math.Round(lay.Lobby.StageCardY0 + float64(idx)*lay.Lobby.StageCardDY))
		c := color.RGBA{R: 104, G: 104, B: 104, A: 255}
		if idx <= 4 {
			c = color.RGBA{R: 212, G: 208, B: 202, A: 255}
		}
		x0, x1 := lay.Lobby.UnlockedXSlice[0], lay.Lobby.UnlockedXSlice[1]
		y0, y1 := cy+lay.Lobby.UnlockedYOffsets[0], cy+lay.Lobby.UnlockedYOffsets[1]
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				frame.SetRGBA(x, y, c)
			}
		}
	}
	if !coffeehouse.IsStageUnlocked(frame, lay, 4) || coffeehouse.IsStageUnlocked(frame, lay, 5) {
		t.Fatalf("IsStageUnlocked boundary mismatch: stage4=%v stage5=%v", coffeehouse.IsStageUnlocked(frame, lay, 4), coffeehouse.IsStageUnlocked(frame, lay, 5))
	}
	if got := coffeehouse.DetectHighestUnlockedStage(frame, lay); got != 4 {
		t.Fatalf("DetectHighestUnlockedStage = %d, want 4", got)
	}

	// 全部锁定（极端暗帧）应安全回退第 1 关（索引 0）。
	dark := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	if got := coffeehouse.DetectHighestUnlockedStage(dark, lay); got != 0 {
		t.Fatalf("DetectHighestUnlockedStage(dark) = %d, want 0", got)
	}

	// 若仓库存在实机大厅截图 12_coffeehouse_lobby.png，验证其最高已解锁关卡索引有效且与逐关检测一致。
	if live := loadTestPNG(t, "docs/captures/coffeehouse/12_coffeehouse_lobby.png"); live != nil {
		got := coffeehouse.DetectHighestUnlockedStage(live, lay)
		if got < 0 || got >= lay.Lobby.StageCount || !coffeehouse.IsStageUnlocked(live, lay, got) {
			t.Fatalf("live 12_coffeehouse_lobby.png DetectHighestUnlockedStage = %d invalid", got)
		}
		if st := coffeehouse.ClassifyState(live, lay); st != coffeehouse.StateLobbyDaily {
			t.Fatalf("live 12_coffeehouse_lobby.png ClassifyState = %q, want %q", st, coffeehouse.StateLobbyDaily)
		}
	}
	if peakLocked := loadTestPNG(t, "docs/captures/coffeehouse/13c_coffeehouse_peak.png"); peakLocked != nil {
		if st := coffeehouse.ClassifyState(peakLocked, lay); st != coffeehouse.StateLobbyPeak {
			t.Fatalf("live 13c_coffeehouse_peak.png ClassifyState = %q, want %q", st, coffeehouse.StateLobbyPeak)
		}
		if coffeehouse.IsPeakStartUnlocked(peakLocked, lay) {
			t.Fatal("live 13c_coffeehouse_peak.png (locked peak) must report IsPeakStartUnlocked=false")
		}
	}
}

func TestCoffeehouseFreeTimePrecheckAndPeakUnlock(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 解析右上角「当前/300」空闲行程与关卡消耗药丸。
	if cur, mx, ok := coffeehouse.ParseFreeTimeCounter("4/300"); !ok || cur != 4 || mx != 300 {
		t.Fatalf("ParseFreeTimeCounter(4/300) = (%d,%d,%v)", cur, mx, ok)
	}
	if cur, mx, ok := coffeehouse.ParseFreeTimeCounter(" 146 / 300 + "); !ok || cur != 146 || mx != 300 {
		t.Fatalf("ParseFreeTimeCounter(146/300) = (%d,%d,%v)", cur, mx, ok)
	}
	if _, _, ok := coffeehouse.ParseFreeTimeCounter("3/5"); ok {
		t.Fatal("ParseFreeTimeCounter must reject non-capacity ratios like 3/5")
	}
	if c, ok := coffeehouse.ParseStageCostPill("奶与咖的交织 6"); !ok || c != 6 {
		t.Fatalf("ParseStageCostPill(奶与咖的交织 6) = (%d,%v)", c, ok)
	}
	if c, ok := coffeehouse.ParseStageCostPill("一点小小的挑战 15"); !ok || c != 15 {
		t.Fatalf("ParseStageCostPill(一点小小的挑战 15) = (%d,%v)", c, ok)
	}
	if c, ok := coffeehouse.ParseStageCostPill("2"); !ok || c != 2 {
		t.Fatalf("ParseStageCostPill(2) = (%d,%v)", c, ok)
	}

	// 2. 统一状态矩阵校验。
	cases := []struct {
		name      string
		claim     bool
		refill    string
		ft, cost  int
		hasFT     bool
		hasCost   bool
		exhausted bool
		wantSkip  bool
	}{
		{"claim_none_sufficient", true, "none", 15, 15, true, true, false, false},
		{"claim_none_insufficient", true, "none", 3, 15, true, true, false, true},
		{"claim_none_peak_ok", true, "none", 4, 2, true, true, false, false},
		{"claim_none_peak_short", true, "none", 1, 2, true, true, false, true},
		{"claim_none_zero_no_cost", true, "none", 0, 0, true, false, false, true},
		{"claim_schedule_item_short_ok", true, "schedule_item", 3, 15, true, true, false, false},
		{"claim_schedule_item_exhausted_skip", true, "schedule_item", 3, 15, true, true, true, true},
		{"skip_rewards_zero_still_runs", false, "none", 0, 15, true, true, true, false},
	}
	for _, tc := range cases {
		p := coffeehouse.SessionParams{ClaimRewards: tc.claim, FreeTimeRefill: tc.refill}
		gotSkip, reason := coffeehouse.ShouldSkipCoffeeEntry(p, tc.ft, tc.cost, tc.hasFT, tc.hasCost, tc.exhausted)
		if gotSkip != tc.wantSkip {
			t.Errorf("%s: ShouldSkipCoffeeEntry = (%v,%q), want %v", tc.name, gotSkip, reason, tc.wantSkip)
		}
	}

	// 3. 合成已解锁峰值营业大厅帧（白底峰值页签 + 金色开始制作按钮）。
	peakUnlocked := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 62; y < 98; y++ {
		for x := 210; x < 355; x++ {
			peakUnlocked.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	for y := 612; y < 642; y++ {
		for x := 1022; x < 1172; x++ {
			peakUnlocked.SetRGBA(x, y, color.RGBA{R: 228, G: 205, B: 145, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(peakUnlocked, lay); st != coffeehouse.StateLobbyPeak {
		t.Fatalf("synthetic unlocked peak ClassifyState = %q, want %q", st, coffeehouse.StateLobbyPeak)
	}
	if !coffeehouse.IsPeakStartUnlocked(peakUnlocked, lay) {
		t.Fatal("synthetic unlocked peak must report IsPeakStartUnlocked=true")
	}

	// 4. 两段式补体弹窗（步骤 2 兑换次数确认页按钮 y≈463..493，标题 y≈207..240）应命中 StateRefillGuard 且允许确认。
	step2Modal := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 207; y < 235; y++ {
		for x := 385; x < 480; x++ {
			step2Modal.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}
	for y := 464; y < 492; y++ {
		for x := 660; x < 845; x++ {
			step2Modal.SetRGBA(x, y, color.RGBA{R: 232, G: 212, B: 155, A: 255})
		}
	}
	if st := coffeehouse.ClassifyState(step2Modal, lay); st != coffeehouse.StateRefillGuard {
		t.Fatalf("step2 exchange refill modal ClassifyState = %q, want %q", st, coffeehouse.StateRefillGuard)
	}
	if got := coffeehouse.ResolveRefillAction("schedule_item", "行程计划表 兑换次数：1 空闲行程"); got != "confirm" {
		t.Fatalf("ResolveRefillAction(step2 schedule_item) = %q, want confirm", got)
	}
	if got := coffeehouse.ResolveRefillAction("schedule_item", "反应釜晶体 兑换次数：1 空闲行程"); got != "cancel" {
		t.Fatalf("ResolveRefillAction(step2 crystal) = %q, want cancel", got)
	}

	// 5. 火候 QTE 亚帧速度与延迟预测：远离目标继续轮询、距目标 < 1 帧返回精确等待、已达提前量立即松手。
	if rel, wait := coffeehouse.PlanHeatRelease(360, 299, 220, 0.036); rel || wait != 0 {
		t.Fatalf("far from target should keep polling, got (%v, %v)", rel, wait)
	}
	if rel, wait := coffeehouse.PlanHeatRelease(315, 299, 220, 0.036); !rel || wait <= 0 || wait > 60*time.Millisecond {
		t.Fatalf("within 1 frame of target should return sub-frame wait in (0,60ms], got (%v, %v)", rel, wait)
	}
	if rel, wait := coffeehouse.PlanHeatRelease(305, 299, 220, 0.036); !rel || wait != 0 {
		t.Fatalf("within latency lead should release immediately, got (%v, %v)", rel, wait)
	}
	// 底缘反光 (y=515..525) 不得被 DetectHeatMarkY 误判为精确火候标。
	bottomNoise := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 508; y <= 526; y++ {
		for x := 882; x <= 955; x++ {
			c := color.RGBA{R: 20, G: 20, B: 22, A: 255}
			if x >= 895 && x <= 915 {
				c = color.RGBA{R: 235, G: 235, B: 235, A: 255}
			}
			bottomNoise.SetRGBA(x, y, c)
		}
	}
	if y, ok := coffeehouse.DetectHeatMarkY(bottomNoise, lay); ok {
		t.Fatalf("DetectHeatMarkY must ignore bottom rim noise y>470, got y=%.1f", y)
	}
}

func TestCoffeehouse_CleanTemplateCachePreventsReclickAndScanQueuedOrder2(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "..", "data"))
	lay, err := coffeehouse.LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 实机截图校验：未选中牛奶格缓存干净模板后，选中帧仍保持高分并直接推进下一步，不会误取消重选。
	unselected := loadTestPNG(t, "docs/captures/coffeehouse/live_match_03_step1_mix.png")
	selected := loadTestPNG(t, "docs/captures/coffeehouse/live_match_04_step1_selected.png")
	if unselected != nil && selected != nil {
		r1 := coffeehouse.AnalyzeTilesWithOrder(unselected, lay, true, nil)
		if len(r1.CleanTemplates) < 7 || !r1.CleanTemplates[0].Valid {
			t.Fatalf("expected valid clean template for tile 0 from unselected frame")
		}
		r2 := coffeehouse.AnalyzeTilesWithOrder(selected, lay, true, &coffeehouse.OrderContext{
			BeanSlot:       0,
			CupSlot:        -1,
			CleanTemplates: r1.CleanTemplates,
		})
		if !r2.Tiles[0].Selected || r2.Tiles[0].Score < lay.Match.Thresholds.MixItem {
			t.Fatalf("cached clean template must keep selected tile 0 matched: got %+v", r2.Tiles[0])
		}
		dec := coffeehouse.PlanTileClicks(r2.Tiles, lay, true)
		if dec.Kind != coffeehouse.DecisionServeNext {
			t.Fatalf("selected tile 0 must serve next without unclick/reclick, got %+v", dec)
		}
	}

	// 2. 排队订单 #2 预扫描：将订单 #1 下移至 y=248 位置，验证可借助步骤 1 模板缓存提前识别 BeanIdx=0。
	if beansImg := loadTestPNG(t, "docs/captures/coffeehouse/live_match_01_step0_beans.png"); beansImg != nil {
		rStep1 := coffeehouse.AnalyzeTilesWithOrder(beansImg, lay, false, nil)
		stacked := image.NewRGBA(beansImg.Bounds())
		for y := range beansImg.Bounds().Dy() {
			copy(stacked.Pix[y*stacked.Stride:(y+1)*stacked.Stride], beansImg.Pix[y*beansImg.Stride:(y+1)*beansImg.Stride])
		}
		strip1 := contract.RectFromArray(lay.Match.OrderStripROI)
		dy := 104
		for y := 0; y < strip1.H; y++ {
			srcY := strip1.Y + y
			dstY := strip1.Y + dy + y
			for x := strip1.X; x < strip1.Right(); x++ {
				stacked.SetRGBA(x, dstY, beansImg.RGBAAt(x, srcY))
			}
		}
		hint := coffeehouse.ScanQueuedOrder2(stacked, lay, rStep1.CleanTemplates)
		if !hint.Valid || hint.BeanIdx != 0 {
			t.Fatalf("ScanQueuedOrder2 expected Valid=true BeanIdx=0, got %+v", hint)
		}
	}
}

func TestPlanSettlementActionSpendRemainingAndRedCost(t *testing.T) {
	// 常规无红字领奖 -> 领奖并标记待结算。
	dec := coffeehouse.PlanSettlementAction(coffeehouse.SessionParams{ClaimRewards: true, FreeTimeRefill: "none"}, false, true, false, false)
	if dec.Intent != coffeehouse.SettlementClaim || !dec.MarkPendingOnSuccess || dec.MarkRefillExhausted {
		t.Fatalf("normal claim unexpected: %+v", dec)
	}
	// 非 spend_remaining 且开启行程计划表补体时遇红字 -> 触发补体弹窗。
	dec = coffeehouse.PlanSettlementAction(coffeehouse.SessionParams{ClaimRewards: true, FreeTimeRefill: "schedule_item"}, true, true, false, false)
	if dec.Intent != coffeehouse.SettlementTriggerRefill {
		t.Fatalf("red cost with schedule_item must trigger refill, got %+v", dec)
	}
	// spend_remaining=true 时即使配置了 schedule_item，也绝不自动补体，必须跳过并标记补体耗尽。
	dec = coffeehouse.PlanSettlementAction(coffeehouse.SessionParams{ClaimRewards: true, SpendRemaining: true, FreeTimeRefill: "schedule_item"}, true, false, false, false)
	if dec.Intent != coffeehouse.SettlementSkip || dec.MarkPendingOnSuccess || !dec.MarkRefillExhausted {
		t.Fatalf("spend_remaining must skip and mark refillExhausted without auto-refill, got %+v", dec)
	}
	// 不领奖模式（ClaimRewards=false）-> 跳过并记完成。
	dec = coffeehouse.PlanSettlementAction(coffeehouse.SessionParams{ClaimRewards: false, FreeTimeRefill: "none"}, true, false, false, false)
	if dec.Intent != coffeehouse.SettlementSkip || !dec.MarkPendingOnSuccess || dec.MarkRefillExhausted {
		t.Fatalf("claim_rewards=false unexpected: %+v", dec)
	}
	// 待结算状态保持等待。
	dec = coffeehouse.PlanSettlementAction(coffeehouse.SessionParams{ClaimRewards: true, FreeTimeRefill: "schedule_item"}, true, true, true, false)
	if dec.Intent != coffeehouse.SettlementWaitPending {
		t.Fatalf("pending settlement must wait, got %+v", dec)
	}
}
