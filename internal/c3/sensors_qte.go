package c3

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

// QTEKind 表示屏幕中央实时 QTE 提示类别。
type QTEKind string

const (
	QTENone          QTEKind = "none"
	QTEParry         QTEKind = "parry"
	QTEDodge         QTEKind = "dodge"
	QTEExecute       QTEKind = "execute"
	QTEParryPreAlert QTEKind = "parry_pre"
	QTEDodgePreAlert QTEKind = "dodge_pre"
)

// QTESensor 在 25-60Hz 频率下匹配屏幕中央纯键鼠化解/闪避/处决 QTE 图标，
// 结合局部对比度门控、两帧去抖与冷却保护。
type QTESensor struct {
	layout      Layout
	eng         *vision.Engine
	parryTpl    *vision.GrayTemplate
	dodgeTpl    *vision.GrayTemplate
	executeTpl  *vision.GrayTemplate
	lastFire    time.Time
	pendingCue  QTEKind
	pendingHits int
	pendingAt   time.Time
}

// NewQTESensor 加载 QTE 模板并创建实时 QTE 传感器。
func NewQTESensor(eng *vision.Engine, layout Layout) *QTESensor {
	qs := &QTESensor{layout: layout, eng: eng}
	if eng != nil {
		qs.parryTpl, _ = eng.LoadTemplate(layout.QTEIcons.ParryTemplate, 0)
		qs.dodgeTpl, _ = eng.LoadTemplate(layout.QTEIcons.DodgeTemplate, 0)
		if layout.QTEIcons.ExecuteTemplate != "" {
			qs.executeTpl, _ = eng.LoadTemplate(layout.QTEIcons.ExecuteTemplate, 0)
		}
	}
	return qs
}

// SetParryTemplate 注入内存构造的化解灰度模板（供离线单元测试调用）。
func (qs *QTESensor) SetParryTemplate(tpl *vision.GrayTemplate) {
	qs.parryTpl = tpl
}

// Detect 扫描当前帧中央 QTE 窗口，返回即时确认信号或预警信号。
func (qs *QTESensor) Detect(img *image.RGBA) QTEKind {
	if img == nil {
		return QTENone
	}
	cooldown := time.Duration(qs.layout.QTEIcons.CooldownMs) * time.Millisecond
	inCooldown := !qs.lastFire.IsZero() && time.Since(qs.lastFire) < cooldown

	roi := contract.RectFromArray(qs.layout.QTEIcons.ROIBox)
	tightROI := contract.Rect{X: 590, Y: 415, W: 110, H: 100}
	if qs.eng != nil && qs.eng.Session() != nil {
		b := img.Bounds()
		roi = qs.eng.Session().Viewport().MapRect(roi, b.Dx(), b.Dy(), qs.layout.QTEIcons.Anchor)
		tightROI = qs.eng.Session().Viewport().MapRect(tightROI, b.Dx(), b.Dy(), qs.layout.QTEIcons.Anchor)
	}

	match := func(tpl *vision.GrayTemplate, th float64) float64 {
		if tpl == nil || !tpl.Valid {
			return 0
		}
		if res := vision.MatchTemplateNCC(img, tightROI, tpl, th, nil, 1); res.Score >= th {
			return res.Score
		}
		coarseTh := max(th-0.18, 0.35)
		coarse := vision.MatchTemplateNCC(img, roi, tpl, coarseTh, nil, 2)
		if coarse.Score < coarseTh || coarse.Box.W <= 0 || coarse.Box.H <= 0 {
			return coarse.Score
		}
		refineROI := contract.Rect{
			X: max(roi.X, coarse.Box.X-2),
			Y: max(roi.Y, coarse.Box.Y-2),
			W: coarse.Box.W + 4,
			H: coarse.Box.H + 4,
		}
		return max(coarse.Score, vision.MatchTemplateNCC(img, refineROI, tpl, th, nil, 1).Score)
	}
	q := qs.layout.QTEIcons
	minContrast := q.MinContrastRatio
	if minContrast <= 0 {
		minContrast = 0.35
	}
	contrast := roiContrastRatio(img, roi)
	if contrast < minContrast {
		qs.pendingCue, qs.pendingHits = QTENone, 0
		return QTENone
	}
	parryScore := match(qs.parryTpl, q.ParryPreAlertThreshold)
	dodgeScore, execScore := match(qs.dodgeTpl, q.DodgePreAlertThreshold), match(qs.executeTpl, q.ExecuteThreshold)

	if !inCooldown {
		if parryScore >= 0.78 && parryScore >= dodgeScore && contrast >= 0.35 {
			qs.pendingCue, qs.pendingHits = QTENone, 0
			qs.lastFire = time.Now()
			return QTEParry
		}
		if dodgeScore >= 0.74 && dodgeScore > parryScore && contrast >= 0.35 {
			qs.pendingCue, qs.pendingHits = QTENone, 0
			qs.lastFire = time.Now()
			return QTEDodge
		}
		rawCue := QTENone
		switch {
		case parryScore >= q.ParryThreshold && parryScore >= dodgeScore:
			rawCue = QTEParry
		case dodgeScore >= q.DodgeThreshold:
			rawCue = QTEDodge
		case execScore >= q.ExecuteThreshold && q.ExecuteThreshold > 0:
			rawCue = QTEExecute
		}
		if rawCue != QTENone {
			if qs.confirmCue(rawCue) {
				qs.lastFire = time.Now()
				return rawCue
			}
			if rawCue == QTEParry {
				return QTEParryPreAlert
			}
			if rawCue == QTEDodge {
				return QTEDodgePreAlert
			}
			return QTENone
		}
		if parryScore < q.ParryPreAlertThreshold && dodgeScore < q.DodgePreAlertThreshold {
			qs.pendingCue, qs.pendingHits = QTENone, 0
		}
	}
	if parryScore >= q.ParryPreAlertThreshold {
		return QTEParryPreAlert
	}
	if dodgeScore >= q.DodgePreAlertThreshold {
		return QTEDodgePreAlert
	}
	return QTENone
}

func (qs *QTESensor) confirmCue(cue QTEKind) bool {
	need := qs.layout.QTEIcons.ConfirmFrames
	if need <= 1 {
		qs.pendingCue, qs.pendingHits = QTENone, 0
		return true
	}
	winMs := qs.layout.QTEIcons.ConfirmWindowMs
	if winMs <= 0 {
		winMs = 180
	}
	now := time.Now()
	if qs.pendingCue == cue && now.Sub(qs.pendingAt) <= time.Duration(winMs)*time.Millisecond {
		qs.pendingHits++
	} else {
		qs.pendingCue, qs.pendingHits = cue, 1
	}
	qs.pendingAt = now
	if qs.pendingHits >= need {
		qs.pendingCue, qs.pendingHits = QTENone, 0
		return true
	}
	return false
}

func roiContrastRatio(img *image.RGBA, roi contract.Rect) float64 {
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.Right(), b.Dx()), min(roi.Bottom(), b.Dy())
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	minL, maxL := 255.0, 0.0
	for y := y0; y < y1; y += 2 {
		off := y * img.Stride
		for x := x0; x < x1; x += 2 {
			p := off + x*4
			l := 0.299*float64(img.Pix[p]) + 0.587*float64(img.Pix[p+1]) + 0.114*float64(img.Pix[p+2])
			if l < minL {
				minL = l
			}
			if l > maxL {
				maxL = l
			}
		}
	}
	if maxL < 35.0 {
		return 0
	}
	return (maxL - minL) / 255.0
}

func clampFloat(v, lo, hi float64) float64 { return min(max(v, lo), hi) }
