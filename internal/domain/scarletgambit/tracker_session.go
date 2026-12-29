package scarletgambit

import (
	"maps"
	"slices"
)

func (rt *RuntimeTracker) SyncShopSlots(occupied, maxSlots int) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if maxSlots >= 4 && maxSlots <= 9 {
		rt.maxInformants = maxSlots
	}
	// If screen shows more informants than tracked (e.g., mid-run start or missed confirmation),
	// pad with fated placeholders so the planner never tries to buy into a full board.
	for occupied > len(rt.informants) && len(rt.informants) < max(maxSlots, 6) {
		rt.informants = append(rt.informants, ActiveInformant{ID: "unknown_held", Fated: true})
	}
}

// SyncBoardContext enriches a fresh board RunContext with tracked informants, hand levels,
// wax seals, total rounds, and exact remaining deck for the current round.
func (rt *RuntimeTracker) SyncBoardContext(rc *RunContext, hand []Card, cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	if rc.RoundNum == 1 && rt.roundNum > 1 {
		rt.resetRunLocked(cat)
	}
	if rc.RoundNum > 0 {
		rt.roundNum = rc.RoundNum
	}
	if rc.TotalRounds > 0 {
		rt.totalRounds = rc.TotalRounds
	} else if rt.totalRounds <= 0 {
		activeDiff := rt.cfg.Difficulty
		if rt.cfg.ProgressionMode != ProgressionSingle && rt.currentDifficulty > 0 {
			activeDiff = rt.currentDifficulty
		}
		rt.totalRounds = totalRoundsForDifficulty(activeDiff, cat)
	}
	if rt.cfg.ProgressionMode == ProgressionSingle && rt.cfg.Character != "" && rt.cfg.Character != "auto" {
		rt.characterID = rt.cfg.Character
	}
	if rt.deckRound != rt.roundNum || len(rt.remainingDeck) == 0 {
		rt.deckRound = rt.roundNum
		rt.playsInRound = 0
		rt.remainingDeck = StandardDeck(rt.characterID)
		if rc.PlaysLeft > rt.maxPlays {
			rt.maxPlays = rc.PlaysLeft
		}
		if rc.DiscardsLeft > rt.maxDiscards {
			rt.maxDiscards = rc.DiscardsLeft
		}
		if len(hand) >= 5 {
			bonusHand := 0
			for _, inf := range rt.informants {
				if cat != nil {
					if spec, ok := cat.Informants[inf.ID]; ok {
						for _, e := range spec.Effects {
							bonusHand += e.MaxHandSizeDelta
						}
					}
				}
			}
			rt.baseHandSize = max(len(hand)-bonusHand, 5)
		}
	}
	if rc.RoundNum > 0 && rc.TargetScore >= 100 {
		if rt.observedTargets == nil {
			rt.observedTargets = map[int]int{}
		}
		rt.observedTargets[rc.RoundNum] = rc.TargetScore
	}

	rc.CharacterID = rt.characterID
	rc.TotalRounds = rt.totalRounds
	rc.MaxInformants = rt.maxInformants
	rc.MaxPlays = rt.maxPlays
	rc.MaxDiscards = rt.maxDiscards
	rc.BaseHandSize = rt.baseHandSize
	rc.ObservedTargets = maps.Clone(rt.observedTargets)
	rc.Informants = slices.Clone(rt.informants)
	rc.HandLevels = maps.Clone(rt.handLevels)
	rc.HandPlayCounts = maps.Clone(rt.handPlayCounts)
	rc.WaxSeals = slices.Clone(rt.waxSeals)
	rc.RemainingDeck = removeCardsFromPool(rt.remainingDeck, hand)
	rc.DestroyedCards = rt.destroyedCards
	rc.AddedCards = rt.addedCards
	rc.WaxSealsUsed = rt.waxSealsUsed
}

// BuildShopContext returns a complete RunContext for shop decisions with real round/build state.
func (rt *RuntimeTracker) BuildShopContext(insiderInfo int, cat *Catalog) RunContext {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	total := rt.totalRounds
	if total <= 0 {
		total = totalRoundsForDifficulty(rt.cfg.Difficulty, cat)
	}
	return RunContext{
		CharacterID:     rt.characterID,
		RoundNum:        max(rt.roundNum, 1),
		TotalRounds:     total,
		InsiderInfo:     insiderInfo,
		MaxInformants:   rt.maxInformants,
		MaxPlays:        rt.maxPlays,
		MaxDiscards:     rt.maxDiscards,
		BaseHandSize:    rt.baseHandSize,
		ObservedTargets: maps.Clone(rt.observedTargets),
		Informants:      slices.Clone(rt.informants),
		HandLevels:      maps.Clone(rt.handLevels),
		HandPlayCounts:  maps.Clone(rt.handPlayCounts),
		WaxSeals:        slices.Clone(rt.waxSeals),
		DestroyedCards:  rt.destroyedCards,
		AddedCards:      rt.addedCards,
		WaxSealsUsed:    rt.waxSealsUsed,
	}
}

