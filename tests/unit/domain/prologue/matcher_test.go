package prologue_test

import (
	"image"
	"image/draw"
	"path/filepath"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/domain/prologue"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

func TestPrologue_LocalTemplateBankAccuracyAndSpeed(t *testing.T) {
	resRoot := filepath.Clean(filepath.Join("..", "..", "..", "..", "assets", "resource"))
	bank := prologue.LoadTemplateBank(resRoot, "zh_cn")
	if bank.Count() < 12 {
		t.Fatalf("expected >=12 preloaded prologue templates, got %d", bank.Count())
	}

	canvas := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fKey, err := vision.LoadImageRGBA(filepath.Join(resRoot, "base", "image", "prologue", "f_keycap.png"))
	if err != nil {
		t.Fatal(err)
	}
	// 在窄交互 ROI 内的 (620, 366) 与宽钩爪 ROI 内的 (593, 209) 分别贴入 F 键帽模板。
	draw.Draw(canvas, fKey.Bounds().Add(image.Pt(620, 366)), fKey, image.Point{}, draw.Src)

	t0 := time.Now()
	box, score := bank.MatchBest(canvas, contract.RectFromArray(prologue.NarrowInteractROI), 0.80, false, "f_keycap", "f_interact", "f_interact_en")
	narrowDur := time.Since(t0)
	if box.Empty() || score < 0.95 {
		t.Fatalf("narrow interact match failed: box=%+v score=%.3f", box, score)
	}
	if box.X != 620 || box.Y != 366 {
		t.Fatalf("narrow match box = (%d,%d), want (620,366)", box.X, box.Y)
	}

	wideCanvas := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	draw.Draw(wideCanvas, fKey.Bounds().Add(image.Pt(593, 209)), fKey, image.Point{}, draw.Src)
	t1 := time.Now()
	wBox, wScore := bank.MatchBest(wideCanvas, contract.Rect{X: 350, Y: 80, W: 700, H: 460}, 0.80, false, "f_keycap", "f_grapple", "f_grapple_en", "f_ascent_en")
	wideDur := time.Since(t1)
	if wBox.Empty() || wScore < 0.95 {
		t.Fatalf("wide grapple match failed: box=%+v score=%.3f", wBox, wScore)
	}
	if wBox.X != 593 || wBox.Y != 209 {
		t.Fatalf("wide match box = (%d,%d), want (593,209)", wBox.X, wBox.Y)
	}
	t.Logf("local template match timing: narrow=%v wide_700x460=%v", narrowDur, wideDur)
}

func TestPrologue_OptionsResolvedCombatMode(t *testing.T) {
	if got := (prologue.Options{}).ResolvedCombatMode(); got != c3.CombatModeSimplifiedAssist {
		t.Fatalf("default combat mode = %q, want simplified_assist", got)
	}
	if got := (prologue.Options{CombatMode: "classic_rotation"}).ResolvedCombatMode(); got != c3.CombatModeClassicRotation {
		t.Fatalf("explicit classic_rotation = %q", got)
	}
	f := false
	if got := (prologue.Options{SimplifiedCombat: &f}).ResolvedCombatMode(); got != c3.CombatModeClassicRotation {
		t.Fatalf("simplified_combat=false -> %q, want classic_rotation", got)
	}
}
