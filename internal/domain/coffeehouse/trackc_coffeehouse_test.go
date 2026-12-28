package coffeehouse

import "testing"

func TestShouldSkipCoffeeEntry_SpendRemaining52Balance2Cost(t *testing.T) {
	params := SessionParams{
		Mode:           ModePeak,
		SpendRemaining: true,
		ClaimRewards:   true,
		FreeTimeRefill: "schedule_item", // spend_remaining MUST force allowRefill = false
	}

	// Balance 52, cost 2 -> allowed to start run.
	if skip, reason := ShouldSkipCoffeeEntry(params, 52, 2, true, true, false); skip {
		t.Fatalf("expected balance 52 >= cost 2 to start in spend_remaining mode, got skip=%v reason=%q", skip, reason)
	}

	// Balance 2, cost 2 -> final run allowed.
	if skip, reason := ShouldSkipCoffeeEntry(params, 2, 2, true, true, false); skip {
		t.Fatalf("expected balance 2 >= cost 2 to start final run, got skip=%v reason=%q", skip, reason)
	}

	// Balance 1, cost 2 -> MUST stop (not refill) even though FreeTimeRefill == "schedule_item".
	skip, reason := ShouldSkipCoffeeEntry(params, 1, 2, true, true, false)
	if !skip || reason != "insufficient_freetime" {
		t.Fatalf("expected spend_remaining to disable refill and skip at balance 1 < cost 2, got skip=%v reason=%q", skip, reason)
	}
}
