package scarletgambit

import (
	"math/rand/v2"
	"slices"
	"sync"
)

// Default target curves calibrated against live Difficulty I–III (6–10 rounds) and VII–VIII (14 rounds).
var (
	defaultTargetCurve14 = []int{150, 225, 300, 1500, 2250, 3000, 4000, 6000, 8000, 10000, 15000, 20000, 25000, 37500}
	defaultTargetCurve8  = []int{120, 225, 300, 1000, 1500, 2000, 2800, 3800, 5000, 6500}
)

var horizonWeights = [6]float64{1.0, 0.8, 0.6, 0.5, 0.4, 0.3}

type growthProjection struct {
	stat string
	step float64
}

// Per-round expected permanent scaling growth for ValueShop 6-round projection.
var shopGrowthModel = map[string]growthProjection{
	"twin_crown":       {stat: "integrity", step: 8.0 * 1.5},
	"saturated_set":    {stat: "integrity", step: 4.0 * 1.0},
	"asceticism":       {stat: "x_integrity", step: 0.3 * 0.5},
	"solitary_crown":   {stat: "integrity", step: 4.0 * 0.9},
	"stable_structure": {stat: "integrity", step: 10.0 * 0.45},
	"rhythm_crown":     {stat: "chips", step: 15.0 * 0.8},
	"double_dealer":    {stat: "x_integrity", step: 0.1 * 0.5},
}

// Core long-term scaling carries prioritized before the final shop.
var coreScalingInformants = map[string]bool{
	"twin_crown":    true,
	"saturated_set": true,
}

type probeCacheKey struct {
	charID   string
	handSize int
	plays    int
	discards int
	rounds   int
}

var (
	probeMu    sync.RWMutex
	probeCache = map[probeCacheKey][][]Card{}
)

func getShopProbeHands(charID string, handSize, plays, discards, rounds int) [][]Card {
	key := probeCacheKey{charID: charID, handSize: handSize, plays: plays, discards: discards, rounds: rounds}
	probeMu.RLock()
	if cached, ok := probeCache[key]; ok {
		probeMu.RUnlock()
		return cached
	}
	probeMu.RUnlock()

	deck := StandardDeck(charID)
	drawSz := min(len(deck), max(handSize+min(1, discards), 5))
	totalHands := max(rounds*plays, 1)
	rng := rand.New(rand.NewPCG(0x76616c756573686f, 0x7070726f62657331)) //nolint:gosec // 商店估价探针使用确定性非加密 PRNG
	perm := make([]int, len(deck))
	for i := range perm {
		perm[i] = i
	}
	hands := make([][]Card, totalHands)
	for h := range totalHands {
		for i := range drawSz {
			j := i + rng.IntN(len(perm)-i)
			perm[i], perm[j] = perm[j], perm[i]
		}
		draw := make([]Card, drawSz)
		for i := range drawSz {
			draw[i] = deck[perm[i]]
		}
		hands[h] = draw
	}

	probeMu.Lock()
	probeCache[key] = hands
	probeMu.Unlock()
	return hands
}

const shopProbeRounds = 16

type shopEvalEnv struct {
	evalRC     RunContext
	targets    []int
	rnd        int
	left       int
	lastShop   bool
	noInterest bool
	freeSlots  int
	maxSeals   int
	lam        float64
	muBase     float64
	sigmaBase  float64
	baseVal    float64
	cat        *Catalog
	scoreCache map[string][]int
}

// planShopStepES evaluates shop offers using a 6-round forward Value-of-Lineup
// Monte Carlo simulation (adapted from MIT Gloaming02/silverpalace-auto es_value.py).
func planShopStepES(offers []ShopOffer, rerollCost, rerollsDone int, rc RunContext, cat *Catalog) ShopDecision {
	maxInfs, maxSeals, baseHand, maxPlays, maxDisc := effectiveShopParams(rc, cat)
	targets := buildTargetCurve(rc)
	rnd := clamp(rc.RoundNum, 1, len(targets))
	left := max(len(targets)-rnd, 0)
	lastShop := left <= 1
	noInterest := rc.CharacterID == "04_bentham" || lastShop

	const (
		lamBase   = 0.012
		muBase    = 0.016
		sigmaBase = 0.022
	)
	lam := 0.0
	if !lastShop {
		lam = lamBase * float64(min(left, 8)) / 8.0
	}

	evalRC := rc
	evalRC.MaxPlays = maxPlays
	evalRC.MaxDiscards = maxDisc
	evalRC.BaseHandSize = baseHand

	env := &shopEvalEnv{
		evalRC:     evalRC,
		targets:    targets,
		rnd:        rnd,
		left:       left,
		lastShop:   lastShop,
		noInterest: noInterest,
		freeSlots:  max(maxInfs-len(rc.Informants), 0),
		maxSeals:   maxSeals,
		lam:        lam,
		muBase:     muBase,
		sigmaBase:  sigmaBase,
		cat:        cat,
		scoreCache: map[string][]int{},
	}
	env.baseVal = valueLineupHorizon(env.evalRC, env.targets, env.rnd, env.cat, env.scoreCache)

	bestSlot, bestSell, bestScore := -1, -1, 0.0
	for _, off := range offers {
		if off.SoldOut || off.Price < 0 || off.ItemID == "" {
			continue
		}
		var net float64
		sellIdx := -1
		var ok bool
		switch off.Kind {
		case "drink":
			net, ok = evalDrinkOfferES(off, env)
		case "informant":
			net, sellIdx, ok = evalInformantOfferES(off, env)
		case "wax_seal":
			net, ok = evalWaxSealOfferES(off, env)
		}
		if ok && net > bestScore {
			bestScore, bestSlot, bestSell = net, off.SlotIndex, sellIdx
		}
	}
	if bestSlot >= 0 {
		return ShopDecision{BuySlotIndex: bestSlot, SellInformantIndex: bestSell, Score: bestScore}
	}
	return ShopDecision{
		BuySlotIndex:       -1,
		SellInformantIndex: -1,
		Reroll:             shouldRerollES(rerollCost, rerollsDone, env),
	}
}

