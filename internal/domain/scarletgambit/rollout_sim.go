package scarletgambit

import (
	"cmp"
	"slices"
)

func simulateActionToRoundEnd(
	startHand, deck []Card,
	first rolloutAction,
	rc RunContext,
	cat *Catalog,
	mods HandModifiers,
	needed int,
	hasTwin, hasSat bool,
) (won bool, savedPlays int, keptAsc bool, growth int, totalPts int) {
	hand := slices.Clone(startHand)
	p := max(rc.PlaysLeft, 1)
	d := max(rc.DiscardsLeft, 0)
	rest := needed
	offset := 0
	twinGains, satGains := 0, 0

	kind := first.kind
	idxs := first.indices
	bd := first.bd

	for {
		if kind == ActionPlay {
			rest -= bd.TotalScore
			totalPts += bd.TotalScore
			p--
			if hasTwin && isPairHandType(bd.HandType) {
				twinGains++
				growth++
			}
			if hasSat && len(bd.ScoringIndices) == 5 {
				satGains++
				growth++
			}
			if rest <= 0 {
				return true, p, d >= 3, growth, totalPts
			}
			if p <= 0 {
				return false, 0, false, growth, totalPts
			}
		} else {
			d--
		}

		// Remove played/discarded indices and draw replacements from the paired deck.
		used := make([]bool, len(hand))
		for _, idx := range idxs {
			if idx >= 0 && idx < len(hand) {
				used[idx] = true
			}
		}
		nextHand := make([]Card, 0, len(hand))
		for i, c := range hand {
			if !used[i] {
				nextHand = append(nextHand, c)
			}
		}
		drawN := min(len(idxs), len(deck)-offset)
		if drawN > 0 {
			nextHand = append(nextHand, deck[offset:offset+drawN]...)
			offset += drawN
		}
		hand = nextHand
		if len(hand) == 0 {
			return false, 0, false, growth, totalPts
		}

		stepRC := cloneRCWithGrowth(rc, twinGains, satGains, p == 1)
		stepRC.PlaysLeft = p
		stepRC.DiscardsLeft = d

		// Fast follow-up policy over representative proposals.
		bestSub, bestBD := bestProposedPlay(hand, stepRC, cat, mods)
		if bestBD.TotalScore < rest && d > 0 && (p == 1 || float64(bestBD.TotalScore*p) < float64(rest)*0.85) {
			kind = ActionDiscard
			idxs = fastFollowupDiscard(hand, bestSub, bestBD, mods)
			if len(idxs) == 0 {
				kind = ActionPlay
				idxs = bestSub
				bd = bestBD
			}
		} else {
			kind = ActionPlay
			idxs = bestSub
			bd = bestBD
		}
	}
}

func bestProposedPlay(hand []Card, rc RunContext, cat *Catalog, mods HandModifiers) ([]int, ScoreBreakdown) {
	props := proposeRolloutHands(hand, mods)
	var bestIdx []int
	var bestBD ScoreBreakdown
	bestBD.TotalScore = -1
	for _, sub := range props {
		bd := EvaluatePlay(hand, sub, rc, cat)
		if bd.TotalScore > bestBD.TotalScore {
			bestBD = bd
			bestIdx = sub
		}
	}
	if len(bestIdx) == 0 && len(hand) > 0 {
		bestIdx = []int{0}
		bestBD = EvaluatePlay(hand, bestIdx, rc, cat)
	}
	return bestIdx, bestBD
}

func fastFollowupDiscard(hand []Card, bestSub []int, bestBD ScoreBreakdown, mods HandModifiers) []int {
	keep := map[int]bool{}
	// Prefer chasing a 4-card flush if no 4+ card core yet.
	bySuit := map[Suit][]int{}
	for i, c := range hand {
		b := mergedSuitBucket(c.Suit, mods.SuitMerge)
		bySuit[b] = append(bySuit[b], i)
	}
	bestSuit := []int(nil)
	for _, grp := range bySuit {
		if len(grp) > len(bestSuit) {
			bestSuit = grp
		}
	}
	if len(bestSuit) == 4 && len(bestBD.ScoringIndices) < 4 {
		for _, idx := range bestSuit {
			keep[idx] = true
		}
	} else {
		for _, si := range bestBD.ScoringIndices {
			if si >= 0 && si < len(bestSub) {
				keep[bestSub[si]] = true
			}
		}
	}
	var drop []int
	for i := range hand {
		if !keep[i] {
			drop = append(drop, i)
		}
	}
	if len(drop) > 5 {
		slices.SortFunc(drop, func(a, b int) int { return cmp.Compare(hand[a].Rank, hand[b].Rank) })
		drop = drop[:5]
	}
	return drop
}

func coinValueForRollout(money, roundsLeft int, noInterest bool) float64 {
	if roundsLeft <= 0 {
		return 0
	}
	v := 0.04 * min(1.0, float64(roundsLeft)/6.0)
	if noInterest {
		return v * 0.7
	}
	if money < 25 {
		bonus := 0.2
		if (money+1)%5 == 0 {
			bonus = 0.5
		}
		return v * (1.0 + bonus*min(float64(roundsLeft), 4.0)/4.0)
	}
	return 0 // at/above 25 interest cap: prioritize winning safely over chasing extra coins
}

func cloneRCWithGrowth(rc RunContext, twinGains, satGains int, lastPlay bool) RunContext {
	out := rc
	if lastPlay {
		out.PlaysLeft = 1
	}
	if twinGains == 0 && satGains == 0 {
		return out
	}
	infs := slices.Clone(rc.Informants)
	for i := range infs {
		switch infs[i].ID {
		case "twin_crown":
			infs[i].AccIntegrity += float64(8 * twinGains)
		case "saturated_set":
			infs[i].AccIntegrity += float64(4 * satGains)
		}
	}
	out.Informants = infs
	return out
}

func isPairHandType(ht HandTypeID) bool {
	switch ht {
	case HandOnePair, HandTwoPair, HandThreeOfAKind, HandFullHouse, HandFourOfAKind:
		return true
	default:
		return false
	}
}

func disjointInts(a, b []int) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return false
		}
	}
	return true
}

func leftoverKey(n int, played []int) [12]int {
	used := map[int]bool{}
	for _, idx := range played {
		used[idx] = true
	}
	var key [12]int
	for i := range key {
		key[i] = -1
	}
	pos := 0
	for i := 0; i < n && pos < len(key); i++ {
		if !used[i] {
			key[pos] = i
			pos++
		}
	}
	return key
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
