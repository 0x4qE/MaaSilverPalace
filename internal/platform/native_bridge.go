package platform

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// SilverCueColor 表示 SilverCue 识别到的闪光/提示音颜色类别。
type SilverCueColor int32

const (
	SilverCueRed    SilverCueColor = 0
	SilverCueYellow SilverCueColor = 1
)

func (c SilverCueColor) String() string {
	if c == SilverCueYellow {
		return "yellow"
	}
	return "red"
}

// SilverCueReason 表示触发边沿的首要证据来源。
type SilverCueReason int32

const (
	SilverCueReasonNone        SilverCueReason = 0
	SilverCueReasonAudio       SilverCueReason = 1
	SilverCueReasonVisual      SilverCueReason = 2
	SilverCueReasonAudioVisual SilverCueReason = 3
)

func (r SilverCueReason) String() string {
	switch r {
	case SilverCueReasonAudio:
		return "A"
	case SilverCueReasonVisual:
		return "V"
	case SilverCueReasonAudioVisual:
		return "AV"
	default:
		return ""
	}
}

// SilverCueEvent 对应 sp_native C ABI 的 sp_cue_event（16 字节对齐：int64 + int32 + int32）。
type SilverCueEvent struct {
	TimestampMs int64
	Color       SilverCueColor
	Reason      SilverCueReason
}

// MinimapPose 对应 sp_native C ABI 的 sp_minimap_pose（36 字节定长结构）。
type MinimapPose struct {
	X           float32
	Y           float32
	Scale       float32
	Correlation float32
	Exclusivity float32
	PSR         float32
	ChamferDist float32
	IsIndoor    int32
	Valid       int32
}

type spNativeTable struct {
	abiVersion               func() int32
	cueCreate                func(bankPath *byte) uintptr
	cueDestroy               func(handle uintptr)
	cueReset                 func(handle uintptr)
	cuePushPCM               func(handle uintptr, samples *float32, count int32) int32
	cueHopScores             func(handle uintptr, hop240 *float32, outScores *float32) int32
	cuePushRGBA              func(handle uintptr, rgba *byte, w, h, stride int32) int32
	cueClassifyLevels        func(lines *int32, outLevels *int32)
	cueFusionStep            func(handle uintptr, ms int64, hasAudio int32, scores *float32, hasVisual int32, levels *int32, outEvents *SilverCueEvent) int32
	cuePopEvents             func(handle uintptr, outEvents *SilverCueEvent, maxEvents int32) int32
	cueStartProcessAudio     func(handle uintptr, pid uint32) int32
	cueStopProcessAudio      func(handle uintptr)
	cueBeginRecording        func(handle uintptr)
	cueRecordedSamples       func(handle uintptr) int64
	cueWriteWAV              func(handle uintptr, wavPath *byte) int32
	locateMinimapLCN         func(base *byte, bw, bh, bs int32, frame *byte, fw, fh, fs int32, mcx, mcy, mr, bscale, scx, scy, sr float32, outPose *MinimapPose) int32
	extractBezelCompassPhase func(frame *byte, fw, fh, fs int32, mcx, mcy, br float32, outPhase, outPSR *float32) int32
}

var (
	nativeOnce sync.Once
	nativeAPI  *spNativeTable
	nativeErr  error
)

// CandidateNativePaths 返回按优先级排列的 sp_native 动态库候选搜索路径（含便携 agent 目录）。
func CandidateNativePaths(paths Paths) []string {
	libName := spNativeSharedLibName()
	var list []string
	if envPath := strings.TrimSpace(os.Getenv("SP_NATIVE_LIB_PATH")); envPath != "" {
		list = append(list, envPath)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		list = append(list, filepath.Join(filepath.Dir(exe), libName))
	}
	roots := []string{paths.InstallDir}
	if paths.MaaFWLibDir != "" {
		list = append(list, filepath.Join(paths.MaaFWLibDir, libName))
	}
	if cwd, err := os.Getwd(); err == nil {
		if detected, ok := walkUpForMarker(cwd); ok && detected != paths.InstallDir {
			roots = append(roots, detected)
		}
	}
	for _, r := range roots {
		if r == "" {
			continue
		}
		list = append(list,
			filepath.Join(r, "agent", libName),
			filepath.Join(r, "native", "build", libName),
			filepath.Join(r, "maafw", libName),
			filepath.Join(r, "bin", libName),
			filepath.Join(r, libName),
		)
	}
	return list
}

