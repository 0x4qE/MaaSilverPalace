package platform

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
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
	var hdrLen int
	var hdrStart int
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
			rd := bytes.NewReader(payload)
			if bErr := binary.Read(rd, binary.LittleEndian, &mat); bErr != nil {
				return audioTraces, visualTraces, bErr
			}
			audioTraces[idx] = mat
		} else if name[0] == 'v' && cols == 13 {
			mat := make([][13]int32, rows)
			rd := bytes.NewReader(payload)
			if bErr := binary.Read(rd, binary.LittleEndian, &mat); bErr != nil {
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
	color   SilverCueColor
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
		col := SilverCueRed
		if strings.TrimSpace(r[2]) == "yellow" {
			col = SilverCueYellow
		}
		out = append(out, cueTruthLabel{clipID: id, labelMs: ms, color: col})
	}
	return out, nil
}

func TestSilverCueGroundTruthTraces62of62(t *testing.T) {
	paths := DiscoverPaths("", "")
	cue, err := NewSilverCueHandle(paths)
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
		matched := 0
		misses := 0
		unverified := 0

		for clip := range 10 {
			var pkts []packet
			if strings.Contains(mode, "V") {
				for _, row := range vTraces[clip] {
					var z [12]int32
					copy(z[:], row[1:13])
					lvl, ok := ClassifyVisualLevels(paths, z)
					if !ok {
						t.Fatalf("ClassifyVisualLevels failed")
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
			var dets []SilverCueEvent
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

func TestSilverCueHopEquivalenceAndVisualRGBOrder(t *testing.T) {
	paths := DiscoverPaths("", "")
	a, err := NewSilverCueHandle(paths)
	if err != nil {
		t.Fatalf("NewSilverCueHandle a: %v", err)
	}
	defer a.Close()

	b, err := NewSilverCueHandle(paths)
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

	// Verify RGBA -> 320x180 RGB24 preserves R/G/B channel order: render a thin high-contrast magenta-red cross + white core flare.
	a.Reset()
	redFrame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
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
	if len(evs) != 1 || evs[0].Color != SilverCueRed || evs[0].Reason != SilverCueReasonVisual {
		t.Fatalf("unexpected visual event: %+v", evs)
	}
}

func TestSpatialLocatorLCNAndBezelCompassPhase(t *testing.T) {
	paths := DiscoverPaths("", "")

	base := image.NewRGBA(image.Rect(0, 0, 360, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 360; x++ {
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

	const trueX = 182.0
	const trueY = 175.0
	const baseScale = 2.125
	const miniCX = 127.0
	const miniCY = 95.0
	const bezelR = 55.7

	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for fy := 30; fy < 165; fy++ {
		for fx := 60; fx < 195; fx++ {
			dx := float64(fx) - miniCX
			dy := float64(fy) - miniCY
			r := math.Hypot(dx, dy)
			if r <= bezelR {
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

	pose, ok := LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 180, 180, 45)
	if !ok || pose.Valid == 0 {
		t.Fatalf("LocateMinimapLCN failed: %+v", pose)
	}
	if math.Hypot(float64(pose.X)-trueX, float64(pose.Y)-trueY) > 1.8 {
		t.Fatalf("LocateMinimapLCN error too large: got (%.2f, %.2f), want (%.2f, %.2f), pose=%+v",
			pose.X, pose.Y, trueX, trueY, pose)
	}

	phaseDeg, psr, ok := ExtractBezelCompassPhase(paths, frame, miniCX, miniCY, bezelR)
	if !ok {
		t.Fatalf("ExtractBezelCompassPhase returned false (psr=%.2f)", psr)
	}
	if math.Abs(float64(phaseDeg)-targetPhase) > 1.5 {
		t.Fatalf("ExtractBezelCompassPhase got %.2f deg (psr=%.2f), want %.2f deg", phaseDeg, psr, targetPhase)
	}
}

func TestCandidateNativePathsIncludesPortableAgentDir(t *testing.T) {
	root := t.TempDir()
	paths := Paths{InstallDir: root, MaaFWLibDir: filepath.Join(root, "maafw")}
	cands := candidateNativePaths(paths)
	want := filepath.Join(root, "agent", spNativeSharedLibName())
	if !slices.Contains(cands, want) {
		t.Fatalf("candidateNativePaths missing portable agent library %q in %v", want, cands)
	}
}

func TestSpatialLocatorCachedLCNSpeedUnder10msAtR90(t *testing.T) {
	paths := DiscoverPaths("", "")
	base := image.NewRGBA(image.Rect(0, 0, 512, 512))
	for y := 0; y < 512; y++ {
		for x := 0; x < 512; x++ {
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
	const (
		trueX     = 264.0
		trueY     = 258.0
		baseScale = 2.125
		miniCX    = 127.0
		miniCY    = 95.0
		bezelR    = 55.7
	)
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for fy := 30; fy < 165; fy++ {
		for fx := 60; fx < 195; fx++ {
			dx := float64(fx) - miniCX
			dy := float64(fy) - miniCY
			if math.Hypot(dx, dy) <= bezelR {
				bx := min(max(int(math.Round(trueX+dx*baseScale)), 0), 511)
				by := min(max(int(math.Round(trueY+dy*baseScale)), 0), 511)
				frame.SetRGBA(fx, fy, base.RGBAAt(bx, by))
			}
		}
	}
	// Warm basemap LCN cache once.
	if pose, ok := LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 256, 256, 90); !ok || pose.Valid == 0 {
		t.Fatalf("warmup LocateMinimapLCN failed: %+v", pose)
	}
	const runsPerBatch = 5
	bestBatchMs := math.MaxFloat64
	var lastPose MinimapPose
	for range 4 {
		start := time.Now()
		for range runsPerBatch {
			var ok bool
			lastPose, ok = LocateMinimapLCN(paths, base, frame, miniCX, miniCY, bezelR, baseScale, 256, 256, 90)
			if !ok || lastPose.Valid == 0 {
				t.Fatalf("LocateMinimapLCN failed during timed run: %+v", lastPose)
			}
		}
		batchAvg := float64(time.Since(start).Microseconds()) / 1000.0 / float64(runsPerBatch)
		if batchAvg < bestBatchMs {
			bestBatchMs = batchAvg
		}
	}
	avgMs := bestBatchMs
	t.Logf("LocateMinimapLCN(r=90, 512x512 cached) avg = %.2f ms, pose=(%.2f, %.2f), corr=%.3f",
		avgMs, lastPose.X, lastPose.Y, lastPose.Correlation)
	if avgMs >= 10.0 {
		t.Fatalf("expected cached LocateMinimapLCN(r=90) < 10ms, got %.2f ms", avgMs)
	}
	if math.Hypot(float64(lastPose.X)-trueX, float64(lastPose.Y)-trueY) > 1.8 {
		t.Fatalf("LocateMinimapLCN(r=90) error > 1.8px: got (%.2f, %.2f), want (%.2f, %.2f)",
			lastPose.X, lastPose.Y, trueX, trueY)
	}
}

func TestSilverCueProcessAudioLifecycleNoDanglingWrite(t *testing.T) {
	paths := DiscoverPaths("", "")
	for range 8 {
		cue, err := NewSilverCueHandle(paths)
		if err != nil {
			t.Fatalf("NewSilverCueHandle: %v", err)
		}
		// Non-Windows stub immediately signals failure and joins cleanly through heap CaptureSync.
		_ = cue.StartProcessAudio(12345)
		cue.StopProcessAudio()
		cue.Close()
	}
}
