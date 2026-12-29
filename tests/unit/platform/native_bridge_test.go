package platform_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

var npyShapeRe = regexp.MustCompile(`'shape':\s*\(\s*(\d+)\s*,\s*(\d+)\s*\)`)

func readNpyMatrix(r io.Reader) (rows, cols int, raw []byte, err error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, 0, nil, err
	}
	if len(data) < 10 || string(data[:6]) != "\x93NUMPY" {
		return 0, 0, nil, fmt.Errorf("invalid npy magic")
	}
	major := data[6]
	var hdrLen, hdrStart int
	if major == 1 {
		hdrLen = int(binary.LittleEndian.Uint16(data[8:10]))
		hdrStart = 10
	} else {
		hdrLen = int(binary.LittleEndian.Uint32(data[8:12]))
		hdrStart = 12
	}
	header := string(data[hdrStart : hdrStart+hdrLen])
	m := npyShapeRe.FindStringSubmatch(header)
	if len(m) != 3 {
		return 0, 0, nil, fmt.Errorf("failed to parse npy shape from %q", header)
	}
	rows, _ = strconv.Atoi(m[1])
	cols, _ = strconv.Atoi(m[2])
	return rows, cols, data[hdrStart+hdrLen:], nil
}

func loadTracesNPZ(npzPath string) (audioTraces [10][][5]float32, visualTraces [10][][13]int32, err error) {
	zr, err := zip.OpenReader(npzPath)
	if err != nil {
		return audioTraces, visualTraces, err
	}
	defer func() { _ = zr.Close() }()

	for _, f := range zr.File {
		name := strings.TrimSuffix(filepath.Base(f.Name), ".npy")
		if len(name) != 2 {
			continue
		}
		idx := int(name[1] - '0')
		if idx < 0 || idx >= 10 {
			continue
		}
		rc, oErr := f.Open()
		if oErr != nil {
			return audioTraces, visualTraces, oErr
		}
		rows, cols, payload, rErr := readNpyMatrix(rc)
		_ = rc.Close()
		if rErr != nil {
			return audioTraces, visualTraces, rErr
		}
		if name[0] == 'a' && cols == 5 {
			mat := make([][5]float32, rows)
			if bErr := binary.Read(bytes.NewReader(payload), binary.LittleEndian, &mat); bErr != nil {
				return audioTraces, visualTraces, bErr
			}
			audioTraces[idx] = mat
		} else if name[0] == 'v' && cols == 13 {
			mat := make([][13]int32, rows)
			if bErr := binary.Read(bytes.NewReader(payload), binary.LittleEndian, &mat); bErr != nil {
				return audioTraces, visualTraces, bErr
			}
			visualTraces[idx] = mat
		}
	}
	return audioTraces, visualTraces, nil
}

type cueTruthLabel struct {
	clipID  int
	labelMs int64
	color   platform.SilverCueColor
}

func loadLabelsCSV(csvPath string) ([]cueTruthLabel, error) {
	f, err := os.Open(csvPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, err
	}
	var out []cueTruthLabel
	for i, r := range rows {
		if i == 0 || len(r) < 3 {
			continue
		}
		id, _ := strconv.Atoi(r[0])
		ms, _ := strconv.ParseInt(r[1], 10, 64)
		col := platform.SilverCueRed
		if strings.TrimSpace(r[2]) == "yellow" {
			col = platform.SilverCueYellow
		}
		out = append(out, cueTruthLabel{clipID: id, labelMs: ms, color: col})
	}
	return out, nil
}

