package scarletgambit

import (
	"image"
	"math"
	"regexp"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

var (
	reFirstInt  = regexp.MustCompile(`\d+`)
	reRoundPair = regexp.MustCompile(`(\d{1,2})\s*/\s*(\d{1,2})`)
)

func selectOCRAnchors(eng *vision.Engine, cat *Catalog) LocaleOCRAnchors {
	if eng != nil {
		for _, loc := range eng.Locales().Order {
			if a, ok := cat.UI.OCRAnchors[string(loc)]; ok {
				return a
			}
		}
	}
	if a, ok := cat.UI.OCRAnchors["zh_cn"]; ok {
		return a
	}
	for _, a := range cat.UI.OCRAnchors {
		return a
	}
	return LocaleOCRAnchors{}
}

// IsRefillModalVisible 供领奖动作内联校验点击领奖后是否弹出「空闲行程补充」弹窗，避免误确认消耗道具。
func IsRefillModalVisible(eng *vision.Engine, img *image.RGBA, cat *Catalog) bool {
	if eng == nil || img == nil || cat == nil {
		return false
	}
	refillROI := contract.Rect{X: 310, Y: 170, W: 660, H: 380}
	if rArr, ok := cat.UI.ROIs["state_refill_modal"]; ok {
		refillROI = contract.RectFromArray(rArr)
	}
	refillTxt, err := eng.OCRText(img, refillROI, contract.AnchorCenter, false)
	if err != nil {
		return false
	}
	_, hit := eng.HasTerm(refillTxt, "refill.freetime_modal")
	return hit
}

// isMatchBoardButtonsReady 校验牌桌出牌/弃牌按钮已就绪，供手牌稳定读取前二次核验。
func isMatchBoardButtonsReady(eng *vision.Engine, img *image.RGBA, cat *Catalog) bool {
	if roi, ok := cat.UI.ROIs["board_play_button_text"]; ok {
		if txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false); err == nil {
			if _, hit := eng.HasTerm(txt, "scarletgambit.play_btn"); hit {
				return true
			}
		}
	}
	if roi, ok := cat.UI.ROIs["board_discard_button_text"]; ok {
		if txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false); err == nil {
			if _, hit := eng.HasTerm(txt, "scarletgambit.discard_btn"); hit {
				return true
			}
		}
	}
	return false
}

// ReadBoardSnapshot 提取当前手牌（批量点数条带 OCR + 单卡兜底、HSV/RGB 花色分类、抬起选中态）、
// 分数、剩余出牌/弃牌次数、回合进度与秘密线索余额。
func ReadBoardSnapshot(eng *vision.Engine, img *image.RGBA, cat *Catalog) ([]Card, RunContext) {
	roundNum, totalRounds := readRoundPair(eng, img, cat.UI.ROIs["board_round"])
	rc := RunContext{
		RoundNum:     roundNum,
		TotalRounds:  totalRounds,
		CurrentScore: readROIInt(eng, img, cat.UI.ROIs["board_you_score"], 0),
		TargetScore:  readROIInt(eng, img, cat.UI.ROIs["board_opponent_score"], 300),
		InsiderInfo:  readROIInt(eng, img, cat.UI.ROIs["board_insider_info"], 0),
		PlaysLeft:    readROIInt(eng, img, cat.UI.ROIs["board_play_button_text"], 3),
		DiscardsLeft: readROIInt(eng, img, cat.UI.ROIs["board_discard_button_text"], 3),
	}
	hg := cat.UI.HandGeometry
	whiteMin := uint8(max(hg.WhiteRGBThreshold, 195))
	curHand, _ := readRoundPair(eng, img, cat.UI.ROIs["board_hand_count"])
	spans := DetectWhiteCardSpans(img, contract.RectFromArray(hg.ScanBandROI), whiteMin, max(hg.MaxHandCards, 12), curHand, hg.UnselectedCardW)
	if len(spans) == 0 {
		handCnt := clamp(curHand, 1, max(hg.MaxHandCards, 12))
		if curHand <= 0 {
			handCnt = 8
		}
		cardW := max(hg.UnselectedCardW, 60.0)
		totalW := float64(handCnt) * cardW
		startX := hg.HandCenterX - totalW*0.5
		cw := int(math.Round(cardW))
		for i := range handCnt {
			x0 := int(math.Round(startX + float64(i)*cardW))
			spans = append(spans, [2]int{x0, x0 + cw})
		}
	}

	// Batched single-strip rank OCR across all unlifted cards (1 OCR call instead of 8-10).
	stripRanks := readBatchHandRanks(eng, img, spans, hg)

	cards := make([]Card, 0, len(spans))
	for i, sp := range spans {
		x0, exposedW := sp[0], max(sp[1]-sp[0], 28)
		selected := IsCardLifted(img, x0, exposedW, hg.LiftYRange, whiteMin)
		yTop := hg.UnselectedCardY1
		if selected {
			yTop = hg.SelectedCardY1
		}
		rank := 0
		if !selected {
			rank = stripRanks[i]
		}
		if rank == 0 {
			rankROI := contract.Rect{
				X: max(x0+hg.RankCropROI[0]-2, 0),
				Y: yTop + hg.RankCropROI[1],
				W: max(hg.RankCropROI[2]+3, 32),
				H: max(hg.RankCropROI[3], 24),
			}
			rank = parseRankText(eng, img, rankROI)
		}
		suitX := x0 + hg.CenterSuitROI[0]
		suitMaxW := max(sp[1]-1-suitX, 18)
		suitROI := contract.Rect{
			X: suitX,
			Y: yTop + hg.CenterSuitROI[1],
			W: min(max(hg.CenterSuitROI[2], 24), suitMaxW),
			H: max(hg.CenterSuitROI[3], 28),
		}
		suit := classifySuitRGB(img, suitROI, hg.SuitRGBPrototypes)
		cards = append(cards, Card{
			Rank:     rank,
			Suit:     suit,
			Selected: selected,
			ClickXY:  contract.Point{X: x0 + exposedW/2, Y: hg.ClickY},
		})
	}
	InferBracketedSortedRanks(cards)
	return cards, rc
}

