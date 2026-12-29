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
	reZeroCountGe     = regexp.MustCompile(`(?:^|[^\d])0\s*个`)
	reZeroItemStock   = regexp.MustCompile(`(?:^|[^\d])0\s*/|/\s*0(?:[^\d]|$)|拥有\s*[:：]?\s*0(?:[^\d]|$)`)

	refillDangerCurrencyTerms = []string{
		"反应釜晶体", "晶体", "灵晶", "哲人石", "哲石", "哲石炼取",
		"充值", "直购", "购买", "商城", "抽卡", "破幕", "唤灵", "招募",
		"reactor crystal", "crystal", "philosopher's stone",
		"recharge", "top-up", "top up", "purchase", "buy", "shop",
		"gacha", "summon", "recruit",
	}

	refillAlreadyFullTerms = []string{
		"已满", "达到上限", "已达上限", "full", "maxed",
	}

	refillInsufficientTerms = []string{
		"不足", "数量不足", "道具不足", "不够", "已用完", "用完",
		"未拥有", "无可用", "没有可用", "去获取", "前往获取", "获取途径",
		"insufficient", "not enough", "out of stock", "depleted",
		"go to acquire", "acquire", "obtain",
	}

	refillScheduleItemTerms = []string{
		"行程计划表", "计划表", "schedule planner", "schedule", "planner",
	}

	refillBlockedButtonTerms = []string{
		"取消", "禁用", "不可用", "无法", "获取", "去获取", "前往获取", "购买", "充值",
		"cancel", "disabled", "unavailable", "acquire", "obtain", "get", "buy", "purchase",
	}
)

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
// 安全不变量（红线）：
// 1) 仅当 policy == "schedule_item"（忽略大小写/空白）时才可能返回 true；否则一律返回 (false, "policy_disabled")。
// 2) 若合并文本（desc/status/btn/modal 任一段）命中危险付费/晶体/抽卡/已满/不足/未拥有/去获取词，一律拒绝返回 (false, ...)。
// 3) 合并文本必须正向命中「行程计划表 / schedule / planner / 计划表」类安全道具词，否则拒绝返回 (false, "missing_schedule_item_term")。
// 4) 若 btnText 非空，必须不含禁用/取消/获取类词；若 statusText 含 "0/" 或 "/0" 或 "拥有0" 或 "拥有 0" 必须拒绝。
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
	if kw, hit := vision.ContainsAnyNormalized(combined, refillDangerCurrencyTerms); hit {
		return false, "blocked_currency:" + kw
	}
	if _, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.already_full")); hit {
		return false, "already_full"
	}
	if _, hit := vision.ContainsAnyNormalized(combined, refillAlreadyFullTerms); hit {
		return false, "already_full"
	}
	if kw, hit := vision.ContainsAnyNormalized(combined, refillInsufficientTerms); hit {
		return false, "insufficient_or_acquire:" + kw
	}
	if reZeroCountGe.MatchString(combined) {
		return false, "insufficient_or_acquire:0个"
	}

	hasScheduleItem := false
	if _, hit := vision.ContainsAnyNormalized(combined, platform.AllLocaleTerms("refill.schedule_item")); hit {
		hasScheduleItem = true
	} else if _, hit := vision.ContainsAnyNormalized(combined, refillScheduleItemTerms); hit {
		hasScheduleItem = true
	}
	if !hasScheduleItem {
		return false, "missing_schedule_item_term"
	}

	if reZeroItemStock.MatchString(statusText) {
		return false, "zero_item_stock"
	}
	if strings.TrimSpace(btnText) != "" {
		if kw, hit := vision.ContainsAnyNormalized(btnText, refillBlockedButtonTerms); hit {
			return false, "blocked_button_term:" + kw
		}
	}
	return true, "schedule_item_ok"
}
