package platform

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// Viewport maps 1280x720 reference coordinates onto arbitrary aspect-ratio game frames.
// Blanket top-right pixel bans have been removed in favor of semantic payment/gacha OCR checks
// (DetectSafetyRedlineText / AssertTextSafe) so Prologue skip, close, and home buttons work naturally.
type Viewport struct {
	RefW int
	RefH int
}

func NewViewport(cfg config.ViewportConfig) Viewport {
	return Viewport{
		RefW: max(cfg.ReferenceWidth, 1),
		RefH: max(cfg.ReferenceHeight, 1),
	}
}

func (v Viewport) ScaleY(actualH int) float64 {
	return float64(max(actualH, 1)) / float64(v.RefH)
}

// MapPoint converts a reference (1280x720) coordinate to actual frame pixels under an AnchorMode.
func (v Viewport) MapPoint(pt contract.Point, actualW, actualH int, anchor contract.AnchorMode) contract.Point {
	if actualW <= 0 || actualH <= 0 || (actualW == v.RefW && actualH == v.RefH) {
		return pt
	}
	scaleY := v.ScaleY(actualH)
	scaleX := float64(actualW) / float64(v.RefW)
	y := int(math.Round(float64(pt.Y) * scaleY))

	var x int
	switch anchor {
	case contract.AnchorLeft:
		x = int(math.Round(float64(pt.X) * scaleY))
	case contract.AnchorRight:
		x = actualW - int(math.Round(float64(v.RefW-pt.X)*scaleY))
	case contract.AnchorCenter:
		x = int(math.Round(float64(actualW)*0.5 + (float64(pt.X)-float64(v.RefW)*0.5)*scaleY))
	case contract.AnchorProportional:
		x = int(math.Round(float64(pt.X) * scaleX))
	default:
		x = int(math.Round(float64(pt.X) * scaleX))
	}
	return contract.Point{X: clampInt(x, 0, actualW-1), Y: clampInt(y, 0, actualH-1)}
}

// MapRect converts a reference ROI rectangle into actual frame bounds.
func (v Viewport) MapRect(rc contract.Rect, actualW, actualH int, anchor contract.AnchorMode) contract.Rect {
	if actualW <= 0 || actualH <= 0 || (actualW == v.RefW && actualH == v.RefH) {
		return rc
	}
	tl := v.MapPoint(contract.Point{X: rc.X, Y: rc.Y}, actualW, actualH, anchor)
	scaleY := v.ScaleY(actualH)
	wScale := scaleY
	if anchor == contract.AnchorProportional {
		wScale = float64(actualW) / float64(v.RefW)
	}
	w := max(int(math.Round(float64(rc.W)*wScale)), 1)
	h := max(int(math.Round(float64(rc.H)*scaleY)), 1)
	if tl.X+w > actualW {
		w = max(actualW-tl.X, 1)
	}
	if tl.Y+h > actualH {
		h = max(actualH-tl.Y, 1)
	}
	return contract.Rect{X: tl.X, Y: tl.Y, W: w, H: h}
}

// AssertClickSafe is retained for caller compatibility; blanket top-right pixel bans are removed.
// Safety is enforced semantically via DetectSafetyRedlineText / AssertTextSafe.
func (v Viewport) AssertClickSafe(_, _, _, _ int, _ bool) error {
	return nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// SafetyRedlineCategory 表示「不付费，不抽卡」安全红线的语义拦截类别。
type SafetyRedlineCategory string

const (
	RedlinePayment SafetyRedlineCategory = "payment"
	RedlineGacha   SafetyRedlineCategory = "gacha"
)

type SafetyRedlineMatch struct {
	Category SafetyRedlineCategory
	Keyword  string
}

var coreGachaKeywords = []string{
	"破幕1次",
	"破幕10次",
}

var corePaymentKeywords = []string{
	"哲人石",
	"哲石炼取",
	"礼包中心",
	"¥",
	"￥",
	"$",
}

func normalizeRedlineText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// DetectSafetyRedlineText checks OCR text strictly against payment/gacha keywords
// (core built-in keywords plus data/locales/terms.json when loaded).
func DetectSafetyRedlineText(text string, allowMonthlyCardClaim bool) (SafetyRedlineMatch, bool) {
	norm := normalizeRedlineText(text)
	if norm == "" {
		return SafetyRedlineMatch{}, false
	}
	for _, kw := range coreGachaKeywords {
		if nk := normalizeRedlineText(kw); nk != "" && strings.Contains(norm, nk) {
			return SafetyRedlineMatch{Category: RedlineGacha, Keyword: kw}, true
		}
	}
	for _, kw := range AllLocaleTerms("safety.gacha") {
		if nk := normalizeRedlineText(kw); nk != "" && strings.Contains(norm, nk) {
			return SafetyRedlineMatch{Category: RedlineGacha, Keyword: kw}, true
		}
	}
	for _, kw := range corePaymentKeywords {
		if kw == "¥" || kw == "￥" || kw == "$" {
			if strings.Contains(text, kw) {
				return SafetyRedlineMatch{Category: RedlinePayment, Keyword: kw}, true
			}
			continue
		}
		if nk := normalizeRedlineText(kw); nk != "" && strings.Contains(norm, nk) {
			return SafetyRedlineMatch{Category: RedlinePayment, Keyword: kw}, true
		}
	}
	for _, kw := range AllLocaleTerms("safety.payment") {
		if nk := normalizeRedlineText(kw); nk != "" && strings.Contains(norm, nk) {
			return SafetyRedlineMatch{Category: RedlinePayment, Keyword: kw}, true
		}
	}
	if !allowMonthlyCardClaim {
		for _, kw := range AllLocaleTerms("safety.monthly_card") {
			if nk := normalizeRedlineText(kw); nk != "" && strings.Contains(norm, nk) {
				return SafetyRedlineMatch{Category: RedlinePayment, Keyword: kw}, true
			}
		}
	}
	return SafetyRedlineMatch{}, false
}

// AssertTextSafe 若文本命中付费或抽卡红线，立即返回 ErrSafetyRedlineBlocked（退出码 4）。
func AssertTextSafe(text string, allowMonthlyCardClaim bool) error {
	if match, hit := DetectSafetyRedlineText(text, allowMonthlyCardClaim); hit {
		return contract.NewFault(
			contract.ErrSafetyRedlineBlocked,
			fmt.Sprintf("文本命中%s安全红线关键词 %q", match.Category, match.Keyword),
		)
	}
	return nil
}