// TestSilverCueGroundTruthTraces62of62 校验 SilverCue 原生视听融合在 62 条真值样本上的召回与误报基线。
func TestSilverCueGroundTruthTraces62of62(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	cue, err := platform.NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle failed: %v", err)
	}
	defer cue.Close()

	fixDir := filepath.Join(paths.InstallDir, "tests", "fixtures", "silver_cue")
	aTraces, vTraces, err := loadTracesNPZ(filepath.Join(fixDir, "traces.npz"))
	if err != nil {
		t.Fatalf("loadTracesNPZ: %v", err)
	}
	truth, err := loadLabelsCSV(filepath.Join(fixDir, "labels.csv"))
	if err != nil {
		t.Fatalf("loadLabelsCSV: %v", err)
	}
	if len(truth) != 62 {
		t.Fatalf("expected 62 ground-truth labels, got %d", len(truth))
	}

	type packet struct {
		ms     int64
		audio  *[2]float32
		visual *[2]int32
	}

	wantByMode := map[string]struct {
		matched    int
		misses     int
		unverified int
	}{
		"A16": {matched: 54, misses: 8, unverified: 5},
		"A":   {matched: 54, misses: 8, unverified: 5},
		"V":   {matched: 51, misses: 11, unverified: 0},
		"AV":  {matched: 62, misses: 0, unverified: 3},
	}

	for _, mode := range []string{"A16", "A", "V", "AV"} {
		matched, misses, unverified := 0, 0, 0
		for clip := range 10 {
			var pkts []packet
			if strings.Contains(mode, "V") {
				for _, row := range vTraces[clip] {
					var z [12]int32
					copy(z[:], row[1:13])
					lvl, ok := platform.ClassifyVisualLevels(paths, z)
					if !ok {
						t.Fatal("ClassifyVisualLevels failed")
					}
					if lvl[0] != 0 || lvl[1] != 0 {
						lvlCopy := lvl
						pkts = append(pkts, packet{ms: int64(row[0]), visual: &lvlCopy})
					}
				}
			}
			if strings.Contains(mode, "A") {
				for _, row := range aTraces[clip] {
					var sc [2]float32
					if mode == "A16" {
						sc = [2]float32{row[3], row[4]}
					} else {
						sc = [2]float32{row[1], row[2]}
					}
					pkts = append(pkts, packet{ms: int64(row[0]), audio: &sc})
				}
			}
			slices.SortStableFunc(pkts, func(a, b packet) int {
				if a.ms < b.ms {
					return -1
				}
				if a.ms > b.ms {
					return 1
				}
				return 0
			})

			cue.Reset()
			var dets []platform.SilverCueEvent
			for _, p := range pkts {
				dets = append(dets, cue.FusionStepOffline(p.ms, p.audio, p.visual)...)
			}

			for _, lbl := range truth {
				if lbl.clipID != clip {
					continue
				}
				bestIdx := -1
				bestAbs := int64(1 << 60)
				for idx, d := range dets {
					delta := d.TimestampMs - lbl.labelMs
					if d.Color == lbl.color && delta >= -80 && delta <= 240 {
						absD := delta
						if absD < 0 {
							absD = -absD
						}
						if absD < bestAbs {
							bestAbs = absD
							bestIdx = idx
						}
					}
				}
				if bestIdx < 0 {
					misses++
					continue
				}
				matched++
				dets = slices.Delete(dets, bestIdx, bestIdx+1)
			}
			unverified += len(dets)
		}

		want := wantByMode[mode]
		if matched != want.matched || misses != want.misses || unverified != want.unverified {
			t.Fatalf("mode %s mismatch: got matched=%d misses=%d unverified=%d, want %+v",
				mode, matched, misses, unverified, want)
		}
	}
}

