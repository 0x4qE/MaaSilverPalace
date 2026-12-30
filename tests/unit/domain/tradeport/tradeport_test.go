package tradeport_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/tradeport"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestTradePortParsingAndReserveBudget(t *testing.T) {
	lay, err := tradeport.LoadLayout(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatal(err)
	}

	if v, ok := tradeport.ParsePositiveInt("813,500"); !ok || v != 813500 {
		t.Fatalf("ParsePositiveInt(813,500) = %d, %v", v, ok)
	}
	if rem, ok := tradeport.ParseStockRemaining("限购:12/12"); !ok || rem != 12 {
		t.Fatalf("ParseStockRemaining(限购:12/12) = %d, %v", rem, ok)
	}
	if rem, ok := tradeport.ParseStockRemaining("限购:0/150"); !ok || rem != 0 {
		t.Fatalf("ParseStockRemaining(限购:0/150) = %d, %v", rem, ok)
	}
	if !tradeport.CanAffordWithinReserve(813500, 100000, 100000) {
		t.Fatal("expected 813500 - 100000 >= 100000 to be affordable")
	}
	if tradeport.CanAffordWithinReserve(102000, 4000, 100000) {
		t.Fatal("expected 102000 - 4000 < 100000 to be rejected by reserve guard")
	}
	if tradeport.CanAffordWithinReserve(100000, 0, 0) {
		t.Fatal("expected zero cost to be rejected")
	}

	kws := tradeport.CollectWhitelistKeywords(lay, []string{"reactor_crystals", "keys", "elixirs", "gifts"})
	if !slices.Contains(kws, "永生花束") || !slices.Contains(kws, "孪生银河") || !slices.Contains(kws, "精馏高温原液") {
		t.Fatalf("expected live item keywords in whitelist, got %v", kws)
	}
	if _, ok := lay.ROIs["silver_balance_modal"]; !ok {
		t.Fatal("expected silver_balance_modal ROI in tradeport layout")
	}
}

func TestTradePortCreditStorePriorityAndDualBudget(t *testing.T) {
	buyFirst := tradeport.ParseKeywordList("孪生银河，启迪的金钥匙; 洞彻的银钥匙\n初识的铜钥匙")
	blacklist := tradeport.ParseKeywordList("小红帽之谜, 启迪的金钥匙")
	allowed := []string{"钥匙", "原液"}

	// 黑名单优先于 buy_first 与允许类别。
	if _, ok := tradeport.ItemPriority("启迪的金钥匙", buyFirst, allowed, blacklist); ok {
		t.Fatal("blacklist must override buy_first")
	}
	if _, ok := tradeport.ItemPriority("小红帽之谜", buyFirst, allowed, blacklist); ok {
		t.Fatal("blacklist must block 500k puzzle item")
	}
	rTwin, okTwin := tradeport.ItemPriority("孪生银河", buyFirst, allowed, blacklist)
	rSilver, okSilver := tradeport.ItemPriority("洞彻的银钥匙", buyFirst, allowed, blacklist)
	rElixir, okElixir := tradeport.ItemPriority("精馏高温原液", buyFirst, allowed, blacklist)
	if !okTwin || !okSilver || !okElixir || rTwin >= rSilver || rSilver >= rElixir {
		t.Fatalf("unexpected priority ranks: twin=(%d,%v) silver=(%d,%v) elixir=(%d,%v)", rTwin, okTwin, rSilver, okSilver, rElixir, okElixir)
	}

	// 双预算上限取更严格一侧：仅 reserve、仅 max_spend、同时生效与累计 spentSoFar。
	if q, bud, r := tradeport.PlanPurchaseQty(813500, 100000, 12, 100000, 0, 0); q != 7 || bud != 713500 || r != "ok" {
		t.Fatalf("reserve-only qty=(%d,%d,%s), want (7,713500,ok)", q, bud, r)
	}
	if q, bud, r := tradeport.PlanPurchaseQty(813500, 100000, 12, 0, 350000, 0); q != 3 || bud != 350000 || r != "ok" {
		t.Fatalf("max_spend-only qty=(%d,%d,%s), want (3,350000,ok)", q, bud, r)
	}
	if q, bud, r := tradeport.PlanPurchaseQty(813500, 100000, 12, 500000, 400000, 150000); q != 2 || bud != 250000 || r != "ok" {
		t.Fatalf("dual-cap with spentSoFar qty=(%d,%d,%s), want (2,250000,ok)", q, bud, r)
	}
	if q, _, r := tradeport.PlanPurchaseQty(813500, 100000, 12, 100000, 200000, 150000); q != 0 || r != "max_spend_reached" {
		t.Fatalf("expected max_spend_reached, got (%d,%s)", q, r)
	}
	if q, _, r := tradeport.PlanPurchaseQty(150000, 100000, 12, 100000, 0, 0); q != 0 || r != "reserve_floor" {
		t.Fatalf("expected reserve_floor, got (%d,%s)", q, r)
	}

	// 最短数量点击路径：1 -> 7（max=8）应点 >> 再点 1 次 -；1 -> 2（max=8）应直接点 1 次 +。
	useMax, plus, minus := tradeport.PlanQuantityClicks(1, 7, 8)
	if !useMax || plus != 0 || minus != 1 {
		t.Fatalf("PlanQuantityClicks(1,7,8) = (%v,%d,%d), want (true,0,1)", useMax, plus, minus)
	}
	useMax, plus, minus = tradeport.PlanQuantityClicks(1, 2, 8)
	if useMax || plus != 1 || minus != 0 {
		t.Fatalf("PlanQuantityClicks(1,2,8) = (%v,%d,%d), want (false,1,0)", useMax, plus, minus)
	}
}

