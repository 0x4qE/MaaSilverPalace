package ariadne_test

import (
	"image"
	"image/color"
	"testing"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/ariadne"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

func solidFrame(v uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

func TestInterruptGateEdgeTriggeredByFrameChange(t *testing.T) {
	g := ariadne.NewInterruptGateRecognition(config.Snapshot{}, platform.Paths{}, nil)
	a := &maa.CustomRecognitionArg{Img: solidFrame(40)}
	b := &maa.CustomRecognitionArg{Img: solidFrame(41)}
	c := &maa.CustomRecognitionArg{Img: solidFrame(160)}

	// 首帧必须放行一次完整的中断检查。
	if _, ok := g.Run(nil, a); !ok {
		t.Fatal("first frame should trigger full interrupt check")
	}
	// 同一画面（含 1 级亮度微动）应跳过重复全量 OCR。
	if _, ok := g.Run(nil, a); ok {
		t.Fatal("unchanged frame should be skipped")
	}
	if _, ok := g.Run(nil, b); ok {
		t.Fatal("tiny fluctuation should be skipped")
	}
	// 明显变化（如弹窗/红线/加载页出现）必须重新放行检查。
	if _, ok := g.Run(nil, c); !ok {
		t.Fatal("large frame change should trigger interrupt check")
	}
}
