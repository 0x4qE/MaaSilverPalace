package tradeport

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

var (
	reDigits    = regexp.MustCompile(`\d+`)
	reStockPair = regexp.MustCompile(`(\d+)\s*/\s*(\d+)`)
	rePriceOnly = regexp.MustCompile(`^[\d,.\s]+$`)
	reTimerText = regexp.MustCompile(`\d+\s*(?:天|小时|时|分|d|h|m)`)
	reListSplit = regexp.MustCompile(`[,，;；\r\n|]+`)
	tabOrder    = []string{"materials", "gifts", "scarlet_gambit", "furniture"}
	watermarks  = map[string]bool{"XXL": true, "SILVER": true, "SILVE": true, "SILVERIUM": true}
)

// ShopCard 描述网格 OCR 归组后的一张商港商品卡。
type ShopCard struct {
	Tab     string
	Row     int
	Col     int
	Name    string
	Price   int
	SoldOut bool
	Locked  bool
	Click   contract.Point
}

// ParsePositiveInt 解析带千分位分隔符的非负整数文本（如 "813,500" 或 "100000"）。
func ParsePositiveInt(raw string) (int, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	m := reDigits.FindString(cleaned)
	if m == "" {
		return 0, false
	}
	v, err := strconv.Atoi(m)
	return v, err == nil && v >= 0
}

// ParseStockRemaining 解析限购分数（如 "限购:12/12"）并返回剩余可兑换数量。
func ParseStockRemaining(raw string) (int, bool) {
	m := reStockPair.FindStringSubmatch(raw)
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	return v, err == nil
}

// CanAffordWithinReserve 校检购买后剩余银币不低于 minReserve 安全底线。
func CanAffordWithinReserve(balance, cost, minReserve int) bool {
	return cost > 0 && balance >= cost && (balance-cost) >= max(minReserve, 0)
}

