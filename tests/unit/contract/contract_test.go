package contract_test

import (
	"errors"
	"testing"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// TestFaultExitCodesAndRedlineClassification 校验结构化错误码与 CLI 退出码映射。
func TestFaultExitCodesAndRedlineClassification(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantExit int
		wantCode contract.ErrorCode
	}{
		{name: "nil_ok", err: nil, wantExit: contract.ExitOK, wantCode: ""},
		{
			name:     "config_invalid_usage_exit",
			err:      contract.NewFault(contract.ErrConfigInvalid, "bad flag"),
			wantExit: contract.ExitUsage,
			wantCode: contract.ErrConfigInvalid,
		},
		{
			name:     "stamina_redline",
			err:      contract.NewFault(contract.ErrSafetyRedlineBlocked, "top-right + blocked"),
			wantExit: contract.ExitRedline,
			wantCode: contract.ErrSafetyRedlineBlocked,
		},
		{
			name:     "wrapped_uipi_redline",
			err:      contract.WrapFault(contract.ErrUIPIPermissionDenied, "uipi elevation required", errors.New("access denied")),
			wantExit: contract.ExitRedline,
			wantCode: contract.ErrUIPIPermissionDenied,
		},
		{
			name:     "plain_runtime_error",
			err:      errors.New("socket closed"),
			wantExit: contract.ExitRuntime,
			wantCode: contract.ErrInternal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := contract.ExitCodeOf(tc.err); got != tc.wantExit {
				t.Fatalf("ExitCodeOf() = %d, want %d", got, tc.wantExit)
			}
			if got := contract.CodeOf(tc.err); got != tc.wantCode {
				t.Fatalf("CodeOf() = %q, want %q", got, tc.wantCode)
			}
		})
	}
}

// TestChannelAndLocaleNormalization 校验渠道标识、语系规范化与控制器类型判断。
func TestChannelAndLocaleNormalization(t *testing.T) {
	channelCases := []struct {
		raw  string
		want contract.ChannelID
	}{
		{"", contract.ChannelOfficialCN},
		{"official_cn", contract.ChannelOfficialCN},
		{"bilibili", contract.ChannelBilibiliCN},
		{"bilibili_cn", contract.ChannelBilibiliCN},
		{"bili", contract.ChannelBilibiliCN},
		{"global", contract.ChannelGlobal},
		{"en_us", contract.ChannelGlobal},
	}
	for _, tc := range channelCases {
		if got := contract.ParseChannelID(tc.raw); got != tc.want {
			t.Errorf("ParseChannelID(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if contract.NormalizeLocale("en-US") != contract.LocaleENUS {
		t.Fatalf("expected en-US -> en_us")
	}
	if contract.NormalizeLocale("zh_cn") != contract.LocaleZHCN {
		t.Fatalf("expected zh_cn -> zh_cn")
	}
	if !contract.ControllerAdb.IsAdbLike() || !contract.ControllerPlayCover.IsAdbLike() || contract.ControllerWin32.IsAdbLike() {
		t.Fatalf("ControllerKind.IsAdbLike() mismatch")
	}
	if contract.MaxSafeJSONInt != 9007199254740991 {
		t.Fatalf("MaxSafeJSONInt must equal 2^53 - 1, got %d", contract.MaxSafeJSONInt)
	}
}

// TestRectGeometryOperations 校验矩形中心点、半开区间包含与相交判定。
func TestRectGeometryOperations(t *testing.T) {
	rc := contract.RectFromArray([4]int{100, 200, 80, 40})
	if c := rc.Center(); c.X != 140 || c.Y != 220 {
		t.Fatalf("Center() = %+v, want (140, 220)", c)
	}
	if !rc.Contains(100, 200) || rc.Contains(180, 240) {
		t.Fatalf("Contains half-open bounds check failed for %+v", rc)
	}
	if !rc.Intersects(contract.Rect{X: 170, Y: 230, W: 20, H: 20}) || rc.Intersects(contract.Rect{X: 180, Y: 240, W: 10, H: 10}) {
		t.Fatalf("Intersects check failed for %+v", rc)
	}
	if arr := rc.ToArray(); arr != [4]int{100, 200, 80, 40} {
		t.Fatalf("ToArray() = %v", arr)
	}
}
