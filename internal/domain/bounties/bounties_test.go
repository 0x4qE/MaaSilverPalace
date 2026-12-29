package bounties

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestLoadBountiesLayoutAndClueReticleMasking(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "data"))
	lay, err := LoadLayout(dataDir)
	if err != nil {
		t.Fatalf("LoadLayout(%s) failed: %v", dataDir, err)
	}
	if len(lay.SubNodePositions) == 0 || len(lay.ROIs) == 0 || len(lay.ClickPoints) == 0 {
		t.Fatalf("incomplete bounties layout: %+v", lay)
	}
	for _, k := range []string{"poster_0", "poster_1", "poster_2", "board_action", "board_records_btn"} {
		if _, ok := lay.ClickPoints[k]; !ok {
			t.Fatalf("missing physical board click point %q", k)
		}
	}
	for _, k := range []string{"poster_wall", "poster_refreshing", "board_accepted"} {
		if _, ok := lay.OCRKeywords[k]; !ok {
			t.Fatalf("missing physical board keyword set %q", k)
		}
	}

	// Build a distinctive 28x28 clue eye template.
	stamp := image.NewRGBA(image.Rect(0, 0, 28, 28))
	for y := range 28 {
		for x := range 28 {
			dx, dy := x-14, y-14
			d2 := dx*dx + dy*dy
			v := uint8(28)
			if (d2 >= 64 && d2 <= 121) || d2 <= 9 {
				v = 240
			}
			stamp.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	tpl := vision.NewGrayTemplate(stamp, 0)

	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			frame.SetRGBA(x, y, color.RGBA{R: 35, G: 38, B: 42, A: 255})
		}
	}
	paste := func(ox, oy int) {
		for y := range 28 {
			for x := range 28 {
				frame.SetRGBA(ox+x, oy+y, stamp.RGBAAt(x, y))
			}
		}
	}
	// Paste inside top-left abort HUD exclusion AND valid clue target at (610, 320).
	paste(1050, 80)
	paste(610, 320)

	pt, score, hit := FindClueReticle(frame, tpl)
	if !hit || score < 0.85 {
		t.Fatalf("FindClueReticle missed valid clue eye: hit=%v score=%.3f", hit, score)
	}
	if pt.X < 610 || pt.X > 640 || pt.Y < 320 || pt.Y > 350 {
		t.Fatalf("FindClueReticle matched %+v instead of world target ~(624, 334)", pt)
	}

	p := DefaultParams()
	if p.MaxBounties < 1 || !p.UseSettingsGuard || !p.RestoreSettingsOnExit {
		t.Fatalf("DefaultParams invalid: %+v", p)
	}
}

func TestBountyScopeFilteringAndLimits(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "data"))
	lay, err := LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	cands := []detailNodeCandidate{
		{Index: 0, Pos: [2]int{640, 580}, HasMarker: true, Completed: false},
		{Index: 2, Pos: [2]int{392, 412}, HasMarker: true, Completed: true},
		{Index: 4, Pos: [2]int{888, 412}, HasMarker: true, Completed: false},
	}

	// small_only must select uncompleted small nodes up to max_small and NEVER select big_bounty_node.
	pSmall := RunParams{Scope: "small_only", MaxBounties: 1, MaxSmall: 1}
	kind, idx, pt, ok := chooseDetailTarget(pSmall, lay, cands, 0, 0, map[int]bool{})
	if !ok || kind != "small" || idx != 0 || pt != [2]int{640, 580} {
		t.Fatalf("expected small node 0, got kind=%s idx=%d pt=%v ok=%v", kind, idx, pt, ok)
	}
	kind, _, _, ok = chooseDetailTarget(pSmall, lay, cands, 1, 0, map[int]bool{0: true})
	if ok || kind == "big" {
		t.Fatalf("small_only must stop once max_small reached and never choose big boss: kind=%s ok=%v", kind, ok)
	}

	// all scope picks remaining small nodes first, then big boss up to max_bounties.
	pAll := RunParams{Scope: "all", MaxBounties: 1, MaxSmall: 2}
	kind, idx, _, ok = chooseDetailTarget(pAll, lay, cands, 1, 0, map[int]bool{0: true})
	if !ok || kind != "small" || idx != 4 {
		t.Fatalf("all scope expected small node 4, got kind=%s idx=%d ok=%v", kind, idx, ok)
	}
	kind, _, pt, ok = chooseDetailTarget(pAll, lay, cands, 2, 0, map[int]bool{0: true, 4: true})
	if !ok || kind != "big" || pt != lay.ClickPoints["big_bounty_node"] {
		t.Fatalf("all scope expected big boss after smalls, got kind=%s pt=%v ok=%v", kind, pt, ok)
	}
	if _, _, _, ok = chooseDetailTarget(pAll, lay, cands, 2, 1, map[int]bool{0: true, 4: true}); ok {
		t.Fatal("all scope must stop once max_bounties reached")
	}
}