func evalDrinkOfferES(off ShopOffer, env *shopEvalEnv) (float64, bool) {
	if off.Price > env.evalRC.InsiderInfo {
		return 0, false
	}
	spec, ok := env.cat.Drinks[off.ItemID]
	if !ok || spec.TargetHandType == "" {
		return 0, false
	}
	nextRC := cloneShopRC(env.evalRC)
	nextRC.HandLevels[spec.TargetHandType] = nextRC.HandLevel(spec.TargetHandType) + 1
	gain := valueLineupHorizon(nextRC, env.targets, env.rnd, env.cat, env.scoreCache) - env.baseVal
	drinkCost := env.lam*float64(off.Price) + interestPenaltyES(env.evalRC.InsiderInfo, off.Price, env.noInterest, env.muBase)
	if !env.lastShop && off.Price > 4 {
		drinkCost += 0.04
	}
	return gain - drinkCost, true
}

func evalInformantOfferES(off ShopOffer, env *shopEvalEnv) (float64, int, bool) {
	rc := env.evalRC
	if rc.HasInformant(off.ItemID) {
		return 0, -1, false
	}
	spec, ok := env.cat.Informants[off.ItemID]
	if !ok || !isInformantActionable(spec) {
		return 0, -1, false
	}
	if rc.CharacterID == "03_lorin" && slices.Contains(spec.Tags, "face_cards") && !rc.HasInformant("ensemble_cast") {
		return 0, -1, false
	}
	if off.ItemID == "binary_crown" && rc.HasInformant("radiate") {
		return 0, -1, false
	}
	candInf := makeActiveInformantFromOffer(off, spec)
	if env.freeSlots > 0 {
		if off.Price > rc.InsiderInfo {
			return 0, -1, false
		}
		nextRC := cloneShopRC(rc)
		nextRC.Informants = append(nextRC.Informants, candInf)
		gain := valueLineupHorizon(nextRC, env.targets, env.rnd, env.cat, env.scoreCache) - env.baseVal
		if off.ItemID == "silver_growth" && env.left > 2 {
			gain += 4.0 * float64(env.left-1) * env.lam
		}
		pen := interestPenaltyES(rc.InsiderInfo, off.Price, env.noInterest, env.muBase)
		if !env.lastShop {
			pen += env.sigmaBase / float64(max(env.freeSlots, 1))
			if off.Fated && !coreScalingInformants[off.ItemID] {
				pen += 0.015
			}
		}
		priority := 0.0
		if coreScalingInformants[off.ItemID] && !env.lastShop {
			priority = 1.0
		}
		return gain - env.lam*float64(off.Price) - pen + priority, -1, true
	}

	bestNet, bestSell, found := -1e9, -1, false
	for i, owned := range rc.Informants {
		refund, sellable := informantSellRefund(owned)
		if !sellable {
			continue
		}
		netCost := off.Price - refund
		if netCost > rc.InsiderInfo {
			continue
		}
		nextRC := cloneShopRC(rc)
		nextRC.Informants = append(slices.Clone(rc.Informants[:i]), rc.Informants[i+1:]...)
		nextRC.Informants = append(nextRC.Informants, candInf)
		gain := valueLineupHorizon(nextRC, env.targets, env.rnd, env.cat, env.scoreCache) - env.baseVal
		if off.ItemID == "silver_growth" && env.left > 2 {
			gain += 4.0 * float64(env.left-1) * env.lam
		}
		pen := interestPenaltyES(rc.InsiderInfo, max(netCost, 0), env.noInterest, env.muBase)
		if off.Fated && !coreScalingInformants[off.ItemID] && !env.lastShop {
			pen += 0.012
		}
		priority := 0.0
		if coreScalingInformants[off.ItemID] && !env.lastShop {
			priority = 0.5
		}
		net := gain - env.lam*float64(max(netCost, 0)) - pen + priority
		if !found || net > bestNet {
			bestNet, bestSell, found = net, i, true
		}
	}
	return bestNet, bestSell, found
}

func evalWaxSealOfferES(off ShopOffer, env *shopEvalEnv) (float64, bool) {
	rc := env.evalRC
	if len(rc.WaxSeals) >= env.maxSeals || off.Price > rc.InsiderInfo {
		return 0, false
	}
	spec, ok := env.cat.WaxSeals[off.ItemID]
	if !ok || spec.EffectKind != "gain_insider_info" || rc.InsiderInfo-off.Price < 10 {
		return 0, false
	}
	coinGain := min(rc.InsiderInfo-off.Price, 20) - off.Price
	if coinGain < 6 {
		return 0, false
	}
	return float64(coinGain) * max(env.lam, 0.008), true
}

func shouldRerollES(rerollCost, rerollsDone int, env *shopEvalEnv) bool {
	rc := env.evalRC
	hasRoom := env.freeSlots > 0 || hasAnySellableInformant(rc.Informants)
	reserve := 25
	if env.lastShop {
		reserve = 0
	} else if rc.CharacterID == "04_bentham" {
		reserve = 5
	}
	cost := max(rerollCost, 4)
	canReroll := env.left > 0 && hasRoom && rc.InsiderInfo >= cost && (env.lastShop || rerollsDone < 2)
	if canReroll && rc.InsiderInfo-cost >= reserve {
		return true
	}
	return canReroll && rerollsDone == 0 && env.left <= 3 && env.freeSlots >= 3 && rc.InsiderInfo >= 15
}
