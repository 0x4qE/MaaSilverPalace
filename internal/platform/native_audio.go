package platform

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// SilverCueHandle 托管单个游戏会话的 C++ SilverCue 视听融合实例（受 RWMutex 保护防 Close 并发 UAF）。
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

// Close 幂等停止音频采集并销毁原生 SilverCue 句柄。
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

// Reset 重置视听融合状态机与缓冲。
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

// PushPCM 推送 48 kHz 单声道浮点音频采样并返回完成的帧跳数。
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

// HopScores 计算单帧 240 采样的红/黄提示音匹配得分。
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

// PushRGBA 推送一帧游戏 RGBA 图像并返回触发的视觉提示事件数量。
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

// PopEvents 弹出尚未消费的视听融合事件列表。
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

// StartProcessAudio 启动针对指定游戏 PID 的进程级 WASAPI 音频回路采集。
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

// FusionStepOffline 执行单步离线视听融合推演（供离线基线数据集回归测试调用）。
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

// ProcessAudioTap 通过 sp_native 的 48 kHz AUTOCONVERTPCM 进程级 WASAPI 回路提供同步录音与采集中继。
type ProcessAudioTap struct {
	cue *SilverCueHandle
}

// WrapProcessAudioTap 使用既有 SilverCueHandle 包装音频采集句柄（供并发竞态验证复用）。
func WrapProcessAudioTap(cue *SilverCueHandle) *ProcessAudioTap {
	return &ProcessAudioTap{cue: cue}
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