func paintSubNodePortrait(img *image.RGBA, center [2]int) {
	for y := center[1] - 12; y < center[1]+12; y++ {
		for x := center[0] - 12; x < center[0]+12; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 230, G: 230, B: 230, A: 255})
		}
	}
}

func TestSelectNodeCompleteShortCircuitsAndSmallOnlyBoardExhausted(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "data"))
	lay, err := LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	detailHeader := contract.RectFromArray(lay.ROIs["detail_header"])
	panelTrack := contract.RectFromArray(lay.ROIs["target_panel_action"])

	newCountedEng := func(completedSlots map[int]bool) (*vision.Engine, *int, *int) {
		totalCalls := 0
		subNodeCalls := 0
		eng := vision.NewEngineWithOCR(nil, contract.LocaleZHCN, func(_ *image.RGBA, r contract.Rect, _ bool) ([]vision.OCRLine, error) {
			totalCalls++
			if r == detailHeader {
				return []vision.OCRLine{{Text: "悬赏缉录", Score: 0.99, Box: r}}, nil
			}
			if r == panelTrack {
				return nil, nil
			}
			subNodeCalls++
			for i, pos := range lay.SubNodePositions {
				compROI := contract.Rect{X: pos[0] - 70, Y: pos[1] - 55, W: 140, H: 110}
				if r == compROI && completedSlots[i] {
					return []vision.OCRLine{{Text: "已完成", Score: 0.99, Box: r}}, nil
				}
			}
			return nil, nil
		})
		return eng, &totalCalls, &subNodeCalls
	}

	fullBoard := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for _, pos := range lay.SubNodePositions {
		paintSubNodePortrait(fullBoard, pos)
	}

	// 1. completeMode + small_only quota already reached: must return Complete with 0 sub-node OCRs.
	eng, _, subCalls := newCountedEng(nil)
	out := evaluateDetailNode(eng, fullBoard, lay, RunParams{Scope: "small_only", MaxSmall: 1}, true, 1, 0, map[int]bool{})
	if !out.Hit || !out.Complete || *subCalls != 0 {
		t.Fatalf("small_only quota reached: out=%+v subNodeCalls=%d, want Complete with 0 sub-node OCRs", out, *subCalls)
	}

	// 2. completeMode + all quota already reached: must return Complete with 0 sub-node OCRs.
	eng, _, subCalls = newCountedEng(nil)
	out = evaluateDetailNode(eng, fullBoard, lay, RunParams{Scope: "all", MaxBounties: 1, MaxSmall: 5}, true, 0, 1, map[int]bool{})
	if !out.Hit || !out.Complete || *subCalls != 0 {
		t.Fatalf("all quota reached: out=%+v subNodeCalls=%d, want Complete with 0 sub-node OCRs", out, *subCalls)
	}

	// 3. completeMode + all quota NOT reached: short-circuits with 0 total OCRs.
	eng, totalCalls, _ := newCountedEng(nil)
	out = evaluateDetailNode(eng, fullBoard, lay, RunParams{Scope: "all", MaxBounties: 1, MaxSmall: 5}, true, 5, 0, map[int]bool{})
	if out.Hit || *totalCalls != 0 {
		t.Fatalf("all not complete: out=%+v totalCalls=%d, want miss with 0 OCRs", out, *totalCalls)
	}

	// 4. Boundary case: small_only with smallUsed < MaxSmall, but all present small bounties on board are already completed.
	twoSmallBoard := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	paintSubNodePortrait(twoSmallBoard, lay.SubNodePositions[0])
	paintSubNodePortrait(twoSmallBoard, lay.SubNodePositions[2])
	eng, _, subCalls = newCountedEng(map[int]bool{0: true, 2: true})
	out = evaluateDetailNode(eng, twoSmallBoard, lay, RunParams{Scope: "small_only", MaxSmall: 5}, true, 2, 0, map[int]bool{})
	if !out.Hit || !out.Complete {
		t.Fatalf("small_only board exhausted (< MaxSmall) must return Complete, got out=%+v", out)
	}
	if *subCalls != 2 {
		t.Fatalf("expected OCR only on the 2 present portraits, got %d", *subCalls)
	}

	// 5. small_only with remaining uncompleted small bounty: completeMode stops on first available node (1 sub-node OCR, not all 5).
	eng, _, subCalls = newCountedEng(nil)
	out = evaluateDetailNode(eng, fullBoard, lay, RunParams{Scope: "small_only", MaxSmall: 5}, true, 1, 0, map[int]bool{0: true})
	if out.Hit || *subCalls != 1 {
		t.Fatalf("small_only still has slot 1: out=%+v subNodeCalls=%d, want miss after 1 sub-node OCR", out, *subCalls)
	}

	// 6. Selection mode + all scope after small quota reached: picks big boss with 0 sub-node OCRs.
	eng, _, subCalls = newCountedEng(nil)
	out = evaluateDetailNode(eng, fullBoard, lay, RunParams{Scope: "all", MaxSmall: 2, MaxBounties: 1}, false, 2, 0, map[int]bool{0: true, 1: true})
	if !out.Hit || out.Kind != "big" || *subCalls != 0 {
		t.Fatalf("all scope big selection: out=%+v subNodeCalls=%d, want big with 0 sub-node OCRs", out, *subCalls)
	}
}