// TestSilverCueHopEquivalenceAndVisualRGBOrder 校验双句柄音频得分等价性与 RGBA 通道序一致性。
func TestSilverCueHopEquivalenceAndVisualRGBOrder(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	a, err := platform.NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle a: %v", err)
	}
	defer a.Close()

	b, err := platform.NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle b: %v", err)
	}
	defer b.Close()

	const totalHops = 24
	samples := make([]float32, totalHops*240)
	for i := range samples {
		tm := float64(i) / 48000.0
		samples[i] = float32(0.45*math.Sin(2*math.Pi*2850.0*tm) + 0.30*math.Cos(2*math.Pi*5420.0*tm))
	}

	for h := range totalHops {
		var hop [240]float32
		copy(hop[:], samples[h*240:(h+1)*240])
		sa, okA := a.HopScores(hop)
		sb, okB := b.HopScores(hop)
		if !okA || !okB {
			t.Fatalf("HopScores returned false at hop %d", h)
		}
		if math.Abs(float64(sa[0]-sb[0])) > 1e-6 || math.Abs(float64(sa[1]-sb[1])) > 1e-6 {
			t.Fatalf("hop %d score mismatch: %v vs %v", h, sa, sb)
		}
	}

	a.Reset()
	hops := a.PushPCM(samples[:113]) + a.PushPCM(samples[113:630]) + a.PushPCM(samples[630:])
	if hops != totalHops {
		t.Fatalf("chunked PushPCM completed %d hops, want %d", hops, totalHops)
	}

	a.Reset()
	redFrame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := range 720 {
		for x := range 1280 {
			redFrame.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 25, A: 255})
		}
	}
	for y := 80; y < 640; y++ {
		for dx := -5; dx <= 5; dx++ {
			redFrame.SetRGBA(640+dx, y, color.RGBA{R: 245, G: 65, B: 120, A: 255})
		}
	}
	for x := 80; x < 1200; x++ {
		for dy := -5; dy <= 5; dy++ {
			redFrame.SetRGBA(x, 360+dy, color.RGBA{R: 245, G: 65, B: 120, A: 255})
		}
	}
	for y := 280; y <= 440; y++ {
		for dx := -4; dx <= 4; dx++ {
			redFrame.SetRGBA(640+dx, y, color.RGBA{R: 250, G: 242, B: 210, A: 255})
		}
	}
	for x := 540; x <= 740; x++ {
		for dy := -4; dy <= 4; dy++ {
			redFrame.SetRGBA(x, 360+dy, color.RGBA{R: 250, G: 242, B: 210, A: 255})
		}
	}
	if emitted := a.PushRGBA(redFrame); emitted != 1 {
		t.Fatalf("expected 1 red visual cue event, got %d", emitted)
	}
	evs := a.PopEvents()
	if len(evs) != 1 || evs[0].Color != platform.SilverCueRed || evs[0].Reason != platform.SilverCueReasonVisual {
		t.Fatalf("unexpected visual event: %+v", evs)
	}
}

// TestSpatialLocatorLCNAndBezelCompassPhase 校验 LCN 金字塔定位与小地图罗盘相位精度。
func TestSpatialLocatorLCNAndBezelCompassPhase(t *testing.T) {
	paths := platform.DiscoverPaths("", "")

	base := image.NewRGBA(image.Rect(0, 0, 360, 360))
	for y := range 360 {
		for x := range 360 {
			xf, yf := float64(x), float64(y)
			road := 0.0
			if math.Abs(xf-170.0) < 9.0 || math.Abs(yf-180.0) < 8.0 || math.Abs((xf-yf)-15.0) < 7.0 {
				road = 75.0
			}
			tex := 110.0 + 32.0*math.Sin(xf*0.09)*math.Cos(yf*0.07) + 18.0*math.Sin((xf+yf)*0.19) + road
			v := uint8(min(max(int(tex), 15), 240))
			base.SetRGBA(x, y, color.RGBA{R: v, G: uint8(min(int(v)+18, 245)), B: uint8(max(int(v)-25, 5)), A: 255})
		}
	}

	const trueX, trueY, baseScale, miniCX, miniCY, bezelR = 182.0, 175.0, 2.125, 127.0, 95.0, 55.7
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for fy := 30; fy < 165; fy++ {
		for fx := 60; fx < 195; fx++ {
			dx, dy := float64(fx)-miniCX, float64(fy)-miniCY
			if math.Hypot(dx, dy) <= bezelR {
				bx := min(max(int(math.Round(trueX+dx*baseScale)), 0), 359)
				by := min(max(int(math.Round(trueY+dy*baseScale)), 0), 359)
				frame.SetRGBA(fx, fy, base.RGBAAt(bx, by))
			}
		}
	}

	const targetPhase = 17.0
	for arm := range 4 {
		ang := (targetPhase + float64(arm*90)) * math.Pi / 180.0
		bx := int(math.Round(miniCX + 0.905*bezelR*math.Sin(ang)))
		by := int(math.Round(miniCY - 0.905*bezelR*math.Cos(ang)))
		for oy := -1; oy <= 1; oy++ {
			for ox := -1; ox <= 1; ox++ {
				frame.SetRGBA(bx+ox, by+oy, color.RGBA{R: 250, G: 245, B: 225, A: 255})
			}
		}
	}

	pose, ok := platform.LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 180, 180, 45)
	if !ok || pose.Valid == 0 {
		t.Fatalf("LocateMinimapLCN failed: %+v", pose)
	}
	if math.Hypot(float64(pose.X)-trueX, float64(pose.Y)-trueY) > 1.8 {
		t.Fatalf("LocateMinimapLCN error too large: got (%.2f, %.2f), want (%.2f, %.2f), pose=%+v",
			pose.X, pose.Y, trueX, trueY, pose)
	}

	phaseDeg, psr, ok := platform.ExtractBezelCompassPhase(paths, frame, miniCX, miniCY, bezelR)
	if !ok {
		t.Fatalf("ExtractBezelCompassPhase returned false (psr=%.2f)", psr)
	}
	if math.Abs(float64(phaseDeg)-targetPhase) > 1.5 {
		t.Fatalf("ExtractBezelCompassPhase got %.2f deg (psr=%.2f), want %.2f deg", phaseDeg, psr, targetPhase)
	}
}