func readBatchHandRanks(eng *vision.Engine, img *image.RGBA, spans [][2]int, hg HandGeometrySpec) []int {
	out := make([]int, len(spans))
	if len(spans) == 0 || img == nil {
		return out
	}
	minX := spans[0][0]
	maxX := spans[len(spans)-1][1]
	stripROI := contract.Rect{
		X: max(minX-4, 0),
		Y: max(hg.UnselectedCardY1+hg.RankCropROI[1]-1, 0),
		W: max(maxX-minX+8, 40),
		H: max(hg.RankCropROI[3]+2, 28),
	}
	lines, err := eng.OCR(img, stripROI, contract.AnchorCenter, false)
	if err != nil {
		return out
	}
	bestSlotDist := make([]int, len(spans))
	for i := range bestSlotDist {
		bestSlotDist[i] = 1 << 20
	}
	for _, ln := range lines {
		// 过滤卡面人物/花纹误检出的小噪点（真实点数高度为 22~27px）。
		if ln.Box.H < 15 {
			continue
		}
		r := parseRankString(ln.Text)
		if r == 0 {
			continue
		}
		cx := ln.Box.X + ln.Box.W/2
		bestIdx := -1
		bestDist := 1 << 20
		for i, sp := range spans {
			exposedW := max(sp[1]-sp[0], 28)
			maxDist := min(max(exposedW/2+4, 24), 34)
			rankAnchorX := sp[0] + 13
			d := cx - rankAnchorX
			if d < 0 {
				d = -d
			}
			if d < maxDist && d < bestDist {
				bestDist = d
				bestIdx = i
			}
		}
		if bestIdx >= 0 && bestDist < bestSlotDist[bestIdx] {
			bestSlotDist[bestIdx] = bestDist
			out[bestIdx] = r
		}
	}
	return out
}

// InferBracketedSortedRanks 在手牌按点数降序排列时，依据左右紧邻合法牌面补全被夹逼唯一的漏识牌（如 Q-?-10 必为 J，K-?-K 必为 K）。
func InferBracketedSortedRanks(cards []Card) {
	if len(cards) < 3 {
		return
	}
	prevKnown := 0
	knownCount := 0
	for _, c := range cards {
		if c.Rank < 2 || c.Rank > 14 {
			continue
		}
		if prevKnown > 0 && c.Rank > prevKnown {
			return // 非点数降序（如按花色排序），不做邻居推断
		}
		prevKnown = c.Rank
		knownCount++
	}
	if knownCount < 4 {
		return
	}
	for i := 1; i < len(cards)-1; i++ {
		if cards[i].Rank != 0 {
			continue
		}
		left, right := cards[i-1].Rank, cards[i+1].Rank
		if left < 2 || right < 2 {
			continue
		}
		if left == right {
			cards[i].Rank = left
		} else if left-right == 2 {
			cards[i].Rank = left - 1
		}
	}
}
