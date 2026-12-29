package scarletgambit

import (
	"image"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

var reTrailingPrice = regexp.MustCompile(`(\d{1,2})\s*[\|｜]?\s*$`)

func waitForShopReady(sess *platform.Session, eng *vision.Engine, cat *Catalog, timeout time.Duration) (*image.RGBA, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if sess.Stopping() {
			return nil, false
		}
		img, err := sess.Capture()
		if err != nil {
			return nil, false
		}
		if isShopScreenVisible(eng, img, cat) {
			return img, true
		}
		if time.Now().After(deadline) {
			return img, false
		}
		if err := sess.SleepInterruptible(240 * time.Millisecond); err != nil {
			return nil, false
		}
	}
}

func isShopScreenVisible(eng *vision.Engine, img *image.RGBA, cat *Catalog) bool {
	if hdr, ok := cat.UI.ROIs["shop_header"]; ok {
		if txt, err := eng.OCRText(img, contract.RectFromArray(hdr), contract.AnchorCenter, false); err == nil {
			if _, hit := eng.HasTerm(txt, "scarletgambit.shop_title"); hit {
				return true
			}
		}
	}
	if bar, ok := cat.UI.ROIs["state_bottom_bar"]; ok {
		if txt, err := eng.OCRText(img, contract.RectFromArray(bar), contract.AnchorCenter, false); err == nil {
			if _, hit := eng.HasTerm(txt, "scarletgambit.next_round"); hit {
				return true
			}
		}
	}
	return false
}

// readSettledShopCoins ignores negative floating deduction animations ("-4", "-9")
// and waits briefly until a clean non-negative coin balance is visible.
func readSettledShopCoins(sess *platform.Session, eng *vision.Engine, firstImg *image.RGBA, cat *Catalog) (int, bool) {
	roi, ok := cat.UI.ROIs["shop_insider_info"]
	if !ok {
		return 0, false
	}
	tryRead := func(im *image.RGBA) (int, bool) {
		txt, err := eng.OCRText(im, contract.RectFromArray(roi), contract.AnchorCenter, false)
		if err != nil {
			return 0, false
		}
		clean := strings.TrimSpace(txt)
		if clean == "" || strings.ContainsAny(clean, "-−–+") {
			return 0, false
		}
		m := reFirstInt.FindString(clean)
		if m == "" {
			return 0, false
		}
		v, pErr := strconv.Atoi(m)
		if pErr != nil || v < 0 || v > 500 {
			return 0, false
		}
		return v, true
	}

	if v, good := tryRead(firstImg); good {
		return v, true
	}
	for range 5 {
		if sess.Stopping() {
			return 0, false
		}
		if err := sess.SleepInterruptible(220 * time.Millisecond); err != nil {
			return 0, false
		}
		im, err := sess.Capture()
		if err != nil {
			return 0, false
		}
		if v, good := tryRead(im); good {
			return v, true
		}
	}
	return 0, false
}

func readShopInformantCount(eng *vision.Engine, img *image.RGBA, cat *Catalog) (int, int) {
	roi, ok := cat.UI.ROIs["shop_informants_count"]
	if !ok {
		return 0, 0
	}
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false)
	if err != nil {
		return 0, 0
	}
	if m := reRoundPair.FindStringSubmatch(txt); len(m) == 3 {
		cur, e1 := strconv.Atoi(m[1])
		tot, e2 := strconv.Atoi(m[2])
		if e1 == nil && e2 == nil && cur >= 0 && tot >= 4 && tot <= 9 {
			return cur, tot
		}
	}
	return 0, 0
}

// ReadShopOffers parses all 4 shop slots using a single OCR call per slot plus
// description-disambiguated catalog matching (preventing homograph misreads).
func ReadShopOffers(eng *vision.Engine, img *image.RGBA, cat *Catalog) ([]ShopOffer, int, int) {
	insiderInfo := readNonNegROIInt(eng, img, cat.UI.ROIs["shop_insider_info"], 0)
	rerollCost := readNonNegROIInt(eng, img, cat.UI.ROIs["shop_reroll_cost"], 5)
	anchors := selectOCRAnchors(eng, cat)
	soldOutKWs := append(slices.Clone(eng.TermList("scarletgambit.sold_out")), anchors.Keywords["sold_out"]...)
	purchaseKWs := append(slices.Clone(eng.TermList("scarletgambit.purchase")), anchors.Keywords["purchase"]...)

	offers := make([]ShopOffer, 0, len(cat.UI.ShopSlots))
	for _, sl := range cat.UI.ShopSlots {
		txt, _ := eng.OCRText(img, contract.RectFromArray(sl.TextROI), contract.AnchorCenter, false)
		norm := vision.NormalizeText(txt)
		_, hitSoldOut := vision.ContainsAnyNormalized(txt, soldOutKWs)
		_, hitBuy := vision.ContainsAnyNormalized(txt, purchaseKWs)
		soldOut := hitSoldOut || norm == ""
		if !soldOut && !hitBuy {
			btnROI := contract.Rect{
				X: sl.PurchasePoint[0] - 50,
				Y: sl.PurchasePoint[1] - 16,
				W: 100,
				H: 32,
			}
			btnTxt, _ := eng.OCRText(img, btnROI, contract.AnchorCenter, false)
			_, hitBuy = vision.ContainsAnyNormalized(btnTxt, purchaseKWs)
			if !hitBuy {
				soldOut = true
			}
		}
		price := ExtractPurchasePrice(txt, purchaseKWs)
		if !soldOut && price < 0 {
			price = readNonNegROIInt(eng, img, sl.PriceROI, 4)
		}
		kind, itemID := MatchShopItemByDesc(txt, sl.DefaultKind, cat)
		edition := parseEditionFromText(txt)
		_, fated := eng.HasTerm(txt, "scarletgambit.fated")
		offers = append(offers, ShopOffer{
			SlotIndex: sl.SlotIndex,
			Kind:      kind,
			ItemID:    itemID,
			Edition:   edition,
			Fated:     fated,
			Price:     max(price, 0),
			SoldOut:   soldOut,
		})
	}
	return offers, rerollCost, insiderInfo
}