func TestBountyCheckTerminal(t *testing.T) {
	dataDir := filepath.Clean(filepath.Join("..", "..", "..", "data"))
	lay, err := LoadLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	blank := image.NewRGBA(image.Rect(0, 0, 1280, 720))

	makeEng := func(byROI map[contract.Rect]string) *vision.Engine {
		return vision.NewEngineWithOCR(nil, contract.LocaleZHCN, func(_ *image.RGBA, r contract.Rect, _ bool) ([]vision.OCRLine, error) {
			if txt, ok := byROI[r]; ok {
				return []vision.OCRLine{{Text: txt, Score: 0.99, Box: r}}, nil
			}
			return nil, nil
		})
	}

	banner := contract.RectFromArray(lay.ROIs["banner"])
	worldHUD := contract.RectFromArray(lay.ROIs["world_hud"])
	combatObj := contract.RectFromArray(lay.ROIs["combat_objective"])

	if out, done := bountyCheckTerminal(makeEng(map[contract.Rect]string{banner: "战斗失败"}), blank, lay); !done || out != c3.CombatDefeat {
		t.Fatalf("defeat banner = (%q, %v), want (CombatDefeat, true)", out, done)
	}
	if out, done := bountyCheckTerminal(makeEng(map[contract.Rect]string{banner: "悬赏目标已发现"}), blank, lay); !done || out != c3.CombatVictory {
		t.Fatalf("challenge_success banner = (%q, %v), want (CombatVictory, true)", out, done)
	}
	if out, done := bountyCheckTerminal(makeEng(map[contract.Rect]string{worldHUD: "功能轮盘"}), blank, lay); !done || out != c3.CombatVictory {
		t.Fatalf("world_idle without combat_active = (%q, %v), want (CombatVictory, true)", out, done)
	}
	if out, done := bountyCheckTerminal(makeEng(map[contract.Rect]string{worldHUD: "功能轮盘", combatObj: "击败所有敌人"}), blank, lay); done {
		t.Fatalf("world_idle WITH combat_active must NOT terminate combat, got (%q, %v)", out, done)
	}
}