// ParseKeywordList 解析用户填写的优先购买/黑名单关键词字符串（支持中英文逗号、分号、换行、竖线）。
func ParseKeywordList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range reListSplit.Split(raw, -1) {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ExpandKeywordWithAliases 通过中英别名表扩展单个关键词，使中文界面也能匹配英文客户端商品。
func ExpandKeywordWithAliases(kw string, aliases [][]string) []string {
	nkw := vision.NormalizeText(kw)
	if nkw == "" {
		return nil
	}
	seen := map[string]bool{nkw: true}
	out := []string{strings.TrimSpace(kw)}
	if len([]rune(nkw)) < 2 {
		return out
	}
	for _, group := range aliases {
		hit := false
		for _, term := range group {
			nt := vision.NormalizeText(term)
			if len([]rune(nt)) >= 2 && (strings.Contains(nt, nkw) || strings.Contains(nkw, nt)) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		for _, term := range group {
			t := strings.TrimSpace(term)
			nt := vision.NormalizeText(t)
			if nt != "" && !seen[nt] {
				seen[nt] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// ExpandKeywordListWithAliases 批量展开关键词列表并去重。
func ExpandKeywordListWithAliases(kws []string, aliases [][]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, kw := range kws {
		for _, exp := range ExpandKeywordWithAliases(kw, aliases) {
			ne := vision.NormalizeText(exp)
			if ne != "" && !seen[ne] {
				seen[ne] = true
				out = append(out, exp)
			}
		}
	}
	return out
}

// ResolveEnabledCategories 将 PI V2 复选框布尔项与可选编程式 items 合并为启用分类列表。
func ResolveEnabledCategories(p RunParams) []string {
	seen := map[string]bool{}
	var out []string
	add := func(cat string) {
		cat = strings.TrimSpace(cat)
		if cat != "" && !seen[cat] {
			seen[cat] = true
			out = append(out, cat)
		}
	}
	if p.AllowCrystals {
		add("reactor_crystals")
	}
	if p.AllowKeys {
		add("keys")
	}
	if p.AllowElixirs {
		add("elixirs")
	}
	if p.AllowExpBooks {
		add("exp_books")
	}
	if p.AllowAscensionMats {
		add("ascension_mats")
	}
	if p.AllowGifts {
		add("gifts")
	}
	if p.AllowScarletGambit {
		add("scarlet_gambit")
	}
	if p.AllowFurniture {
		add("furniture")
	}
	for _, item := range p.Items {
		add(item)
	}
	return out
}

// CollectWhitelistKeywords 将选中的白名单商品分类展开为标准化 OCR 关键词列表。
func CollectWhitelistKeywords(lay Layout, items []string) []string {
	var out []string
	for _, key := range items {
		if spec, ok := lay.WhitelistCategories[strings.TrimSpace(key)]; ok {
			out = append(out, platform.MergeLocaleTerms(spec.Keywords)...)
		}
	}
	return out
}

// ResolveTabs 根据启用分类与展开后的优先购买词组，按固定页签顺序返回需要巡检的页签。
func ResolveTabs(lay Layout, cats []string, buyFirstGroups [][]string) []string {
	need := map[string]bool{}
	for _, cat := range cats {
		if spec, ok := lay.WhitelistCategories[cat]; ok && spec.Tab != "" {
			need[spec.Tab] = true
		}
	}
	if len(buyFirstGroups) > 0 {
		matchedAny := false
		for _, spec := range lay.WhitelistCategories {
			catKWs := platform.MergeLocaleTerms(spec.Keywords)
			if tabMatchesGroups(buyFirstGroups, catKWs) {
				need[spec.Tab] = true
				matchedAny = true
			}
		}
		if !matchedAny {
			need["materials"] = true
		}
	}
	var out []string
	for _, tab := range tabOrder {
		if need[tab] {
			out = append(out, tab)
		}
	}
	return out
}

func tabMatchesGroups(groups [][]string, catKWs []string) bool {
	for _, grp := range groups {
		for _, term := range grp {
			nt := vision.NormalizeText(term)
			if len([]rune(nt)) < 2 {
				continue
			}
			for _, ck := range catKWs {
				nck := vision.NormalizeText(ck)
				if len([]rune(nck)) >= 2 && (strings.Contains(nt, nck) || strings.Contains(nck, nt)) {
					return true
				}
			}
		}
	}
	return false
}

// IsBlacklisted 判断商品名是否命中黑名单任一关键词（归一化子串匹配，黑名单优先级最高）。
func IsBlacklisted(name string, blacklist []string) bool {
	if len(blacklist) == 0 {
		return false
	}
	_, hit := vision.ContainsAnyNormalized(name, blacklist)
	return hit
}

// ItemPriorityWithAliases 按 MAA 信用商店规则评估商品优先级（支持中英别名词组）：
// 黑名单直接拒绝；命中 buyFirstGroups 按顺序返回 0..N-1；命中允许类别返回 len(buyFirstGroups)。
func ItemPriorityWithAliases(name string, buyFirstGroups [][]string, allowedKeywords, blacklist []string) (int, bool) {
	if strings.TrimSpace(name) == "" || IsBlacklisted(name, blacklist) {
		return -1, false
	}
	for i, grp := range buyFirstGroups {
		if _, ok := vision.ContainsAnyNormalized(name, grp); ok {
			return i, true
		}
	}
	if len(allowedKeywords) > 0 {
		if _, ok := vision.ContainsAnyNormalized(name, allowedKeywords); ok {
			return len(buyFirstGroups), true
		}
	}
	return -1, false
}

// ItemPriority 按 MAA 信用商店规则评估商品优先级（单语关键词快捷入口）。
func ItemPriority(name string, buyFirst, allowedKeywords, blacklist []string) (int, bool) {
	groups := make([][]string, 0, len(buyFirst))
	for _, kw := range buyFirst {
		groups = append(groups, []string{kw})
	}
	return ItemPriorityWithAliases(name, groups, allowedKeywords, blacklist)
}

// PlanPurchaseQty 在「保留银币下限」与「单次最多花费」双重预算约束下计算最优购买数量（取更严格的一侧）。
func PlanPurchaseQty(balance, unitPrice, stockRem, minReserve, maxSpend, spentSoFar int) (qty, effectiveBudget int, reason string) {
	if stockRem <= 0 {
		return 0, 0, "sold_out"
	}
	if unitPrice <= 0 {
		return 0, 0, "invalid_price"
	}
	effectiveBudget = max(balance-max(minReserve, 0), 0)
	if maxSpend > 0 {
		effectiveBudget = min(effectiveBudget, max(maxSpend-max(spentSoFar, 0), 0))
	}
	maxByBudget := effectiveBudget / unitPrice
	if maxByBudget <= 0 {
		if maxSpend > 0 && (maxSpend-max(spentSoFar, 0)) < unitPrice {
			return 0, effectiveBudget, "max_spend_reached"
		}
		return 0, effectiveBudget, "reserve_floor"
	}
	return min(stockRem, maxByBudget), effectiveBudget, "ok"
}

// PlanQuantityClicks 计算从 currentQty 调至 targetQty 的最短点击路径（对比 >> 后减 vs 直接加）。
func PlanQuantityClicks(currentQty, targetQty, maxClickable int) (useMax bool, plusClicks, minusClicks int) {
	if currentQty <= 0 {
		currentQty = 1
	}
	if targetQty <= 0 || maxClickable <= 0 {
		return false, 0, 0
	}
	targetQty = min(targetQty, maxClickable)
	if targetQty == currentQty {
		return false, 0, 0
	}
	if targetQty < currentQty {
		return false, 0, currentQty - targetQty
	}
	directPlus := targetQty - currentQty
	if 1+(maxClickable-targetQty) < directPlus {
		return true, 0, maxClickable - targetQty
	}
	return false, directPlus, 0
}
