package ariadne

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

var (
	reFreeTimeCounter = regexp.MustCompile(`(^|[^\d-])(\d{1,4})\s*/\s*(\d{2,4})`)
	reZeroSlashStock  = regexp.MustCompile(`(?:^|[^\d])0\s*/|/\s*0(?:[^\d]|$)`)
)

func matchZeroCountUnit(combined string) (string, bool) {
	lower := strings.ToLower(combined)
	for _, unit := range platform.AllLocaleTerms("refill.zero_count_unit") {
		u := strings.ToLower(strings.TrimSpace(unit))
		if u == "" {
			continue
		}
		re := regexp.MustCompile(`(?:^|[^\d])0\s*` + regexp.QuoteMeta(u))
		if re.MatchString(lower) {
			return "0" + unit, true
		}
	}
	return "", false
}

func matchZeroStockPrefix(statusText string) bool {
	if reZeroSlashStock.MatchString(statusText) {
		return true
	}
	lower := strings.ToLower(statusText)
	for _, prefix := range platform.AllLocaleTerms("refill.zero_stock_prefix") {
		p := strings.ToLower(strings.TrimSpace(prefix))
		if p == "" {
			continue
		}
		re := regexp.MustCompile(regexp.QuoteMeta(p) + `\s*[:：]?\s*0(?:[^\d]|$)`)
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}

// ParseFreeTimeCounter 解析类似 "4/300"、"146 / 300 +" 的空闲行程计数器。
// 仅接受上限 >= 60（避免把 "3/5" 关数/次数比例误识别为空闲行程），且 0 <= cur <= limit*2。
func ParseFreeTimeCounter(raw string) (cur, limit int, ok bool) {
	matches := reFreeTimeCounter.FindAllStringSubmatch(strings.TrimSpace(raw), -1)
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		c, err1 := strconv.Atoi(m[2])
		mx, err2 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil {
			continue
		}
		if mx < 60 || mx > 999 || c < 0 || c > mx*2 {
			continue
		}
		return c, mx, true
	}
	return 0, 0, false
}

// EvaluateFreeTimeRefillModal 根据策略与弹窗多段 OCR 文本判断是否允许点击确认补体。
// 所有语系词表均从 data/locales/terms.json 动态读取，杜绝 Go 源码中硬编码自然语言。
// 安全不变量（红线）：
// 1) 仅当 policy == "schedule_item"（忽略大小写/空白）时才可能返回 true；否则一律返回 (false, "policy_disabled")。
// 2) 若合并文本（desc/status/btn/modal 任一段）命中危险付费/晶体/抽卡/已满/不足/未拥有/去获取词，一律拒绝返回 (false, ...)。
// 3) 合并文本必须正向命中 refill.schedule_item 安全道具词，否则拒绝返回 (false, "missing_schedule_item_term")。
// 4) 若 btnText 非空，必须不含禁用/取消/获取类词；若 statusText 命中零库存模式必须拒绝。
func EvaluateFreeTimeRefillModal(policy, descText, statusText, btnText, modalText string) (allow bool, reason string) {
	if !strings.EqualFold(strings.TrimSpace(policy), "schedule_item") {
		return false, "policy_disabled"
	}

	combined := strings.Join([]string{descText, statusText, btnText, modalText}, " ")
	if match, redline := platform.DetectSafetyRedlineText(combined, false); redline {
		return false, "safety_redline:" + match.Keyword
	}
	for _, sym := range []string{"¥", "￥", "$"} {
		if strings.Contains(combined, sym) {
			return false, "paid_currency:" + sym
		}
	}
	if kw, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.blocked_currency")); hit {
		return false, "blocked_currency:" + kw
	}
	if kw, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.danger_terms")); hit {
		return false, "blocked_currency:" + kw
	}
	if _, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.already_full")); hit {
		return false, "already_full"
	}
	if kw, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.insufficient_terms")); hit {
		return false, "insufficient_or_acquire:" + kw
	}
	if matched, hit := matchZeroCountUnit(combined); hit {
		return false, "insufficient_or_acquire:" + matched
	}
	if _, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.schedule_item")); !hit {
		return false, "missing_schedule_item_term"
	}
	if matchZeroStockPrefix(statusText) {
		return false, "zero_item_stock"
	}
	if strings.TrimSpace(btnText) != "" {
		if kw, hit := vision.ContainsAnyNormalized(btnText, platform.AllLocaleTerms("refill.blocked_button_terms")); hit {
			return false, "blocked_button_term:" + kw
		}
	}
	return true, "schedule_item_ok"
}
