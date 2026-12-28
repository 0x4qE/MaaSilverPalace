package platform

import (
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"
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
	cueResizeRGBA            func(rgba *byte, w, h, stride int32, outRGB *byte)
	cueExtractLines          func(rgb *byte, stride int32, outLines *int32)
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

func candidateNativePaths(paths Paths) []string {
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
		for _, cand := range candidateNativePaths(paths) {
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
			{&tbl.cueResizeRGBA, "sp_cue_resize_rgba_to_rgb320x180"},
			{&tbl.cueExtractLines, "sp_cue_extract_lines_rgb320x180"},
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

// SilverCueHandle 托管单个游戏会话的 C++ SilverCue 视听融合实例。
type SilverCueHandle struct {
	mu     sync.RWMutex
	api    *spNativeTable
	handle uintptr
}

// NewSilverCueHandle 加载 data/silver_cue/bank.f32 并创建原生 SilverCue 实例。
func NewSilverCueHandle(paths Paths) (*SilverCueHandle, error) {
	api, err := ensureNativeLoaded(paths)
	if err != nil {
		return nil, err
	}
	bankPath := paths.DataPath("silver_cue", "bank.f32")
	if !isFile(bankPath) {
		if cwd, gErr := os.Getwd(); gErr == nil {
			if root, ok := walkUpForMarker(cwd); ok {
				alt := filepath.Join(root, "data", "silver_cue", "bank.f32")
				if isFile(alt) {
					bankPath = alt
				}
			}
		}
	}
	cPath := cStringBytes(bankPath)
	h := api.cueCreate(&cPath[0])
	runtime.KeepAlive(cPath)
	if h == 0 {
		return nil, fmt.Errorf("sp_cue_create failed for %s", bankPath)
	}
	return &SilverCueHandle{api: api, handle: h}, nil
}

func (s *SilverCueHandle) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.handle
	s.handle = 0
	api := s.api
	if h != 0 && api != nil {
		api.cueStopProcessAudio(h)
		api.cueDestroy(h)
	}
}

func (s *SilverCueHandle) Reset() {
	if s == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle != 0 && s.api != nil {
		s.api.cueReset(s.handle)
	}
}

func (s *SilverCueHandle) PushPCM(samples []float32) int {
	if s == nil || len(samples) == 0 {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return 0
	}
	n := s.api.cuePushPCM(s.handle, &samples[0], int32(len(samples)))
	runtime.KeepAlive(samples)
	return int(n)
}

func (s *SilverCueHandle) HopScores(hop240 [240]float32) ([2]float32, bool) {
	var out [2]float32
	if s == nil {
		return out, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return out, false
	}
	ok := s.api.cueHopScores(s.handle, &hop240[0], &out[0]) != 0
	return out, ok
}

func (s *SilverCueHandle) PushRGBA(img *image.RGBA) int {
	if s == nil || img == nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || len(img.Pix) == 0 {
		return 0
	}
	startOff := img.PixOffset(b.Min.X, b.Min.Y)
	if startOff < 0 || startOff >= len(img.Pix) {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return 0
	}
	n := s.api.cuePushRGBA(s.handle, &img.Pix[startOff], int32(w), int32(h), int32(img.Stride))
	runtime.KeepAlive(img)
	return int(n)
}

func (s *SilverCueHandle) PopEvents() []SilverCueEvent {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return nil
	}
	var buf [16]SilverCueEvent
	n := s.api.cuePopEvents(s.handle, &buf[0], int32(len(buf)))
	if n <= 0 {
		return nil
	}
	out := make([]SilverCueEvent, int(n))
	copy(out, buf[:n])
	return out
}

func (s *SilverCueHandle) StartProcessAudio(pid uint32) bool {
	if s == nil || pid == 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return false
	}
	return s.api.cueStartProcessAudio(s.handle, pid) != 0
}

func (s *SilverCueHandle) StopProcessAudio() {
	if s == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle != 0 && s.api != nil {
		s.api.cueStopProcessAudio(s.handle)
	}
}

