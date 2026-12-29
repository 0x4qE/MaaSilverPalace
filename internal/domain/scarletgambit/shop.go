package scarletgambit

import (
	"time"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type ShopOffer struct {
	SlotIndex int       `json:"slot_index"`
	Kind      string    `json:"kind"` // "informant" | "drink" | "wax_seal"
	ItemID    string    `json:"item_id"`
	Edition   EditionID `json:"edition,omitempty"`
	Fated     bool      `json:"fated,omitempty"`
	Price     int       `json:"price"`
	SoldOut   bool      `json:"sold_out"`
}

type ShopDecision struct {
	BuySlotIndex       int     `json:"buy_slot_index"`       // -1 if none
	SellInformantIndex int     `json:"sell_informant_index"` // -1 if none; sell before buying into full board
	Reroll             bool    `json:"reroll"`
	Score              float64 `json:"score"`
}

type buildProfile struct {
	hasChips     bool
	hasIntegrity bool
	hasXMult     bool
	tags         map[string]int
	favoredHands map[HandTypeID]float64
}

func analyzeBuildProfile(rc RunContext, cat *Catalog) buildProfile {
	bp := buildProfile{
		tags:         map[string]int{},
		favoredHands: map[HandTypeID]float64{},
	}
	if rc.CharacterID == "06_gratia" {
		bp.favoredHands[HandFlush] += 22.0
		bp.tags["flush"] += 2
		bp.tags["suit_moon"]++
		bp.tags["suit_feather"]++
	}
	if rc.CharacterID == "03_lorin" {
		bp.tags["no_face"] = 1
	}
	for _, inf := range rc.Informants {
		if inf.Edition == EditionFear {
			bp.hasChips = true
		}
		if inf.Edition == EditionCunning {
			bp.hasIntegrity = true
		}
		if inf.Edition == EditionDelight {
			bp.hasXMult = true
		}
		spec, ok := cat.Informants[inf.ID]
		if !ok {
			continue
		}
		for _, tag := range spec.Tags {
			bp.tags[tag]++
			switch tag {
			case "chips":
				bp.hasChips = true
			case "integrity":
				bp.hasIntegrity = true
			case "x_integrity":
				bp.hasXMult = true
			case "flush":
				bp.favoredHands[HandFlush] += 18.0
			case "straight":
				bp.favoredHands[HandStraight] += 18.0
			case "one_pair":
				bp.favoredHands[HandOnePair] += 18.0
			case "two_pair":
				bp.favoredHands[HandTwoPair] += 18.0
			case "three_of_a_kind":
				bp.favoredHands[HandThreeOfAKind] += 16.0
			}
		}
	}
	for ht, lv := range rc.HandLevels {
		if lv >= 2 {
			bp.favoredHands[ht] += float64(lv-1) * 5.0
		}
	}
	return bp
}

// PlanShopStep evaluates shop offers via the 6-round forward ValueShop simulation
// (supporting swaps on full boards, scaling projections, and interest-cap discipline).
func PlanShopStep(offers []ShopOffer, rerollCost, rerollsDone int, rc RunContext, cat *Catalog) ShopDecision {
	return planShopStepES(offers, rerollCost, rerollsDone, rc, cat)
}

// ShopAction implements SGShopAction CustomAction using a settled-frame bounded loop
// that waits through drink animations and coin deduction popups and syncs live slot counts.
type ShopAction struct {
	cfg     config.Snapshot
	paths   platform.Paths
	diag    *platform.DiagStream
	bus     *platform.InputBus
	tracker *RuntimeTracker
}

func NewShopAction(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream, bus *platform.InputBus, tracker *RuntimeTracker) *ShopAction {
	return &ShopAction{cfg: cfg, paths: paths, diag: diag, bus: bus, tracker: tracker}
}

var _ maa.CustomActionRunner = (*ShopAction)(nil)

func (a *ShopAction) Run(ctx *maa.Context, _ *maa.CustomActionArg) bool {
	sess, err := platform.NewSession(ctx, a.cfg, a.paths, a.diag)
	if err != nil {
		return false
	}
	scfg, _, _ := a.tracker.Snapshot()
	if scfg.DryRun {
		return true
	}
	cat, err := LoadCatalog(a.paths.DataPath())
	if err != nil {
		return false
	}
	eng := vision.NewEngine(sess, a.paths.ActiveLocale())

	for range 8 {
		if sess.Stopping() {
			return false
		}
		img, ready := waitForShopReady(sess, eng, cat, 3600*time.Millisecond)
		if !ready || img == nil {
			return true
		}
		if occ, maxS := readShopInformantCount(eng, img, cat); maxS >= 4 {
			a.tracker.SyncShopSlots(occ, maxS)
		}
		offers, rerollCost, insiderInfo := ReadShopOffers(eng, img, cat)
		if settled, ok := readSettledShopCoins(sess, eng, img, cat); ok {
			insiderInfo = settled
		}
		for i := range offers {
			if a.tracker.IsShopSlotBlocked(offers[i].SlotIndex) {
				offers[i].SoldOut = true
			}
		}
		_, _, rerolls := a.tracker.Snapshot()
		rc := a.tracker.BuildShopContext(insiderInfo, cat)
		dec := PlanShopStep(offers, rerollCost, rerolls, rc, cat)

		if dec.BuySlotIndex >= 0 && dec.BuySlotIndex < len(cat.UI.ShopSlots) {
			if dec.SellInformantIndex >= 0 {
				if !a.sellInformantSlot(sess, eng, cat, dec.SellInformantIndex, max(rc.MaxInformants, 5), insiderInfo) {
					a.tracker.RecordShopBuyAttempt(dec.BuySlotIndex, insiderInfo)
					a.tracker.RecordShopBuyAttempt(dec.BuySlotIndex, insiderInfo)
					continue
				}
				if sImg, ok := waitForShopReady(sess, eng, cat, 1500*time.Millisecond); ok && sImg != nil {
					if settled, okC := readSettledShopCoins(sess, eng, sImg, cat); okC {
						insiderInfo = settled
					}
				}
			}
			if a.tracker.RecordShopBuyAttempt(dec.BuySlotIndex, insiderInfo) {
				bought := offers[dec.BuySlotIndex]
				pt := cat.UI.ShopSlots[dec.BuySlotIndex].PurchasePoint
				_ = a.bus.ClickRef(sess, pt[0], pt[1], contract.AnchorCenter, false)
				// Drinks trigger a ~2.8s full-screen upgrade animation; wait until shop UI returns.
				waitDur := 650 * time.Millisecond
				if bought.Kind == "drink" {
					waitDur = 1400 * time.Millisecond
				}
				_ = sess.SleepInterruptible(waitDur)
				afterImg, okReady := waitForShopReady(sess, eng, cat, 3800*time.Millisecond)
				if okReady && afterImg != nil {
					afterInfo, okCoins := readSettledShopCoins(sess, eng, afterImg, cat)
					if (okCoins && afterInfo < insiderInfo) || bought.Price == 0 {
						a.tracker.RecordShopPurchase(bought, cat)
					} else if bought.Kind == "drink" {
						// Verify slot turned into sold-out after drink animation even if coin OCR missed.
						postOffers, _, _ := ReadShopOffers(eng, afterImg, cat)
						if dec.BuySlotIndex < len(postOffers) && postOffers[dec.BuySlotIndex].SoldOut {
							a.tracker.RecordShopPurchase(bought, cat)
						}
					}
				}
				continue
			}
		}
		if dec.Reroll {
			if xy, ok := cat.UI.Buttons["shop_reroll"]; ok {
				a.tracker.RecordShopReroll()
				_ = a.bus.ClickRef(sess, xy[0], xy[1], contract.AnchorCenter, false)
				_ = sess.SleepInterruptible(650 * time.Millisecond)
				continue
			}
		}
		break
	}

	if _, ok := waitForShopReady(sess, eng, cat, 2200*time.Millisecond); ok {
		if xy, hasBtn := cat.UI.Buttons["shop_next_round"]; hasBtn {
			a.tracker.ResetShopRerolls()
			_ = sess.SleepInterruptible(180 * time.Millisecond)
			_ = a.bus.ClickRef(sess, xy[0], xy[1], contract.AnchorCenter, false)
			_ = sess.SleepInterruptible(650 * time.Millisecond)
		}
	}
	return true
}

func (a *ShopAction) sellInformantSlot(sess *platform.Session, eng *vision.Engine, cat *Catalog, slotIdx, maxSlots, beforeCoins int) bool {
	slotXY := informantShopSlotXY(slotIdx, maxSlots)
	_ = a.bus.ClickRef(sess, slotXY[0], slotXY[1], contract.AnchorCenter, false)
	_ = sess.SleepInterruptible(320 * time.Millisecond)
	popImg, err := sess.Capture()
	if err != nil {
		return false
	}
	popROI := contract.Rect{X: slotXY[0] + 40, Y: max(slotXY[1]-45, 0), W: 165, H: 110}
	popTxt, _ := eng.OCRText(popImg, popROI, contract.AnchorCenter, false)
	if _, canSell := eng.HasTerm(popTxt, "scarletgambit.sell_btn"); !canSell {
		// Dismiss non-sellable (e.g. Fated) popup safely on empty top-right space.
		_ = a.bus.ClickRef(sess, 1130, 110, contract.AnchorCenter, false)
		_ = sess.SleepInterruptible(260 * time.Millisecond)
		return false
	}
	_ = a.bus.ClickRef(sess, slotXY[0]+116, slotXY[1], contract.AnchorCenter, false)
	_ = sess.SleepInterruptible(500 * time.Millisecond)
	afterImg, ok := waitForShopReady(sess, eng, cat, 1500*time.Millisecond)
	if !ok || afterImg == nil {
		return false
	}
	afterCoins, okCoins := readSettledShopCoins(sess, eng, afterImg, cat)
	if okCoins && afterCoins > beforeCoins {
		a.tracker.RemoveInformantAt(slotIdx)
		return true
	}
	return false
}

// informantShopSlotXY returns the exact 1280x720 shop center for informant slot i,
// switching between standard 5-slot stride (43.25px) and compressed 6-slot Alf stride (36.1px).
func informantShopSlotXY(idx, maxSlots int) [2]int {
	if maxSlots >= 6 {
		ys := [6]int{185, 221, 257, 294, 330, 366}
		return [2]int{226, ys[clamp(idx, 0, 5)]}
	}
	ys := [5]int{185, 228, 272, 315, 358}
	return [2]int{226, ys[clamp(idx, 0, 4)]}
}
