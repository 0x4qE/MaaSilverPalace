package scarletgambit

import (
	"maps"
	"slices"
	"strings"
)

func effectiveShopParams(rc RunContext, cat *Catalog) (maxInfs, maxSeals, baseHand, maxPlays, maxDisc int) {
	maxInfs, maxSeals, baseHand, maxPlays, maxDisc = 5, 2, 8, 4, 3
	if ch, ok := cat.Characters[rc.CharacterID]; ok {
		maxInfs += ch.MaxInformantsDelta
		maxSeals += ch.MaxWaxSealsDelta
		baseHand += ch.StartingHandSizeDelta
		maxPlays += ch.StartingPlaysDelta
		maxDisc += ch.StartingDiscardsDelta
	}
	if rc.MaxInformants >= 4 && rc.MaxInformants <= 9 {
		maxInfs = rc.MaxInformants
	}
	if rc.BaseHandSize >= 5 && rc.BaseHandSize <= 12 {
		baseHand = rc.BaseHandSize
	}
	if rc.MaxPlays >= 1 && rc.MaxPlays <= 8 {
		maxPlays = rc.MaxPlays
	}
	if rc.MaxDiscards >= 0 && rc.MaxDiscards <= 8 {
		maxDisc = rc.MaxDiscards
	}
	return maxInfs, maxSeals, baseHand, maxPlays, maxDisc
}

func buildTargetCurve(rc RunContext) []int {
	total := rc.TotalRounds
	if total <= 0 {
		total = len(defaultTargetCurve14)
	}
	baseCurve := defaultTargetCurve14
	if total <= 10 {
		baseCurve = defaultTargetCurve8
	}
	curve := make([]int, total)
	for i := range total {
		if i < len(baseCurve) {
			curve[i] = baseCurve[i]
		} else {
			curve[i] = int(float64(curve[i-1]) * 1.45)
		}
	}
	// Rescale future targets when live observed targets differ from baseline curve.
	if len(rc.ObservedTargets) > 0 {
		maxRnd := 0
		for r, t := range rc.ObservedTargets {
			if r >= 1 && r <= total && t >= 100 {
				curve[r-1] = t
				if r > maxRnd && r <= len(baseCurve) {
					maxRnd = r
				}
			}
		}
		if maxRnd >= 3 {
			scale := float64(curve[maxRnd-1]) / float64(baseCurve[maxRnd-1])
			scale = max(min(scale, 2.5), 0.35)
			for i := maxRnd; i < total; i++ {
				if _, exact := rc.ObservedTargets[i+1]; !exact {
					curve[i] = int(float64(curve[i]) * scale)
				}
			}
		}
	}
	return curve
}

func valueLineupHorizon(rc RunContext, targets []int, curRnd int, cat *Catalog, cache map[string][]int) float64 {
	v := 0.0
	for j, w := range horizonWeights {
		idx := curRnd + j // next round is 0-indexed curRnd (since curRnd is 1-based completed round)
		if idx >= len(targets) {
			break
		}
		projRC := projectShopRC(rc, j)
		scores := evalProbeRoundScores(projRC, shopProbeRounds, cat, cache)
		t := float64(max(targets[idx], 1))
		sumCap := 0.0
		for _, sc := range scores {
			sumCap += min(float64(sc)/t, 1.0)
		}
		v += w * (sumCap / float64(max(len(scores), 1)))
	}
	return v
}

func projectShopRC(rc RunContext, roundsAhead int) RunContext {
	if roundsAhead <= 0 || len(rc.Informants) == 0 {
		return rc
	}
	hasGrowth := false
	for _, inf := range rc.Informants {
		if _, ok := shopGrowthModel[inf.ID]; ok {
			hasGrowth = true
			break
		}
	}
	if !hasGrowth {
		return rc
	}
	out := rc
	out.Informants = slices.Clone(rc.Informants)
	for i := range out.Informants {
		if g, ok := shopGrowthModel[out.Informants[i].ID]; ok {
			applyTrackedDelta(&out.Informants[i], g.stat, g.step*float64(roundsAhead))
		}
	}
	return out
}