func TestGroupShopCardsArtworkClickAndSoldOutFilter(t *testing.T) {
	lay, err := tradeport.LoadLayout(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatal(err)
	}
	lines := []vision.OCRLine{
		{Text: "限购12/12", Box: contract.Rect{X: 833, Y: 135, W: 67, H: 18}},
		{Text: "100000", Box: contract.Rect{X: 863, Y: 253, W: 63, H: 18}},
		{Text: "启迪的金钥匙", Box: contract.Rect{X: 858, Y: 302, W: 72, H: 14}},
		{Text: "限购0/150", Box: contract.Rect{X: 836, Y: 559, W: 63, H: 14}},
		{Text: "已售罄", Box: contract.Rect{X: 871, Y: 625, W: 45, H: 22}},
		{Text: "某材料", Box: contract.Rect{X: 870, Y: 690, W: 50, H: 16}},
	}
	cards := tradeport.GroupShopCards("materials", lines, lay)
	if len(cards) != 2 {
		t.Fatalf("expected 2 grouped cards, got %+v", cards)
	}
	key := cards[0]
	if key.Name != "启迪的金钥匙" || key.SoldOut || key.Click.Y >= 260 {
		t.Fatalf("expected clickable artwork center for 金钥匙, got %+v", key)
	}
	if !cards[1].SoldOut {
		t.Fatalf("expected 已售罄 card to be flagged sold out, got %+v", cards[1])
	}
}

