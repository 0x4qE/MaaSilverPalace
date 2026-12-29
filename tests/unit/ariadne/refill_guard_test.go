package ariadne_test

import (
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
)

// TestParseFreeTimeCounter 校验空闲行程读数解析与越界拒绝逻辑。
func TestParseFreeTimeCounter(t *testing.T) {
	valid := []struct {
		raw     string
		wantCur int
		wantMax int
	}{
		{"4/300", 4, 300},
		{" 146 / 300 + ", 146, 300},
		{"0/300", 0, 300},
		{"360/300", 360, 300},
		{"600/300", 600, 300},
		{"60/60", 60, 60},
		{"阶段 3/5 空闲行程 146/300", 146, 300},
	}
	for _, tc := range valid {
		cur, mx, ok := ariadne.ParseFreeTimeCounter(tc.raw)
		if !ok || cur != tc.wantCur || mx != tc.wantMax {
			t.Errorf("ParseFreeTimeCounter(%q) = (%d, %d, %v), want (%d, %d, true)", tc.raw, cur, mx, ok, tc.wantCur, tc.wantMax)
		}
	}

	invalid := []string{
		"",
		"3/5",
		"50/59",
		"601/300",
		"-1/300",
		"2026/1229",
		"abc",
	}
	for _, raw := range invalid {
		if cur, mx, ok := ariadne.ParseFreeTimeCounter(raw); ok {
			t.Errorf("ParseFreeTimeCounter(%q) = (%d, %d, true), want false", raw, cur, mx)
		}
	}
}

// TestEvaluateFreeTimeRefillModal 校验空闲行程补充弹窗的策略门禁与中英文安全词判定。
func TestEvaluateFreeTimeRefillModal(t *testing.T) {
	// 1. 策略门禁：非 schedule_item 策略一律拒绝。
	for _, pol := range []string{"", "none", "crystal", "auto"} {
		allow, reason := ariadne.EvaluateFreeTimeRefillModal(pol, "消耗 1 行程计划表补充 60 空闲行程", "", "确认", "空闲行程补充")
		if allow || reason != "policy_disabled" {
			t.Fatalf("policy=%q got (%v, %q), want (false, policy_disabled)", pol, allow, reason)
		}
	}

	// 2. 合法中英文行程计划表补充弹窗（含多位数库存如「拥有 10 个」）。
	validCases := []struct {
		name                             string
		policy, desc, status, btn, modal string
	}{
		{"zh_basic", "schedule_item", "消耗 1 行程计划表补充 60 空闲行程", "", "确认", "空闲行程补充"},
		{"zh_trimmed_case", " SCHEDULE_ITEM ", "消耗 1 行程计划表补充 60 空闲行程", "拥有 10 个", "确认", "空闲行程补充 取消 确认"},
		{"zh_desc_only", "schedule_item", "消耗 1 行程计划表补充 60 空闲行程", "", "", ""},
		{"zh_step2_count", "schedule_item", "消耗 1 计划表", "拥有：5 10/300", "确定", "兑换次数：1"},
		{"en_restore", "schedule_item", "Spend 1 Time Itinerary to replenish 60 Free Time.", "Owned: 10", "Confirm", "Replenish Free Time"},
	}
	for _, tc := range validCases {
		allow, reason := ariadne.EvaluateFreeTimeRefillModal(tc.policy, tc.desc, tc.status, tc.btn, tc.modal)
		if !allow {
			t.Errorf("%s: got (false, %q), want allow=true", tc.name, reason)
		}
	}

	// 3. 付费/晶体危险词、缺失道具词、零库存与禁止按钮文案必须阻断。
	blockedCases := []struct {
		name                     string
		desc, status, btn, modal string
		wantReasonPrefix         string
	}{
		{"crystal_desc", "消耗 1 反应釜晶体补充 60 空闲行程", "", "确认", "空闲行程补充", ""},
		{"lingjing", "消耗 1 灵晶补充行程计划表", "", "确认", "空闲行程补充", ""},
		{"paid_stone", "消耗 60 哲人石补充", "", "确认", "空闲行程补充", ""},
		{"yen", "立即充值 ¥30", "", "确认", "空闲行程补充", ""},
		{"cny", "￥6", "", "确认", "空闲行程补充", ""},
		{"already_full_desc", "当前空闲行程已满 行程计划表", "", "确认", "空闲行程补充", "already_full"},
		{"already_full_status", "消耗 1 行程计划表补充 60 空闲行程", "已满", "确认", "空闲行程补充", "already_full"},
		{"insufficient_zh", "消耗 1 行程计划表", "道具不足", "确认", "空闲行程补充", "insufficient_or_acquire:"},
		{"depleted_zh", "消耗 1 行程计划表", "已用完", "确认", "空闲行程补充", "insufficient_or_acquire:"},
		{"zero_ge", "消耗 1 行程计划表", "剩余 0 个", "确认", "空闲行程补充", "insufficient_or_acquire:"},
		{"go_acquire", "消耗 1 行程计划表", "", "确认", "去获取更多道具", "insufficient_or_acquire:"},
		{"en_crystal", "Use 1 Crystal + Time Itinerary", "", "Confirm", "Replenish Free Time", ""},
		{"en_topup", "Top-Up Time Itinerary", "", "Confirm", "Replenish Free Time", ""},
		{"en_out_of_stock", "Time Itinerary", "Out of Stock", "Confirm", "Replenish Free Time", "insufficient_or_acquire:"},
		{"missing_item", "消耗 未知道具 补充 60 空闲行程", "", "确认", "空闲行程补充", "missing_schedule_item_term"},
		{"status_zero_slash", "消耗 1 行程计划表", "0/1", "确认", "空闲行程补充", "zero_item_stock"},
		{"status_slash_zero", "消耗 1 行程计划表", "1/0", "确认", "空闲行程补充", "zero_item_stock"},
		{"status_owned_zero", "消耗 1 行程计划表", "拥有0", "确认", "空闲行程补充", "zero_item_stock"},
		{"status_owned_space_zero", "消耗 1 行程计划表", "拥有 0", "确认", "空闲行程补充", "zero_item_stock"},
		{"btn_cancel", "消耗 1 行程计划表", "", "取消", "空闲行程补充", "blocked_button_term:"},
		{"btn_acquire", "消耗 1 行程计划表", "", "获取", "空闲行程补充", "blocked_button_term:"},
		{"btn_disabled_en", "Time Itinerary", "", "Disabled", "Replenish Free Time", "blocked_button_term:"},
	}
	for _, tc := range blockedCases {
		allow, reason := ariadne.EvaluateFreeTimeRefillModal("schedule_item", tc.desc, tc.status, tc.btn, tc.modal)
		if allow {
			t.Errorf("%s: expected allow=false, got (true, %q)", tc.name, reason)
		}
		if tc.wantReasonPrefix != "" && len(reason) < len(tc.wantReasonPrefix) {
			t.Errorf("%s: reason=%q, want prefix %q", tc.name, reason, tc.wantReasonPrefix)
		}
	}
}
