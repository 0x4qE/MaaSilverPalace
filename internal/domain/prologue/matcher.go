package prologue

import (
	"image"
	"path/filepath"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type localTemplate struct {
	gray      *vision.GrayTemplate
	greenMask []bool
	hasMask   bool
}

// TemplateBank 保存预加载至内存的序章灰度模板与绿幕掩码集合。
type TemplateBank struct {
	items map[string]*localTemplate
}

// Count 返回已成功预加载的本地模板数量。
func (b *TemplateBank) Count() int {
	if b == nil {
		return 0
	}
	return len(b.items)
}

var prologueTemplateNames = []string{
	"combat_e_icon",
	"f_ascent_en",
	"f_grapple",
	"f_grapple_en",
	"f_interact",
	"f_interact_en",
	"f_keycap",
	"interaction_frame",
	"page_next",
	"skip_button",
	"skip_confirm",
	"skip_confirm_en",
	"tutorial_confirm",
	"tutorial_confirm_frame",
	"world_alt",
	"world_tab",
}

// LoadTemplateBank 启动时一次性将 prologue/*.png 载入 Go 内存，
// 替代每帧多次跨进程 IPC 传整张 720p 图像调用 TemplateMatch。
func LoadTemplateBank(resRoot, activeLocale string) *TemplateBank {
	bank := &TemplateBank{items: make(map[string]*localTemplate, len(prologueTemplateNames))}
	if resRoot == "" {
		return bank
	}
	dirs := []string{filepath.Join(resRoot, "base", "image", "prologue")}
	if activeLocale == "en_us" {
		dirs = append([]string{filepath.Join(resRoot, "en_us", "image", "prologue")}, dirs...)
	}
	for _, name := range prologueTemplateNames {
		for _, dir := range dirs {
			pic, err := vision.LoadImageRGBA(filepath.Join(dir, name+".png"))
			if err != nil || pic == nil {
				continue
			}
			tpl := vision.NewGrayTemplate(pic, 0)
			if tpl == nil || !tpl.Valid {
				continue
			}
			mask, hasMask := buildGreenMask(pic)
			bank.items[name] = &localTemplate{gray: tpl, greenMask: mask, hasMask: hasMask}
			break
		}
	}
	return bank
}

func buildGreenMask(src *image.RGBA) ([]bool, bool) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	mask := make([]bool, w*h)
	hasMaskedOut := false
	for y := range h {
		off := y * src.Stride
		row := y * w
		for x := range w {
			p := off + x*4
			if src.Pix[p] == 0 && src.Pix[p+1] == 255 && src.Pix[p+2] == 0 {
				hasMaskedOut = true
				continue
			}
			mask[row+x] = true
		}
	}
	if !hasMaskedOut {
		return nil, false
	}
	return mask, true
}

// MatchBest 在指定 ROI 内按候选模板依次执行本地 NCC 匹配并返回最高分命中框。
func (b *TemplateBank) MatchBest(img *image.RGBA, roi contract.Rect, threshold float64, greenMask bool, filenames ...string) (contract.Rect, float64) {
	if b == nil || img == nil {
		return contract.Rect{}, 0
	}
	var bestBox contract.Rect
	bestScore := -1.0
	for _, name := range filenames {
		lt := b.items[name]
		if lt == nil || lt.gray == nil || !lt.gray.Valid {
			continue
		}
		var res vision.MatchResult
		if greenMask && lt.hasMask {
			res = vision.MatchTemplateNCCMasked(img, lt.gray, lt.greenMask, roi, threshold, 1, nil)
		} else {
			res = vision.MatchTemplateNCC(img, roi, lt.gray, threshold, nil, 1)
		}
		if res.Hit && res.Score > bestScore {
			bestScore = res.Score
			bestBox = res.Box
		}
	}
	if bestScore >= threshold {
		return bestBox, bestScore
	}
	return contract.Rect{}, bestScore
}

func countGrayPixelsInRange(img *image.RGBA, roi contract.Rect, minVal, maxVal int) int {
	if img == nil || roi.Empty() {
		return 0
	}
	b := img.Bounds()
	x0, y0 := max(roi.X, 0), max(roi.Y, 0)
	x1, y1 := min(roi.Right(), b.Dx()), min(roi.Bottom(), b.Dy())
	cnt := 0
	for y := y0; y < y1; y++ {
		off := y * img.Stride
		for x := x0; x < x1; x++ {
			p := off + x*4
			r, g, bl := int(img.Pix[p]), int(img.Pix[p+1]), int(img.Pix[p+2])
			if r >= minVal && r <= maxVal && g >= minVal && g <= maxVal && bl >= minVal && bl <= maxVal {
				cnt++
			}
		}
	}
	return cnt
}
