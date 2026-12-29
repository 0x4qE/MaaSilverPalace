package scarletgambit

import (
	"cmp"
	"slices"
)

type ActionKind string

const (
	ActionPlay    ActionKind = "play"
	ActionDiscard ActionKind = "discard"
)

type TurnDecision struct {
	Kind      ActionKind     `json:"kind"`
	Indices   []int          `json:"indices"`
	Breakdown ScoreBreakdown `json:"breakdown"`
	Expected  float64        `json:"expected_value"`
	Reason    string         `json:"reason"`
}

// ChooseBestTurnAction evaluates all play subsets and full-round paired CRN multi-play
// rollouts to decide whether to play immediately or dig for higher win probability / economy.
func ChooseBestTurnAction(hand []Card, rc RunContext, cat *Catalog) TurnDecision {
	return chooseTurnActionES(hand, rc, cat)
}

// EnumeratePlaySubsets 枚举当前手牌所有合法出牌子集（按手牌索引升序）。
func EnumeratePlaySubsets(hand []Card) [][]int {
	n := len(hand)
	maxPick := min(n, 5)
	if n <= 8 {
		var out [][]int
		var cur []int
		var dfs func(start, k int)
		dfs = func(start, k int) {
			if len(cur) == k {
				out = append(out, slices.Clone(cur))
				return
			}
			for i := start; i <= n-(k-len(cur)); i++ {
				cur = append(cur, i)
				dfs(i+1, k)
				cur = cur[:len(cur)-1]
			}
		}
		for k := 1; k <= maxPick; k++ {
			dfs(0, k)
		}
		return out
	}

	// Canonical subset generator for Argos / expanded hands (n >= 9):
	// singles, pairs/trips/quads, two-pair, full houses, straights, flushes, straight flushes, top-5.
	var out [][]int
	seen := map[[5]int]bool{}
	addSub := func(sub []int) {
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

	for i := range n {
		addSub([]int{i})
	}
	byRank := map[int][]int{}
	bySuit := map[Suit][]int{}
	order := make([]int, n)
	for i, c := range hand {
		byRank[c.Rank] = append(byRank[c.Rank], i)
		bySuit[c.Suit] = append(bySuit[c.Suit], i)
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(hand[b].Rank, hand[a].Rank) })
	if len(order) >= 5 {
		addSub(order[:5])
	}
	var pairs, trips [][]int
	for _, grp := range byRank {
		for k := 2; k <= min(len(grp), 5); k++ {
			addSub(grp[:k])
		}
		if len(grp) >= 2 {
			pairs = append(pairs, grp[:2])
		}
		if len(grp) >= 3 {
			trips = append(trips, grp[:3])
		}
	}
	for i := 0; i < len(pairs); i++ {
		for j := i + 1; j < len(pairs); j++ {
			addSub(unionIndices(pairs[i], pairs[j]))
		}
	}
	for _, tr := range trips {
		trRank := hand[tr[0]].Rank
		for _, pr := range pairs {
			if hand[pr[0]].Rank != trRank {
				addSub(unionIndices(tr, pr))
			}
		}
	}
	// Straights (5-card windows, including A-2-3-4-5 wheel).
	rankBest := map[int]int{}
	for r, grp := range byRank {
		rankBest[r] = grp[0]
		if r == 14 {
			rankBest[1] = grp[0]
		}
	}
	for start := 1; start <= 10; start++ {
		var seq []int
		for r := start; r < start+5; r++ {
			if idx, ok := rankBest[r]; ok {
				seq = append(seq, idx)
			}
		}
		if len(seq) == 5 {
			addSub(seq)
		}
	}
	// Flushes and Straight Flushes.
	for _, sGrp := range bySuit {
		if len(sGrp) >= 4 {
			slices.SortFunc(sGrp, func(a, b int) int { return cmp.Compare(hand[b].Rank, hand[a].Rank) })
			if len(sGrp) >= 5 {
				addSub(sGrp[:5])
			} else {
				addSub(sGrp[:4])
			}
			sByRank := map[int]int{}
			for _, idx := range sGrp {
				sByRank[hand[idx].Rank] = idx
				if hand[idx].Rank == 14 {
					sByRank[1] = idx
				}
			}
			for start := 1; start <= 10; start++ {
				var sf []int
				for r := start; r < start+5; r++ {
					if idx, ok := sByRank[r]; ok {
						sf = append(sf, idx)
					}
				}
				if len(sf) == 5 {
					addSub(sf)
				}
			}
		}
	}
	return out
}