func TestGroupShopCardsMultilineScrolledLockedAndAliases(t *testing.T) {
	lay, err := tradeport.LoadLayout(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatal(err)
	}
	// 模拟英文客户端 + 向下滚动偏移 +85px：包含两行英文标题、价格锚点、售罄角标与等级锁定角标。
	lines := []vision.OCRLine{
		// Col 0 (x=98): 两行英文标题 "Gold Key of" / "Enlightenment"，价格 Y=347（相对标准行 0 偏移 +85px）
		{Text: "100000", Box: contract.Rect{X: 66, Y: 338, W: 64, H: 18}},
		{Text: "Gold Key of", Box: contract.Rect{X: 58, Y: 382, W: 80, H: 16}},
		{Text: "Enlightenment", Box: contract.Rect{X: 52, Y: 400, W: 92, H: 16}},
		// Col 1 (x=230): 两行英文原液，已被售罄
		{Text: "已售罄", Box: contract.Rect{X: 204, Y: 295, W: 52, H: 20}},
		{Text: "3000", Box: contract.Rect{X: 206, Y: 338, W: 48, H: 18}},
		{Text: "Rectified High-Temp", Box: contract.Rect{X: 174, Y: 382, W: 112, H: 16}},
		{Text: "Concentrate", Box: contract.Rect{X: 188, Y: 400, W: 84, H: 16}},
		// Col 2 (x=363): 等级锁定童话之谜（知名度10级解锁），并带水印 XXL 应被过滤
		{Text: "XXL", Box: contract.Rect{X: 345, Y: 318, W: 36, H: 14}},
		{Text: "知名度10级解锁", Box: contract.Rect{X: 312, Y: 300, W: 102, H: 20}},
		{Text: "500000", Box: contract.Rect{X: 331, Y: 338, W: 64, H: 18}},
		{Text: "The Little Red Riding", Box: contract.Rect{X: 308, Y: 382, W: 110, H: 16}},
		{Text: "Hood Mystery", Box: contract.Rect{X: 320, Y: 400, W: 86, H: 16}},
		// Col 3 (x=496): 英文红藤名柬两行标题 + 英文等级锁
		{Text: "Unlocked at Fame Lv.10", Box: contract.Rect{X: 440, Y: 298, W: 112, H: 20}},
		{Text: "10000", Box: contract.Rect{X: 470, Y: 338, W: 52, H: 18}},
		{Text: "Scarlet Invitation: The", Box: contract.Rect{X: 440, Y: 382, W: 112, H: 16}},
		{Text: "Deal", Box: contract.Rect{X: 478, Y: 400, W: 36, H: 16}},
	}
	cards := tradeport.GroupShopCards("materials", lines, lay)
	if len(cards) != 4 {
		t.Fatalf("expected 4 scrolled multiline cards, got %+v", cards)
	}
	if cards[0].Name != "Gold Key of Enlightenment" || cards[0].Price != 100000 || cards[0].Click.Y != 291 {
		t.Fatalf("unexpected scrolled key card: %+v", cards[0])
	}
	if cards[1].Name != "Rectified High-Temp Concentrate" || !cards[1].SoldOut {
		t.Fatalf("expected sold-out concentrate card, got %+v", cards[1])
	}
	if cards[2].Name != "The Little Red Riding Hood Mystery" || !cards[2].Locked {
		t.Fatalf("expected CN-locked mystery card, got %+v", cards[2])
	}
	if cards[3].Name != "Scarlet Invitation: The Deal" || !cards[3].Locked {
		t.Fatalf("expected EN-locked scarlet invitation card, got %+v", cards[3])
	}

	// 验证中英别名扩展：默认中文 buy_first / blacklist 在英文客户端中同样生效。
	bfGroups := [][]string{
		tradeport.ExpandKeywordWithAliases("孪生银河", lay.ItemAliases),
		tradeport.ExpandKeywordWithAliases("启迪的金钥匙", lay.ItemAliases),
	}
	bl := tradeport.ExpandKeywordListWithAliases([]string{"小红帽之谜"}, lay.ItemAliases)
	if r, ok := tradeport.ItemPriorityWithAliases("Twin Argent Strands", bfGroups, nil, bl); !ok || r != 0 {
		t.Fatalf("expected Twin Argent Strands to match CN buy_first rank 0, got (%d,%v)", r, ok)
	}
	if r, ok := tradeport.ItemPriorityWithAliases("Gold Key of Enlightenment", bfGroups, nil, bl); !ok || r != 1 {
		t.Fatalf("expected Gold Key of Enlightenment to match CN buy_first rank 1, got (%d,%v)", r, ok)
	}
	if _, ok := tradeport.ItemPriorityWithAliases("The Little Red Riding Hood Mystery", bfGroups, []string{"Mystery"}, bl); ok {
		t.Fatal("expected CN blacklist 小红帽之谜 to block EN The Little Red Riding Hood Mystery")
	}

	// 验证 ResolveTabs 自动纳入优先购买命中的礼物/红藤/家具页签。
	extraGroups := [][]string{
		tradeport.ExpandKeywordWithAliases("永生花束", lay.ItemAliases),
		tradeport.ExpandKeywordWithAliases("红藤名柬：交易", lay.ItemAliases),
		tradeport.ExpandKeywordWithAliases("金橡木回忆书柜", lay.ItemAliases),
	}
	tabs := tradeport.ResolveTabs(lay, nil, extraGroups)
	wantTabs := []string{"gifts", "scarlet_gambit", "furniture"}
	if !slices.Equal(tabs, wantTabs) {
		t.Fatalf("ResolveTabs() = %v, want %v", tabs, wantTabs)
	}
}
