package ariadne

import (
	"image"
	"sync"

	maa "github.com/MaaXYZ/maa-framework-go/v4"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/config"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

const (
	interruptGridW = 32
	interruptGridH = 18
)

// InterruptGateRecognition 实现 InSceneInterruptGate CustomRecognition。
// Interface_InScene_Interrupts 的全量 OCR 中断检查成本很高（实测 1.5–8s/次），
// 这里用低分辨率帧指纹做边沿门控：只有画面相对上次实际执行全量检查时发生显著变化，
// 才放行后续中断处理器；画面静止时直接未命中，避免在轮询循环中反复全量 OCR。
type InterruptGateRecognition struct {
	cfg   config.Snapshot
	paths platform.Paths
	diag  *platform.DiagStream

	mu      sync.Mutex
	lastSig [interruptGridW * interruptGridH]uint8
	valid   bool
}

func NewInterruptGateRecognition(cfg config.Snapshot, paths platform.Paths, diag *platform.DiagStream) *InterruptGateRecognition {
	return &InterruptGateRecognition{cfg: cfg, paths: paths, diag: diag}
}

var _ maa.CustomRecognitionRunner = (*InterruptGateRecognition)(nil)

func (g *InterruptGateRecognition) Run(ctx *maa.Context, arg *maa.CustomRecognitionArg) (*maa.CustomRecognitionResult, bool) {
	var img *image.RGBA
	if arg != nil && arg.Img != nil {
		img = vision.ToRGBA(arg.Img)
	} else {
		sess, err := platform.NewSession(ctx, g.cfg, g.paths, g.diag)
		if err != nil {
			return nil, false
		}
		capImg, capErr := sess.Capture()
		if capErr != nil || capImg == nil {
			return nil, false
		}
		img = capImg
	}
	sig := interruptFrameSignature(img)
	g.mu.Lock()
	changed := false
	if !g.valid {
		changed = true
		g.valid = true
	} else {
		changed, _, _ = interruptSignatureChanged(g.lastSig, sig)
	}
	if changed {
		g.lastSig = sig
	}
	g.mu.Unlock()
	if !changed {
		return nil, false
	}
	return &maa.CustomRecognitionResult{
		Box:    maa.Rect{0, 0, 1, 1},
		Detail: `{"gate":"frame_changed"}`,
	}, true
}

// interruptFrameSignature 将整帧按 32x18 网格降采样为灰度均值指纹。
func interruptFrameSignature(img *image.RGBA) [interruptGridW * interruptGridH]uint8 {
	var sig [interruptGridW * interruptGridH]uint8
	if img == nil {
		return sig
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return sig
	}
	for gy := range interruptGridH {
		y0 := gy * h / interruptGridH
		y1 := max((gy+1)*h/interruptGridH, y0+1)
		yStep := max((y1-y0)/4, 1)
		for gx := range interruptGridW {
			x0 := gx * w / interruptGridW
			x1 := max((gx+1)*w/interruptGridW, x0+1)
			xStep := max((x1-x0)/4, 1)
			var sum, count int
			for y := y0; y < y1 && y < b.Dy(); y += yStep {
				for x := x0; x < x1 && x < b.Dx(); x += xStep {
					c := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
					luma := (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000
					sum += luma
					count++
				}
			}
			if count > 0 {
				sig[gy*interruptGridW+gx] = uint8(sum / count)
			}
		}
	}
	return sig
}

// interruptSignatureChanged 比较两帧网格指纹；亚阈值动画/数字微动不算变化，
// 只有足够比例网格出现明显亮度变化才触发全量中断检查。
func interruptSignatureChanged(prev, cur [interruptGridW * interruptGridH]uint8) (changed bool, changedCells int, meanDiff float64) {
	var sumDiff int
	for i := range prev {
		d := int(cur[i]) - int(prev[i])
		if d < 0 {
			d = -d
		}
		sumDiff += d
		if d >= 18 {
			changedCells++
		}
	}
	meanDiff = float64(sumDiff) / float64(len(prev))
	return changedCells >= 36 || meanDiff >= 8.0, changedCells, meanDiff
}