func generateDiscardCandidates(hand []Card, bestPlay []int, rc RunContext, cat *Catalog) [][]int {
	n := len(hand)
	var cands [][]int
	seen := map[[5]int]bool{}
	addCand := func(disc []int) {
		if len(disc) == 0 {
			return
		}
		cp := slices.Clone(disc)
		if len(cp) > 5 {
			slices.SortFunc(cp, func(a, b int) int { return cmp.Compare(hand[a].Rank, hand[b].Rank) })
			cp = cp[:5]
		}
		slices.Sort(cp)
		var key [5]int
		for i := range 5 {
			key[i] = -1
		}
		copy(key[:], cp)
		if !seen[key] {
			seen[key] = true
			cands = append(cands, cp)
		}
	}
	keepToDiscard := func(keep map[int]bool) {
		var disc []int
		for i := range n {
			if !keep[i] {
				disc = append(disc, i)
			}
		}
		addCand(disc)
	}

	playKeep := map[int]bool{}
	for _, idx := range bestPlay {
		playKeep[idx] = true
	}
	keepToDiscard(playKeep)

	addSuitDrawDiscards(hand, rc, keepToDiscard)
	addStraightDrawDiscards(hand, keepToDiscard)
	addRankGroupDiscards(hand, keepToDiscard)
	addSynergyKeepDiscards(hand, rc, cat, keepToDiscard)
	addWeakestDumpDiscards(hand, addCand)
	return cands
}

func addSuitDrawDiscards(hand []Card, rc RunContext, keepToDiscard func(map[int]bool)) {
	suitMerged := ActiveModifiers(rc).SuitMerge
	bySuit := map[Suit][]int{}
	for i, c := range hand {
		bucket := mergedSuitBucket(c.Suit, suitMerged)
		bySuit[bucket] = append(bySuit[bucket], i)
	}
	for _, idxs := range bySuit {
		if len(idxs) >= 3 && len(idxs) <= 4 {
			keep := map[int]bool{}
			for _, idx := range idxs {
				keep[idx] = true
			}
			keepToDiscard(keep)
		}
	}
}

func addStraightDrawDiscards(hand []Card, keepToDiscard func(map[int]bool)) {
	rankIdx := map[int]int{}
	for i, c := range hand {
		if c.Rank < 2 || c.Rank > 14 {
			continue
		}
		if _, exists := rankIdx[c.Rank]; !exists {
			rankIdx[c.Rank] = i
		}
		if c.Rank == 14 {
			if _, exists := rankIdx[1]; !exists {
				rankIdx[1] = i
			}
		}
	}
	for start := 1; start <= 10; start++ {
		var win []int
		for r := start; r < start+5; r++ {
			if idx, ok := rankIdx[r]; ok {
				win = append(win, idx)
			}
		}
		if len(win) == 4 {
			keep := map[int]bool{}
			for _, idx := range win {
				keep[idx] = true
			}
			keepToDiscard(keep)
		}
	}
}

func addRankGroupDiscards(hand []Card, keepToDiscard func(map[int]bool)) {
	byRank := map[int][]int{}
	for i, c := range hand {
		byRank[c.Rank] = append(byRank[c.Rank], i)
	}
	bestPairRank := -1
	for r, grp := range byRank {
		if len(grp) >= 3 {
			keep := map[int]bool{}
			for _, idx := range grp {
				keep[idx] = true
			}
			keepToDiscard(keep)
		} else if len(grp) == 2 && r > bestPairRank {
			bestPairRank = r
		}
	}
	if bestPairRank > 0 {
		keep := map[int]bool{}
		for _, idx := range byRank[bestPairRank] {
			keep[idx] = true
		}
		keepToDiscard(keep)
	}
}

func addSynergyKeepDiscards(hand []Card, rc RunContext, cat *Catalog, keepToDiscard func(map[int]bool)) {
	bp := analyzeBuildProfile(rc, cat)
	synKeep := map[int]bool{}
	for i, c := range hand {
		if c.Insignia != "" || (c.Edition != "" && c.Edition != EditionNone) {
			synKeep[i] = true
			continue
		}
		if (bp.tags["face_cards"] > 0 && c.IsFace()) ||
			(bp.tags["odd_ranks"] > 0 && rankMatchesToken(c.Rank, "odd", false)) ||
			(bp.tags["even_ranks"] > 0 && rankMatchesToken(c.Rank, "even", false)) {
			synKeep[i] = true
		}
	}
	if len(synKeep) >= 2 && len(synKeep) < len(hand) {
		keepToDiscard(synKeep)
	}
}

func addWeakestDumpDiscards(hand []Card, addCand func([]int)) {
	n := len(hand)
	order := make([]int, n)
	for i := range n {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		va := hand[a].BaseChips()
		if hand[a].Insignia != "" || hand[a].Edition != "" {
			va += 30
		}
		vb := hand[b].BaseChips()
		if hand[b].Insignia != "" || hand[b].Edition != "" {
			vb += 30
		}
		return cmp.Compare(va, vb)
	})
	for _, k := range []int{3, 4, 5} {
		if n >= k {
			addCand(order[:k])
		}
	}
}