func ensureNativeLoaded(paths Paths) (*spNativeTable, error) {
	nativeOnce.Do(func() {
		var loaded uintptr
		var lastErr error
		for _, cand := range CandidateNativePaths(paths) {
			if !isFile(cand) {
				continue
			}
			h, err := openNativeLibrary(cand)
			if err == nil && h != 0 {
				loaded = h
				break
			}
			lastErr = err
		}
		if loaded == 0 {
			if lastErr != nil {
				nativeErr = lastErr
			} else {
				nativeErr = fmt.Errorf("sp_native shared library (%s) not found", spNativeSharedLibName())
			}
			return
		}

		tbl := &spNativeTable{}
		binds := []struct {
			ptr  any
			name string
		}{
			{&tbl.abiVersion, "sp_native_abi_version"},
			{&tbl.cueCreate, "sp_cue_create"},
			{&tbl.cueDestroy, "sp_cue_destroy"},
			{&tbl.cueReset, "sp_cue_reset"},
			{&tbl.cuePushPCM, "sp_cue_push_pcm"},
			{&tbl.cueHopScores, "sp_cue_hop_scores"},
			{&tbl.cuePushRGBA, "sp_cue_push_rgba"},
			{&tbl.cueClassifyLevels, "sp_cue_classify_levels"},
			{&tbl.cueFusionStep, "sp_cue_fusion_step"},
			{&tbl.cuePopEvents, "sp_cue_pop_events"},
			{&tbl.cueStartProcessAudio, "sp_cue_start_process_audio"},
			{&tbl.cueStopProcessAudio, "sp_cue_stop_process_audio"},
			{&tbl.cueBeginRecording, "sp_cue_begin_recording"},
			{&tbl.cueRecordedSamples, "sp_cue_recorded_samples"},
			{&tbl.cueWriteWAV, "sp_cue_write_wav"},
			{&tbl.locateMinimapLCN, "sp_locate_minimap_lcn"},
			{&tbl.extractBezelCompassPhase, "sp_extract_bezel_compass_phase"},
		}
		for _, b := range binds {
			if err := bindNativeSymbol(loaded, b.ptr, b.name); err != nil {
				nativeErr = err
				return
			}
		}
		if got := tbl.abiVersion(); got != 110 {
			nativeErr = fmt.Errorf("sp_native ABI mismatch: got %d, want 110", got)
			return
		}
		nativeAPI = tbl
	})
	return nativeAPI, nativeErr
}

// NativeAvailable 返回 sp_native 动态库是否已在当前运行环境就绪。
func NativeAvailable(paths Paths) bool {
	api, err := ensureNativeLoaded(paths)
	return err == nil && api != nil
}

func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// ClassifyVisualLevels 调用 sp_native 对 12 维十字线特征分级（{0, 1, 2}）。
func ClassifyVisualLevels(paths Paths, lines12 [12]int32) ([2]int32, bool) {
	var out [2]int32
	api, err := ensureNativeLoaded(paths)
	if err != nil {
		return out, false
	}
	api.cueClassifyLevels(&lines12[0], &out[0])
	return out, true
}

// LocateMinimapLCN 调用 sp_native 均值填充 LCN 多尺度抛物线亚像素定位算子。
func LocateMinimapLCN(
	paths Paths,
	basemap, frame *image.RGBA,
	miniCX, miniCY, miniRadius, baseScale, searchCX, searchCY, searchRadius float32,
) (MinimapPose, bool) {
	var pose MinimapPose
	if basemap == nil || frame == nil || len(basemap.Pix) == 0 || len(frame.Pix) == 0 {
		return pose, false
	}
	api, err := ensureNativeLoaded(paths)
	if err != nil {
		return pose, false
	}
	bb := basemap.Bounds()
	fb := frame.Bounds()
	bOff := basemap.PixOffset(bb.Min.X, bb.Min.Y)
	fOff := frame.PixOffset(fb.Min.X, fb.Min.Y)
	ok := api.locateMinimapLCN(
		&basemap.Pix[bOff], int32(bb.Dx()), int32(bb.Dy()), int32(basemap.Stride),
		&frame.Pix[fOff], int32(fb.Dx()), int32(fb.Dy()), int32(frame.Stride),
		miniCX, miniCY, miniRadius, baseScale, searchCX, searchCY, searchRadius,
		&pose,
	) != 0
	runtime.KeepAlive(basemap)
	runtime.KeepAlive(frame)
	return pose, ok
}

// ExtractBezelCompassPhase 调用 sp_native 小地图外框四重罗盘相位提取算子。
func ExtractBezelCompassPhase(
	paths Paths,
	frame *image.RGBA,
	miniCX, miniCY, bezelRadius float32,
) (phaseDeg, psr float32, ok bool) {
	if frame == nil || len(frame.Pix) == 0 {
		return 0, 0, false
	}
	api, err := ensureNativeLoaded(paths)
	if err != nil {
		return 0, 0, false
	}
	fb := frame.Bounds()
	fOff := frame.PixOffset(fb.Min.X, fb.Min.Y)
	ok = api.extractBezelCompassPhase(
		&frame.Pix[fOff], int32(fb.Dx()), int32(fb.Dy()), int32(frame.Stride),
		miniCX, miniCY, bezelRadius,
		&phaseDeg, &psr,
	) != 0
	runtime.KeepAlive(frame)
	return phaseDeg, psr, ok
}