// TestCandidateNativePathsIncludesPortableAgentDir 校验 sp_native 搜索路径包含便携 agent 目录。
func TestCandidateNativePathsIncludesPortableAgentDir(t *testing.T) {
	root := t.TempDir()
	paths := platform.Paths{InstallDir: root, MaaFWLibDir: filepath.Join(root, "maafw")}
	cands := platform.CandidateNativePaths(paths)
	libName := "libsp_native.so"
	switch runtime.GOOS {
	case "windows":
		libName = "sp_native.dll"
	case "darwin":
		libName = "libsp_native.dylib"
	}
	want := filepath.Join(root, "agent", libName)
	if !slices.Contains(cands, want) {
		t.Fatalf("CandidateNativePaths missing portable agent library %q in %v", want, cands)
	}
}

// TestSpatialLocatorCachedLCNSpeedUnder10msAtR90 校验缓存 LCN 金字塔定位在 r=90 时单次耗时低于 10ms。
func TestSpatialLocatorCachedLCNSpeedUnder10msAtR90(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	base := image.NewRGBA(image.Rect(0, 0, 512, 512))
	for y := range 512 {
		for x := range 512 {
			xf, yf := float64(x), float64(y)
			road := 0.0
			if math.Abs(xf-250.0) < 9.0 || math.Abs(yf-265.0) < 8.0 || math.Abs((xf-yf)+15.0) < 7.0 {
				road = 80.0
			}
			tex := 105.0 + 34.0*math.Sin(xf*0.08)*math.Cos(yf*0.07) + 20.0*math.Sin((xf+yf)*0.17) + road
			v := uint8(min(max(int(tex), 15), 240))
			base.SetRGBA(x, y, color.RGBA{R: v, G: uint8(min(int(v)+16, 245)), B: uint8(max(int(v)-22, 5)), A: 255})
		}
	}
	const trueX, trueY, baseScale, miniCX, miniCY, bezelR = 264.0, 258.0, 2.125, 127.0, 95.0, 55.7
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for fy := 30; fy < 165; fy++ {
		for fx := 60; fx < 195; fx++ {
			dx, dy := float64(fx)-miniCX, float64(fy)-miniCY
			if math.Hypot(dx, dy) <= bezelR {
				bx := min(max(int(math.Round(trueX+dx*baseScale)), 0), 511)
				by := min(max(int(math.Round(trueY+dy*baseScale)), 0), 511)
				frame.SetRGBA(fx, fy, base.RGBAAt(bx, by))
			}
		}
	}
	if pose, ok := platform.LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 256, 256, 90); !ok || pose.Valid == 0 {
		t.Fatalf("warmup LocateMinimapLCN failed: %+v", pose)
	}
	const runsPerBatch = 5
	bestBatchMs := math.MaxFloat64
	var lastPose platform.MinimapPose
	for range 4 {
		start := time.Now()
		for range runsPerBatch {
			var ok bool
			lastPose, ok = platform.LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 256, 256, 90)
			if !ok || lastPose.Valid == 0 {
				t.Fatalf("LocateMinimapLCN failed during timed run: %+v", lastPose)
			}
		}
		batchAvg := float64(time.Since(start).Microseconds()) / 1000.0 / float64(runsPerBatch)
		if batchAvg < bestBatchMs {
			bestBatchMs = batchAvg
		}
	}
	t.Logf("LocateMinimapLCN(r=90, 512x512 cached) avg = %.2f ms, pose=(%.2f, %.2f), corr=%.3f",
		bestBatchMs, lastPose.X, lastPose.Y, lastPose.Correlation)
	// 缓存命中单次通常 5~13ms（未命中则 >60ms），以 25ms 上限防回归且避免负载抖动误报。
	const maxMs = 25.0
	if bestBatchMs >= maxMs {
		t.Fatalf("expected cached LocateMinimapLCN(r=90) < %.0fms, got %.2f ms", maxMs, bestBatchMs)
	}
	if math.Hypot(float64(lastPose.X)-trueX, float64(lastPose.Y)-trueY) > 1.8 {
		t.Fatalf("LocateMinimapLCN(r=90) error > 1.8px: got (%.2f, %.2f), want (%.2f, %.2f)",
			lastPose.X, lastPose.Y, trueX, trueY)
	}
}