func informantScalingDelta(cat *Catalog, id string) (string, float64) {
	if cat == nil {
		return "", 0
	}
	spec, ok := cat.Informants[id]
	if !ok {
		return "", 0
	}
	for _, eff := range spec.Effects {
		if eff.Scaling != nil && eff.Scaling.Delta > 0 {
			return eff.Scaling.Stat, eff.Scaling.Delta
		}
	}
	return "", 0
}

func applyTrackedDelta(inf *ActiveInformant, stat string, amount float64) {
	if amount <= 0 {
		return
	}
	switch stat {
	case "chips":
		inf.AccChips += amount
	case "integrity":
		inf.AccIntegrity += amount
	case "x_integrity":
		if inf.AccXIntegrity < 1.0 {
			inf.AccXIntegrity = 1.0
		}
		inf.AccXIntegrity += amount
	}
}

func (rt *RuntimeTracker) RecordPlay(hand []Card, playedIdxs []int, bd ScoreBreakdown, rc RunContext, cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	played := make([]Card, 0, len(playedIdxs))
	for _, idx := range playedIdxs {
		if idx >= 0 && idx < len(hand) {
			played = append(played, hand[idx])
		}
	}
	rt.remainingDeck = removeCardsFromPool(rt.remainingDeck, played)
	rt.playsInRound++
	if rt.handPlayCounts == nil {
		rt.handPlayCounts = map[HandTypeID]int{}
	}
	rt.handPlayCounts[bd.HandType]++

	classified := ClassifyHand(played, cat, ActiveModifiers(rc))
	nonScoring := max(len(played)-len(classified.ScoringIndices), 0)
	isLethal := rc.RemainingNeeded() > 0 && bd.TotalScore >= rc.RemainingNeeded()

	for i := range rt.informants {
		inf := &rt.informants[i]
		stat, delta := informantScalingDelta(cat, inf.ID)
		switch inf.ID {
		case "twin_crown":
			if classified.Included[HandOnePair] {
				applyTrackedDelta(inf, stat, delta)
			}
		case "saturated_set":
			if len(classified.ScoringIndices) == 5 {
				applyTrackedDelta(inf, stat, delta)
			}
		case "solitary_crown":
			if nonScoring > 0 {
				applyTrackedDelta(inf, stat, delta*float64(nonScoring))
			}
		case "stable_structure":
			if nonScoring == 2 {
				applyTrackedDelta(inf, stat, delta)
			}
		case "rhythm_crown":
			if classified.Included[HandStraight] {
				applyTrackedDelta(inf, stat, delta)
			}
		case "win_over":
			if classified.Included[HandStraight] && hasThreeSameSuit(played, ActiveModifiers(rc).SuitMerge) {
				applyTrackedDelta(inf, stat, delta)
			}
		case "favoritism_crown":
			if bd.HandType == HandTwoPair && rt.handPlayCounts[HandTwoPair]%(2+2) == 0 {
				rt.handLevels[HandTwoPair] = max(rt.handLevels[HandTwoPair], 1) + 1
			}
		case "double_dealer":
			if rt.playsInRound == 1 && isLethal {
				applyTrackedDelta(inf, stat, delta)
			}
		case "asceticism":
			if isLethal && rc.DiscardsLeft > 2 {
				applyTrackedDelta(inf, stat, delta)
			}
		}
	}
}

func (rt *RuntimeTracker) RecordDiscard(hand []Card, discardIdxs []int, rc RunContext, cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	disc := make([]Card, 0, len(discardIdxs))
	faceDisc := 0
	allFace := ActiveModifiers(rc).AllCardsAreFace
	for _, idx := range discardIdxs {
		if idx >= 0 && idx < len(hand) {
			disc = append(disc, hand[idx])
			if allFace || hand[idx].IsFace() {
				faceDisc++
			}
		}
	}
	rt.remainingDeck = removeCardsFromPool(rt.remainingDeck, disc)
	if faceDisc > 0 {
		for i := range rt.informants {
			if rt.informants[i].ID == "betrayer" {
				stat, delta := informantScalingDelta(cat, "betrayer")
				applyTrackedDelta(&rt.informants[i], stat, delta*float64(faceDisc))
			}
		}
	}
}