func evalProbeRoundScores(rc RunContext, probeRnds int, cat *Catalog, cache map[string][]int) []int {
	key := shopEvalKey(rc)
	if cached, ok := cache[key]; ok {
		return cached
	}
	handSz := rc.BaseHandSize
	if handSz <= 0 {
		handSz = 8
	}
	plays := max(rc.MaxPlays, 1)
	disc := max(rc.MaxDiscards, 0)
	for _, inf := range rc.Informants {
		if spec, ok := cat.Informants[inf.ID]; ok {
			for _, e := range spec.Effects {
				handSz += e.MaxHandSizeDelta
				plays += e.ExtraPlays
				disc += e.ExtraDiscards
			}
		}
	}
	plays = max(plays, 1)
	disc = max(disc, 0)
	hands := getShopProbeHands(rc.CharacterID, handSz, plays, disc, probeRnds)
	mods := ActiveModifiers(rc)
	out := make([]int, 0, probeRnds)
	roundSum := 0
	for i, h := range hands {
		stepRC := rc
		stepRC.DiscardsLeft = disc
		if (i+1)%plays == 0 {
			stepRC.PlaysLeft = 1
		} else {
			stepRC.PlaysLeft = plays - (i % plays)
		}
		_, bestBD := bestProposedPlay(h, stepRC, cat, mods)
		roundSum += bestBD.TotalScore
		if (i+1)%plays == 0 {
			out = append(out, roundSum)
			roundSum = 0
		}
	}
	cache[key] = out
	return out
}

func shopEvalKey(rc RunContext) string {
	var b strings.Builder
	b.WriteString(rc.CharacterID)
	for _, inf := range rc.Informants {
		b.WriteByte('|')
		b.WriteString(inf.ID)
		b.WriteByte(':')
		b.WriteString(string(inf.Edition))
		b.WriteByte(':')
		b.WriteByte(byte(int(inf.AccChips)))
		b.WriteByte(byte(int(inf.AccIntegrity)))
		b.WriteByte(byte(int(inf.AccXIntegrity * 10)))
	}
	for _, ht := range []HandTypeID{
		HandHighCard, HandOnePair, HandTwoPair, HandThreeOfAKind,
		HandStraight, HandFlush, HandFullHouse, HandFourOfAKind, HandStraightFlush,
	} {
		b.WriteByte('#')
		b.WriteByte(byte(rc.HandLevel(ht)))
	}
	return b.String()
}

func cloneShopRC(rc RunContext) RunContext {
	out := rc
	out.Informants = slices.Clone(rc.Informants)
	out.HandLevels = maps.Clone(rc.HandLevels)
	if out.HandLevels == nil {
		out.HandLevels = map[HandTypeID]int{}
	}
	return out
}

func makeActiveInformantFromOffer(off ShopOffer, spec InformantSpec) ActiveInformant {
	inf := ActiveInformant{ID: off.ItemID, Edition: off.Edition, Fated: off.Fated, PaidCost: off.Price}
	for _, eff := range spec.Effects {
		if eff.Scaling != nil && eff.Scaling.Initial > 0 {
			switch eff.Scaling.Stat {
			case "chips":
				inf.AccChips = eff.Scaling.Initial
			case "integrity":
				inf.AccIntegrity = eff.Scaling.Initial
			case "x_integrity":
				inf.AccXIntegrity = eff.Scaling.Initial
			}
		}
	}
	return inf
}

func informantSellRefund(inf ActiveInformant) (int, bool) {
	if inf.Fated || coreScalingInformants[inf.ID] || inf.ID == "unknown_held" {
		return 0, false
	}
	paid := inf.PaidCost
	if paid <= 0 {
		paid = 4
	}
	return max(paid/2, 1), true
}

func hasAnySellableInformant(infs []ActiveInformant) bool {
	for _, inf := range infs {
		if _, ok := informantSellRefund(inf); ok {
			return true
		}
	}
	return false
}

func isInformantActionable(spec InformantSpec) bool {
	if spec.ID == "silver_growth" {
		return true
	}
	for _, eff := range spec.Effects {
		if eff.Chips != 0 || eff.Integrity != 0 || eff.XIntegrity > 1.0 || eff.Retriggers > 0 ||
			eff.MaxHandSizeDelta != 0 || eff.ExtraDiscards != 0 || eff.ExtraPlays != 0 || eff.Scaling != nil {
			return true
		}
	}
	// Passives handled in ActiveModifiers / applyDynamicInformantFormula.
	switch spec.ID {
	case "alliance", "leniency", "leap", "radiate", "ensemble_cast",
		"accomplice", "credibility_crown", "higher_education", "assassin", "bandit", "wax_seal_collector", "philanthropy":
		return true
	default:
		return false
	}
}

func interestPenaltyES(money, cost int, noInterest bool, mu float64) float64 {
	if noInterest || cost <= 0 {
		return 0
	}
	before := min(money/5, 5)
	after := min(max(money-cost, 0)/5, 5)
	pen := float64(max(before-after, 0)) * mu
	if money >= 25 && money-cost < 25 {
		pen += mu * 1.5
	}
	return pen
}
