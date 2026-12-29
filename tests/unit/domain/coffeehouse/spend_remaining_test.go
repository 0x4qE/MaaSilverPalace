package coffeehouse_test

import (
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/coffeehouse"
)

func TestShouldSkipCoffeeEntry_SpendRemaining52Balance2Cost(t *testing.T) {
	params := coffeehouse.SessionParams{
		Mode:           coffeehouse.ModePeak,
		SpendRemaining: true,
		ClaimRewards:   true,
		FreeTimeRefill: "schedule_item", // spend_remaining 模式必须强制禁止自动补体
	}

	// 余额 52、单局消耗 2 -> 允许开局。
	if skip, reason := coffeehouse.ShouldSkipCoffeeEntry(params, 52, 2, true, true, false); skip {
		t.Fatalf("expected balance 52 >= cost 2 to start in spend_remaining mode, got skip=%v reason=%q", skip, reason)
	}

	// 余额 2、单局消耗 2 -> 允许最后一局。
	if skip, reason := coffeehouse.ShouldSkipCoffeeEntry(params, 2, 2, true, true, false); skip {
		t.Fatalf("expected balance 2 >= cost 2 to start final run, got skip=%v reason=%q", skip, reason)
	}

	// 余额 1、单局消耗 2 -> 即使配置了 schedule_item 也必须停止而非触发补体。
	skip, reason := coffeehouse.ShouldSkipCoffeeEntry(params, 1, 2, true, true, false)
	if !skip || reason != "insufficient_freetime" {
		t.Fatalf("expected spend_remaining to disable refill and skip at balance 1 < cost 2, got skip=%v reason=%q", skip, reason)
	}
}