func readNonNegROIInt(eng *vision.Engine, img *image.RGBA, roi [4]int, fallback int) int {
	txt, err := eng.OCRText(img, contract.RectFromArray(roi), contract.AnchorCenter, false)
	if err != nil {
		return fallback
	}
	if strings.ContainsAny(txt, "-−–") {
		return fallback
	}
	m := reFirstInt.FindString(txt)
	if m == "" {
		return fallback
	}
	v, err := strconv.Atoi(m)
	if err != nil {
		return fallback
	}
	return v
}

// ExtractPurchasePrice 从商店按钮文案中提取购买价格（支持多语系购买关键词）。
func ExtractPurchasePrice(txt string, purchaseKWs []string) int {
	lower := strings.ToLower(txt)
	for _, kw := range purchaseKWs {
		nkw := strings.ToLower(strings.TrimSpace(kw))
		if nkw == "" {
			continue
		}
		idx := strings.Index(lower, nkw)
		if idx <= 0 {
			continue
		}
		if m := reTrailingPrice.FindStringSubmatch(lower[:idx]); len(m) == 2 {
			if p, err := strconv.Atoi(m[1]); err == nil {
				return p
			}
		}
	}
	return -1
}

func parseEditionFromText(txt string) EditionID {
	if _, ok := vision.ContainsAnyNormalized(txt, platform.AllLocaleTerms("scarletgambit.edition.delight")); ok {
		return EditionDelight
	}
	if _, ok := vision.ContainsAnyNormalized(txt, platform.AllLocaleTerms("scarletgambit.edition.cunning")); ok {
		return EditionCunning
	}
	if _, ok := vision.ContainsAnyNormalized(txt, platform.AllLocaleTerms("scarletgambit.edition.fear")); ok {
		return EditionFear
	}
	return EditionNone
}

// MatchShopItemByDesc 通过标题命中与描述词重叠度消歧识别商店商品条目。
func MatchShopItemByDesc(rawText, defaultKind string, cat *Catalog) (string, string) {
	cleaned := rawText
	correctionsByLocale := platform.OCRCorrections()
	for _, loc := range slices.Sorted(maps.Keys(correctionsByLocale)) {
		pairs := correctionsByLocale[loc]
		for _, from := range slices.Sorted(maps.Keys(pairs)) {
			cleaned = strings.ReplaceAll(cleaned, from, pairs[from])
		}
	}
	norm := vision.NormalizeText(cleaned)
	if norm == "" {
		return defaultKind, ""
	}
	var infHits []string
	seenInf := map[string]bool{}
	for k, id := range cat.NameToInformant {
		if len(k) >= 2 && strings.Contains(norm, k) && !seenInf[id] {
			seenInf[id] = true
			infHits = append(infHits, id)
		}
	}
	if len(infHits) > 0 {
		cands := slices.Clone(infHits)
		for _, id := range infHits {
			for loc, name := range cat.Informants[id].Names {
				if name == "" {
					continue
				}
				for otherID, otherSpec := range cat.Informants {
					if !seenInf[otherID] && otherSpec.Names[loc] != "" && runeEditDist(name, otherSpec.Names[loc]) <= 1 {
						seenInf[otherID] = true
						cands = append(cands, otherID)
					}
				}
			}
		}
		bestID, bestSim := infHits[0], -1.0
		for _, id := range cands {
			if sim := bestDescOverlap(norm, cat.Informants[id].Descriptions); sim > bestSim {
				bestSim, bestID = sim, id
			}
		}
		return "informant", bestID
	}
	for k, id := range cat.NameToDrink {
		if len(k) >= 2 && strings.Contains(norm, k) {
			return "drink", id
		}
	}
	for k, id := range cat.NameToWaxSeal {
		if len(k) >= 2 && strings.Contains(norm, k) {
			return "wax_seal", id
		}
	}
	bestID, bestSim := "", 0.0
	for id, spec := range cat.Informants {
		if sim := bestDescOverlap(norm, spec.Descriptions); sim > bestSim {
			bestSim, bestID = sim, id
		}
	}
	if bestID != "" && bestSim >= 0.72 {
		return "informant", bestID
	}
	return defaultKind, ""
}

func bestDescOverlap(normOCR string, descs map[string]string) float64 {
	best := 0.0
	for _, d := range descs {
		if nd := vision.NormalizeText(d); nd != "" {
			if sim := bigramContainment(nd, normOCR); sim > best {
				best = sim
			}
		}
	}
	return best
}

func bigramContainment(ref, hay string) float64 {
	rr := []rune(ref)
	if len(rr) < 2 {
		return 0
	}
	hits := 0
	for i := 0; i+1 < len(rr); i++ {
		if strings.Contains(hay, string(rr[i:i+2])) {
			hits++
		}
	}
	return float64(hits) / float64(len(rr)-1)
}

func runeEditDist(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev, cur := make([]int, len(rb)+1), make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i, ca := range ra {
		cur[0] = i + 1
		for j, cb := range rb {
			cost := 1
			if ca == cb {
				cost = 0
			}
			cur[j+1] = min(cur[j]+1, min(prev[j+1]+1, prev[j]+cost))
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
