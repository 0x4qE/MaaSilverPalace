package scarletgambit

import (
	"cmp"
	"slices"
)

func attachFreeJunkKickers(hand []Card, playIdxs []int, baseBD ScoreBreakdown, rc RunContext, cat *Catalog) []int {
	if len(playIdxs) >= 5 {
		return playIdxs
	}
	used := map[int]bool{}
	for _, idx := range playIdxs {
		used[idx] = true
	}
	var pool []int
	for i, c := range hand {
		if !used[i] && c.Insignia == "" && (c.Edition == "" || c.Edition == EditionNone) {
			pool = append(pool, i)
		}
	}
	slices.SortFunc(pool, func(a, b int) int { return cmp.Compare(hand[a].Rank, hand[b].Rank) })

	cur := slices.Clone(playIdxs)
	for _, cand := range pool {
		if len(cur) >= 5 {
			break
		}
		trial := append(slices.Clone(cur), cand)
		slices.Sort(trial)
		bd := EvaluatePlay(hand, trial, rc, cat)
		if bd.TotalScore >= baseBD.TotalScore && bd.ScalingDelta >= baseBD.ScalingDelta {
			cur = trial
			baseBD = bd
		}
	}
	return cur
}

func remainingDeckEstimate(hand []Card, characterID string) []Card {
	full := StandardDeck(characterID)
	used := make([]bool, len(full))
	for _, h := range hand {
		for i, d := range full {
			if !used[i] && d.Rank == h.Rank && d.Suit == h.Suit {
				used[i] = true
				break
			}
		}
	}
	var rem []Card
	for i, d := range full {
		if !used[i] {
			rem = append(rem, d)
		}
	}
	return rem
}

// proposeRolloutHands generates fast representative play subsets for rollout follow-ups and shop probes.
func proposeRolloutHands(hand []Card, mods HandModifiers) [][]int {
	n := len(hand)
	if n == 0 {
		return nil
	}
	order := make([]int, n)
	for i := range n {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(hand[b].Rank, hand[a].Rank) })

	var out [][]int
	seen := map[[5]int]bool{}
	add := func(sub []int) {
		if len(sub) == 0 || len(sub) > 5 {
			return
		}
		cp := slices.Clone(sub)
		slices.Sort(cp)
		var key [5]int
		for i := range 5 {
			key[i] = -1
		}
		copy(key[:], cp)
		if !seen[key] {
			seen[key] = true
			out = append(out, cp)
		}
	}

	add([]int{order[0]})
	if n >= 5 {
		add(order[:5])
	} else {
		add(order)
	}

	byRank := map[int][]int{}
	bySuit := map[Suit][]int{}
	for _, idx := range order {
		c := hand[idx]
		if c.Rank >= 2 && c.Rank <= 14 {
			byRank[c.Rank] = append(byRank[c.Rank], idx)
		}
		b := mergedSuitBucket(c.Suit, mods.SuitMerge)
		bySuit[b] = append(bySuit[b], idx)
	}

	var pairs [][]int
	for _, grp := range byRank {
		if len(grp) >= 2 {
			pairs = append(pairs, grp)
			add(grp[:2])
			if len(grp) >= 3 {
				add(grp[:3])
			}
			if len(grp) >= 4 {
				add(grp[:4])
			}
		}
	}
	for i := 0; i < len(pairs); i++ {
		for j := i + 1; j < len(pairs); j++ {
			a, b := pairs[i], pairs[j]
			add(unionIndices(a[:2], b[:2]))
			if len(a) >= 3 {
				add(unionIndices(a[:3], b[:2]))
			}
			if len(b) >= 3 {
				add(unionIndices(a[:2], b[:3]))
			}
		}
	}

	reqLen := 5
	if mods.FourCardFlushStraight {
		reqLen = 4
	}
	for _, grp := range bySuit {
		if len(grp) >= reqLen {
			add(grp[:min(len(grp), 5)])
		}
	}

	type rkIdx struct{ r, i int }
	var uniq []rkIdx
	for r, grp := range byRank {
		uniq = append(uniq, rkIdx{r: r, i: grp[0]})
		if r == 14 {
			uniq = append(uniq, rkIdx{r: 1, i: grp[0]})
		}
	}
	slices.SortFunc(uniq, func(a, b rkIdx) int { return cmp.Compare(b.r, a.r) })
	maxSpan := reqLen - 1
	if mods.ShortcutStraight {
		maxSpan = (reqLen - 1) * 2
	}
	for start := 0; start+reqLen <= len(uniq); start++ {
		win := uniq[start : start+reqLen]
		if win[0].r-win[reqLen-1].r <= maxSpan {
			ok := true
			if mods.ShortcutStraight {
				for k := 0; k+1 < reqLen; k++ {
					if win[k].r-win[k+1].r > 2 {
						ok = false
						break
					}
				}
			}
			if ok {
				sub := make([]int, reqLen)
				for k, it := range win {
					sub[k] = it.i
				}
				add(sub)
			}
		}
	}
	return out
}

// keepHighTieBreak preserves pairs and high-value live outs when shedding unscored kickers.
func keepHighTieBreak(hand, deck []Card, chosen rolloutAction, choices []evalPlay) rolloutAction {
	if chosen.kind != ActionPlay || len(chosen.indices) == len(chosen.bd.ScoringIndices) {
		return chosen
	}
	handRanks := map[int]int{}
	for _, c := range hand {
		handRanks[c.Rank]++
	}
	deckOuts := map[int]int{}
	for _, c := range deck {
		deckOuts[c.Rank]++
	}
	penalty := func(idxs []int, scoringLocal []int) (float64, bool) {
		scored := map[int]bool{}
		for _, si := range scoringLocal {
			if si >= 0 && si < len(idxs) {
				scored[idxs[si]] = true
			}
		}
		var cost float64
		for _, idx := range idxs {
			if scored[idx] {
				continue
			}
			c := hand[idx]
			if handRanks[c.Rank] > 1 {
				return 0, false
			}
			cost += c.BaseChips() * float64(max(deckOuts[c.Rank], 1))
			if c.Insignia != "" || (c.Edition != "" && c.Edition != EditionNone) {
				cost += 80
			}
		}
		return cost, true
	}

	bestCost, ok := penalty(chosen.indices, chosen.bd.ScoringIndices)
	if !ok {
		bestCost = 1e9
	}
	out := chosen
	for _, alt := range choices {
		if alt.bd.TotalScore < chosen.bd.TotalScore {
			break
		}
		if alt.bd.TotalScore != chosen.bd.TotalScore || alt.bd.HandType != chosen.bd.HandType ||
			len(alt.indices) != len(chosen.indices) || len(alt.bd.ScoringIndices) != len(chosen.bd.ScoringIndices) {
			continue
		}
		if altCost, altOK := penalty(alt.indices, alt.bd.ScoringIndices); altOK && altCost < bestCost {
			bestCost = altCost
			out.indices = alt.indices
			out.bd = alt.bd
		}
	}
	return out
}
