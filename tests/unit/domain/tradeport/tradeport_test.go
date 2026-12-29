package tradeport_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/tradeport"
)

func TestTradePortParsingAndReserveBudget(t *testing.T) {
	lay, err := tradeport.LoadLayout(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatal(err)
	}

	if v, ok := tradeport.ParsePositiveInt("512,376"); !ok || v != 512376 {
		t.Fatalf("ParsePositiveInt(512,376) = %d, %v", v, ok)
	}
	if rem, ok := tradeport.ParseStockRemaining("限购:18/20"); !ok || rem != 18 {
		t.Fatalf("ParseStockRemaining(限购:18/20) = %d, %v", rem, ok)
	}
	if rem, ok := tradeport.ParseStockRemaining("限购:0/20"); !ok || rem != 0 {
		t.Fatalf("ParseStockRemaining(限购:0/20) = %d, %v", rem, ok)
	}

	if !tradeport.CanAffordWithinReserve(512376, 4000, 100000) {
		t.Fatal("expected 512376 - 4000 >= 100000 to be affordable")
	}
	if tradeport.CanAffordWithinReserve(102000, 4000, 100000) {
		t.Fatal("expected 102000 - 4000 < 100000 to be rejected by reserve guard")
	}
	if tradeport.CanAffordWithinReserve(100000, 0, 0) {
		t.Fatal("expected zero cost to be rejected")
	}

	kws := tradeport.CollectWhitelistKeywords(lay, []string{"reactor_crystals", "keys", "gifts"})
	if len(kws) == 0 {
		t.Fatal("expected non-empty whitelist keywords")
	}
	foundGift := slices.Contains(kws, "永生花束")
	if !foundGift {
		t.Fatalf("expected live gift keyword 永生花束 in whitelist, got %v", kws)
	}
	if _, ok := lay.ROIs["silver_balance_modal"]; !ok {
		t.Fatal("expected silver_balance_modal ROI in tradeport layout")
	}
}