func (s *SilverCueHandle) FusionStepOffline(ms int64, audio *[2]float32, visual *[2]int32) []SilverCueEvent {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.handle == 0 || s.api == nil {
		return nil
	}
	var hasA, hasV int32
	var aPtr *float32
	var vPtr *int32
	if audio != nil {
		hasA = 1
		aPtr = &audio[0]
	}
	if visual != nil {
		hasV = 1
		vPtr = &visual[0]
	}
	var evs [2]SilverCueEvent
	n := s.api.cueFusionStep(s.handle, ms, hasA, aPtr, hasV, vPtr, &evs[0])
	if n <= 0 {
		return nil
	}
	out := make([]SilverCueEvent, int(n))
	copy(out, evs[:n])
	return out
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

// ProcessAudioTap 通过 sp_native 的 48 kHz AUTOCONVERTPCM 进程级 WASAPI 回路提供同步录音与采集中继。
type ProcessAudioTap struct {
	cue *SilverCueHandle
}

// StartProcessAudioTap 启动针对指定进程树 PID 的 48 kHz 原生 WASAPI 采集。
func StartProcessAudioTap(pid uint32) (*ProcessAudioTap, error) {
	return StartProcessAudioTapWithPaths(DiscoverPaths("", ""), pid)
}

// StartProcessAudioTapWithPaths 使用显式 Paths 启动针对指定进程树 PID 的 48 kHz 原生 WASAPI 采集。
func StartProcessAudioTapWithPaths(paths Paths, pid uint32) (*ProcessAudioTap, error) {
	if pid == 0 {
		return nil, fmt.Errorf("process audio tap requires non-zero PID")
	}
	cue, err := NewSilverCueHandle(paths)
	if err != nil {
		return nil, err
	}
	if !cue.StartProcessAudio(pid) {
		cue.Close()
		return nil, fmt.Errorf("sp_native WASAPI process loopback unavailable for pid %d", pid)
	}
	return &ProcessAudioTap{cue: cue}, nil
}

func (t *ProcessAudioTap) SampleRate() int { return 48000 }

func (t *ProcessAudioTap) Cue() *SilverCueHandle {
	if t == nil {
		return nil
	}
	return t.cue
}

func (t *ProcessAudioTap) SnapshotRecent(_ []float32) (int, int64) {
	return 0, t.TotalSamples()
}

func (t *ProcessAudioTap) TotalSamples() int64 {
	if t == nil || t.cue == nil {
		return 0
	}
	t.cue.mu.RLock()
	defer t.cue.mu.RUnlock()
	if t.cue.handle == 0 || t.cue.api == nil {
		return 0
	}
	return t.cue.api.cueRecordedSamples(t.cue.handle)
}

func (t *ProcessAudioTap) BeginRecording() {
	if t == nil || t.cue == nil {
		return
	}
	t.cue.mu.RLock()
	defer t.cue.mu.RUnlock()
	if t.cue.handle != 0 && t.cue.api != nil {
		t.cue.api.cueBeginRecording(t.cue.handle)
	}
}

func (t *ProcessAudioTap) SaveWAV(path string) (int, error) {
	if t == nil || t.cue == nil {
		return 0, fmt.Errorf("process audio tap not active")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return 0, err
		}
	}
	t.cue.mu.RLock()
	defer t.cue.mu.RUnlock()
	if t.cue.handle == 0 || t.cue.api == nil {
		return 0, fmt.Errorf("process audio tap not active")
	}
	cPath := cStringBytes(path)
	ok := t.cue.api.cueWriteWAV(t.cue.handle, &cPath[0]) != 0
	runtime.KeepAlive(cPath)
	if !ok {
		return 0, fmt.Errorf("failed to write wav %s", path)
	}
	return int(t.cue.api.cueRecordedSamples(t.cue.handle)), nil
}

func (t *ProcessAudioTap) Close() {
	if t != nil && t.cue != nil {
		t.cue.Close()
	}
}

// WriteMonoWAV16 将单声道 16-bit PCM 样本写入标准 RIFF WAV 文件。
func WriteMonoWAV16(path string, sampleRate int, pcm []int16) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	dataBytes := uint32(len(pcm) * 2)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataBytes)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], 1)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataBytes)
	if _, err := f.Write(hdr[:]); err != nil {
		return err
	}
	if len(pcm) == 0 {
		return nil
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&pcm[0])), len(pcm)*2)
	_, err = f.Write(raw)
	return err
}