func (rt *RuntimeTracker) RecordShopPurchase(off ShopOffer, cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if off.ItemID == "" {
		return
	}
	switch off.Kind {
	case "informant":
		for _, inf := range rt.informants {
			if inf.ID == off.ItemID {
				return
			}
		}
		initInf := ActiveInformant{ID: off.ItemID, Edition: off.Edition, Fated: off.Fated, PaidCost: off.Price}
		if spec, ok := cat.Informants[off.ItemID]; ok {
			for _, eff := range spec.Effects {
				if eff.Scaling != nil && eff.Scaling.Initial > 0 {
					switch eff.Scaling.Stat {
					case "chips":
						initInf.AccChips = eff.Scaling.Initial
					case "integrity":
						initInf.AccIntegrity = eff.Scaling.Initial
					case "x_integrity":
						initInf.AccXIntegrity = eff.Scaling.Initial
					}
				}
			}
		}
		rt.informants = append(rt.informants, initInf)
	case "drink":
		if spec, ok := cat.Drinks[off.ItemID]; ok && spec.TargetHandType != "" {
			cur := max(rt.handLevels[spec.TargetHandType], 1)
			rt.handLevels[spec.TargetHandType] = cur + 1
		}
	case "wax_seal":
		rt.waxSeals = append(rt.waxSeals, off.ItemID)
	}
}

func (rt *RuntimeTracker) RemoveInformantAt(idx int) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if idx >= 0 && idx < len(rt.informants) {
		rt.informants = append(rt.informants[:idx], rt.informants[idx+1:]...)
	}
}

func (rt *RuntimeTracker) FirstWaxSeal() (string, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.waxSeals) == 0 {
		return "", false
	}
	return rt.waxSeals[0], true
}

func (rt *RuntimeTracker) RecordWaxSealUsed(spec WaxSealSpec, targets []Card, cat *Catalog) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.waxSeals) > 0 {
		rt.waxSeals = rt.waxSeals[1:]
	}
	rt.waxSealsUsed++
	if spec.EffectKind == "destroy_cards" {
		rt.destroyedCards += len(targets)
		rt.remainingDeck = removeCardsFromPool(rt.remainingDeck, targets)
		faceDestroyed := 0
		for _, c := range targets {
			if c.IsFace() {
				faceDestroyed++
			}
		}
		if faceDestroyed > 0 {
			stat, delta := informantScalingDelta(cat, "mole")
			for i := range rt.informants {
				if rt.informants[i].ID == "mole" {
					applyTrackedDelta(&rt.informants[i], stat, delta*float64(faceDestroyed))
				}
			}
		}
	}
}

func (rt *RuntimeTracker) RecordShopBuyAttempt(slot, insiderInfo int) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if slot == rt.lastShopSlot && insiderInfo == rt.lastShopInfo {
		rt.lastShopAttempts++
		if rt.lastShopAttempts >= 2 {
			rt.shopBlacklist[slot] = true
			return false
		}
		return true
	}
	rt.lastShopSlot = slot
	rt.lastShopInfo = insiderInfo
	rt.lastShopAttempts = 1
	return true
}

func (rt *RuntimeTracker) IsShopSlotBlocked(slot int) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.shopBlacklist[slot]
}

func (rt *RuntimeTracker) Snapshot() (SessionConfig, int, int) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.cfg, rt.runsCompleted, rt.rerollsInShop
}

func (rt *RuntimeTracker) MarkRunActive() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.runCounted = false
	rt.progressionCounted = false
}

func (rt *RuntimeTracker) IncrementRunOnce() int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.runCounted {
		rt.runsCompleted++
		rt.runCounted = true
		rt.rerollsInShop = 0
	}
	return rt.runsCompleted
}

// RecordShopReroll 在商店刷新后清空旧槽位购买黑名单并递增当前商店刷新计数。
func (rt *RuntimeTracker) RecordShopReroll() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.rerollsInShop++
	rt.lastShopSlot = -1
	rt.lastShopAttempts = 0
	rt.shopBlacklist = map[int]bool{}
}

func (rt *RuntimeTracker) ResetShopRerolls() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.rerollsInShop = 0
	rt.lastShopSlot = -1
	rt.lastShopAttempts = 0
	rt.shopBlacklist = map[int]bool{}
}

func removeCardsFromPool(pool, used []Card) []Card {
	if len(pool) == 0 || len(used) == 0 {
		return slices.Clone(pool)
	}
	removed := make([]bool, len(pool))
	for _, u := range used {
		for i, c := range pool {
			if !removed[i] && c.Rank == u.Rank && c.Suit == u.Suit {
				removed[i] = true
				break
			}
		}
	}
	out := make([]Card, 0, len(pool))
	for i, c := range pool {
		if !removed[i] {
			out = append(out, c)
		}
	}
	return out
}