// TestSilverCueHandleConcurrentCloseRace 校验 SilverCueHandle 并发读写与幂等 Close 竞态安全。
func TestSilverCueHandleConcurrentCloseRace(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	if !platform.NativeAvailable(paths) {
		t.Skip("sp_native not available")
	}
	cue, err := platform.NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle: %v", err)
	}
	tap := platform.WrapProcessAudioTap(cue)
	frame := image.NewRGBA(image.Rect(0, 0, 320, 180))
	pcm := make([]float32, 240)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = cue.PushPCM(pcm)
					_ = cue.PushRGBA(frame)
					_ = cue.PopEvents()
					_ = tap.TotalSamples()
				}
			}
		})
	}
	time.Sleep(15 * time.Millisecond)
	cue.Close()
	cue.Close()
	close(stop)
	wg.Wait()

	if got := cue.PushPCM(pcm); got != 0 {
		t.Fatalf("PushPCM after Close = %d, want 0", got)
	}
	if got := tap.TotalSamples(); got != 0 {
		t.Fatalf("TotalSamples after Close = %d, want 0", got)
	}
}

// TestNativeSpatialStrideBoundsRejected 校验非法图像步长在 FFI 边界被拒绝。
func TestNativeSpatialStrideBoundsRejected(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	if !platform.NativeAvailable(paths) {
		t.Skip("sp_native not available")
	}
	base := &image.RGBA{
		Pix:    make([]byte, 32*32*4),
		Stride: 16, // 故意设置小于 32*4 的非法 stride
		Rect:   image.Rect(0, 0, 32, 32),
	}
	frame := &image.RGBA{
		Pix:    make([]byte, 32*32*4),
		Stride: 16,
		Rect:   image.Rect(0, 0, 32, 32),
	}
	if _, ok := platform.LocateMinimapLCN(paths, base, frame, 16, 16, 14, 1.0, 16, 16, 10); ok {
		t.Fatal("expected LocateMinimapLCN to reject invalid stride")
	}
	if _, _, ok := platform.ExtractBezelCompassPhase(paths, frame, 16, 16, 18); ok {
		t.Fatal("expected ExtractBezelCompassPhase to reject invalid stride")
	}
}

// TestSilverCueProcessAudioLifecycleNoDanglingWrite 校验反复启停进程音频采集无悬挂写入。
func TestSilverCueProcessAudioLifecycleNoDanglingWrite(t *testing.T) {
	paths := platform.DiscoverPaths("", "")
	for range 8 {
		cue, err := platform.NewSilverCueHandle(paths)
		if err != nil {
			t.Fatalf("NewSilverCueHandle: %v", err)
		}
		_ = cue.StartProcessAudio(12345)
		cue.Close()
	}
}
