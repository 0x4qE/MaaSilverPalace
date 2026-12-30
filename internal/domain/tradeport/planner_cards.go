package tradeport

import (
	"cmp"
	"slices"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type ocrToken struct {
	col  int
	cy   int
	text string
	val  int
}

type rawCard struct {
	col     int
	name    string
	price   int
	titleY  int
	clickY  int
	soldOut bool
	locked  bool
}

func nearestIdx(vals []int, pos, maxDist int) (int, bool) {
	bestI, bestD := -1, maxDist+1
	for i, v := range vals {
		d := max(pos-v, v-pos)
		if d < bestD {
			bestD, bestI = d, i
		}
	}
	return bestI, bestI >= 0
}

func isWatermark(txt string) bool {
	u := strings.ToUpper(strings.Trim(txt, " \t.,:;!?'\"-()[]"))
	return watermarks[u]
}

// GroupShopCards 将网格区单次 OCR 结果按价格锚点与滚动无关聚类归组到卡片，
// 支持英文多行标题拼接、售罄/等级锁定角标绑定，并把点击点落在插画中心。
func GroupShopCards(tab string, lines []vision.OCRLine, lay Layout) []ShopCard {
	cols, rows := lay.GridColsX, lay.GridRowsY
	if len(cols) == 0 || len(rows) == 0 {
		return nil
	}
	halfW := lay.CardHalfWH[0]
	if halfW <= 0 {
		halfW = 60
	}
	soldKWs := lay.Keywords("sold_out")
	lockedKWs := lay.Keywords("locked_item")

	var prices, texts, soldBadges, lockBadges, stockZeros []ocrToken
	for _, ln := range lines {
		txt := strings.TrimSpace(ln.Text)
		if txt == "" {
			continue
		}
		cx, cy := ln.Box.X+ln.Box.W/2, ln.Box.Y+ln.Box.H/2
		cIdx, okC := nearestIdx(cols, cx, halfW+10)
		if !okC {
			continue
		}
		low := strings.ToLower(txt)
		switch {
		case matchesAny(txt, soldKWs):
			soldBadges = append(soldBadges, ocrToken{col: cIdx, cy: cy, text: txt})
		case matchesAny(txt, lockedKWs):
			lockBadges = append(lockBadges, ocrToken{col: cIdx, cy: cy, text: txt})
		case strings.Contains(txt, "限购") || strings.Contains(low, "limit"):
			if rem, ok := ParseStockRemaining(txt); ok && rem <= 0 {
				stockZeros = append(stockZeros, ocrToken{col: cIdx, cy: cy, text: txt})
			}
		case reTimerText.MatchString(txt):
		case rePriceOnly.MatchString(txt):
			if val, ok := ParsePositiveInt(txt); ok && val > 0 {
				prices = append(prices, ocrToken{col: cIdx, cy: cy, val: val})
			}
		default:
			if len([]rune(txt)) >= 2 && !isWatermark(txt) {
				texts = append(texts, ocrToken{col: cIdx, cy: cy, text: txt})
			}
		}
	}

	usedText := make([]bool, len(texts))
	cards := buildPriceAnchoredCards(prices, texts, usedText)
	cards = append(cards, buildFallbackCards(texts, usedText, cards, rows, lay.CardClickDY)...)
	attachCardBadges(cards, soldBadges, lockBadges, stockZeros)

	slices.SortFunc(cards, func(a, b rawCard) int { return cmp.Compare(a.titleY, b.titleY) })
	out := make([]ShopCard, 0, len(cards))
	curRow, curBandY := -1, -999
	for _, rc := range cards {
		if curRow < 0 || rc.titleY-curBandY > 45 {
			curRow++
			curBandY = rc.titleY
		}
		out = append(out, ShopCard{
			Tab:     tab,
			Row:     curRow,
			Col:     rc.col,
			Name:    rc.name,
			Price:   rc.price,
			SoldOut: rc.soldOut,
			Locked:  rc.locked,
			Click:   contract.Point{X: cols[rc.col], Y: rc.clickY},
		})
	}
	slices.SortFunc(out, func(a, b ShopCard) int {
		if a.Row != b.Row {
			return cmp.Compare(a.Row, b.Row)
		}
		return cmp.Compare(a.Col, b.Col)
	})
	return out
}

func matchesAny(txt string, kws []string) bool {
	if len(kws) == 0 {
		return false
	}
	_, hit := vision.ContainsAnyNormalized(txt, kws)
	return hit
}

func buildPriceAnchoredCards(prices, texts []ocrToken, usedText []bool) []rawCard {
	var cards []rawCard
	for _, pr := range prices {
		var matched []int
		for ti, tk := range texts {
			if usedText[ti] || tk.col != pr.col {
				continue
			}
			if dy := tk.cy - pr.cy; dy >= 24 && dy <= 72 {
				matched = append(matched, ti)
			}
		}
		if len(matched) == 0 {
			continue
		}
		slices.SortFunc(matched, func(a, b int) int { return cmp.Compare(texts[a].cy, texts[b].cy) })
		parts := make([]string, 0, len(matched))
		sumY := 0
		for _, ti := range matched {
			usedText[ti] = true
			parts = append(parts, texts[ti].text)
			sumY += texts[ti].cy
		}
		cards = append(cards, rawCard{
			col:    pr.col,
			name:   strings.Join(parts, " "),
			price:  pr.val,
			titleY: sumY / len(matched),
			clickY: min(max(pr.cy-56, 155), 680),
		})
	}
	return cards
}

func buildFallbackCards(texts []ocrToken, usedText []bool, anchored []rawCard, rows []int, clickDY int) []rawCard {
	type band struct{ titleY, clickY, count int }
	var bands []band
	for _, c := range anchored {
		placed := false
		for i := range bands {
			if max(c.titleY-bands[i].titleY, bands[i].titleY-c.titleY) <= 28 {
				bands[i].titleY = (bands[i].titleY*bands[i].count + c.titleY) / (bands[i].count + 1)
				bands[i].clickY = (bands[i].clickY*bands[i].count + c.clickY) / (bands[i].count + 1)
				bands[i].count++
				placed = true
				break
			}
		}
		if !placed {
			bands = append(bands, band{titleY: c.titleY, clickY: c.clickY, count: 1})
		}
	}

	type grpKey struct{ col, bandIdx int }
	type grpVal struct {
		tokens []ocrToken
		clickY int
	}
	groups := map[grpKey]*grpVal{}
	for ti, tk := range texts {
		if usedText[ti] {
			continue
		}
		bIdx, clickY := -1, 0
		bestD := 23
		for i, bd := range bands {
			if d := max(tk.cy-bd.titleY, bd.titleY-tk.cy); d < bestD {
				bestD, bIdx, clickY = d, i, bd.clickY
			}
		}
		if bIdx < 0 {
			for rIdx, ry := range rows {
				if dy := tk.cy - ry; dy >= 30 && dy <= 96 {
					bIdx = len(bands) + rIdx
					clickY = min(max(ry+clickDY, 155), 680)
					break
				}
			}
		}
		if bIdx < 0 {
			continue
		}
		k := grpKey{col: tk.col, bandIdx: bIdx}
		if g, ok := groups[k]; ok {
			g.tokens = append(g.tokens, tk)
		} else {
			groups[k] = &grpVal{tokens: []ocrToken{tk}, clickY: clickY}
		}
	}

	var out []rawCard
	for k, g := range groups {
		slices.SortFunc(g.tokens, func(a, b ocrToken) int { return cmp.Compare(a.cy, b.cy) })
		parts := make([]string, 0, len(g.tokens))
		sumY := 0
		for _, tk := range g.tokens {
			parts = append(parts, tk.text)
			sumY += tk.cy
		}
		out = append(out, rawCard{
			col:    k.col,
			name:   strings.Join(parts, " "),
			titleY: sumY / len(g.tokens),
			clickY: g.clickY,
		})
	}
	return out
}

func attachCardBadges(cards []rawCard, soldBadges, lockBadges, stockZeros []ocrToken) {
	for i := range cards {
		c := &cards[i]
		for _, b := range soldBadges {
			if b.col == c.col && c.titleY-b.cy >= 35 && c.titleY-b.cy <= 115 {
				c.soldOut = true
			}
		}
		for _, b := range lockBadges {
			if b.col == c.col && c.titleY-b.cy >= 35 && c.titleY-b.cy <= 115 {
				c.locked = true
			}
		}
		for _, b := range stockZeros {
			if b.col == c.col && c.titleY-b.cy >= 115 && c.titleY-b.cy <= 195 {
				c.soldOut = true
			}
		}
	}
}
