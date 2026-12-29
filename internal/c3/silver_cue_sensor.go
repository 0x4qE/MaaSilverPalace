package c3

import (
	"image"
	"time"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

// SilverCueSensor 封装 sp_native C++ SilverCue 实时视听融合句柄，严格保持原生 210ms 同色不应期（零额外软件冷却），
// 并将每次 A/V/AV 因果融合触发事件直接写入统一的 platform.DiagStream。
type SilverCueSensor struct {
	handle       *platform.SilverCueHandle
	diag         *platform.DiagStream
	injectFn     func() []platform.SilverCueEvent
	pollInjectFn func() []platform.SilverCueEvent
}

func NewSilverCueSensor(paths platform.Paths, diag *platform.DiagStream) *SilverCueSensor {
	h, err := platform.NewSilverCueHandle(paths)
	if err != nil {
		return &SilverCueSensor{diag: diag}
	}
	return &SilverCueSensor{handle: h, diag: diag}
}

func NewInjectedSilverCueSensor(fn func() []platform.SilverCueEvent) *SilverCueSensor {
	return &SilverCueSensor{injectFn: fn}
}

func NewInjectedSilverCueSensorWithPoll(frameFn, pollFn func() []platform.SilverCueEvent) *SilverCueSensor {
	return &SilverCueSensor{injectFn: frameFn, pollInjectFn: pollFn}
}

// StartLiveSilverCueSensor 创建连接当前会话 DiagStream 的 SilverCueSensor，并在检测到游戏进程 PID 时自动启动 48kHz WASAPI 音频回路。
func StartLiveSilverCueSensor(sess *platform.Session) *SilverCueSensor {
	if sess == nil {
		return nil
	}
	diag := sess.Diag()
	cue := NewSilverCueSensor(sess.Paths(), diag)
	if !cue.Available() {
		return cue
	}
	ch, _ := sess.Config().ChannelByID("")
	if pid, ok := platform.FindWindowPID(ch.WindowClassRegex, ch.WindowTitleRegex); ok && pid != 0 {
		if cue.StartProcessAudio(pid) {
			if diag != nil {
				diag.Emit("combat", "silver_cue_audio_started", map[string]any{"pid": pid, "sample_rate": 48000})
			}
		} else if diag != nil {
			diag.Emit("combat", "silver_cue_audio_unavailable", map[string]any{"pid": pid})
		}
	}
	return cue
}

func (s *SilverCueSensor) Available() bool {
	return s != nil && (s.handle != nil || s.injectFn != nil || s.pollInjectFn != nil)
}

func (s *SilverCueSensor) Reset() {
	if s != nil && s.handle != nil {
		s.handle.Reset()
	}
}

func (s *SilverCueSensor) StartProcessAudio(pid uint32) bool {
	if s == nil || s.handle == nil || pid == 0 {
		return false
	}
	return s.handle.StartProcessAudio(pid)
}

func (s *SilverCueSensor) Close() {
	if s != nil && s.handle != nil {
		s.handle.Close()
	}
}

func (s *SilverCueSensor) recordEvents(evs []platform.SilverCueEvent) {
	if s == nil || s.diag == nil || len(evs) == 0 {
		return
	}
	for _, ev := range evs {
		s.diag.Emit("combat", "silver_cue_event", map[string]any{
			"timestamp_ms": ev.TimestampMs,
			"color":        ev.Color.String(),
			"reason":       ev.Reason.String(),
		})
	}
}

// ObserveFrame 向 sp_native 推送完整客户区 RGBA 帧（C++ 锁外双线性缩放至 320x180 RGB24）并弹出当前累积的因果融合事件。
func (s *SilverCueSensor) ObserveFrame(img *image.RGBA) []platform.SilverCueEvent {
	if s == nil {
		return nil
	}
	if s.injectFn != nil {
		evs := s.injectFn()
		s.recordEvents(evs)
		return evs
	}
	if s.handle == nil {
		return nil
	}
	if img != nil {
		s.handle.PushRGBA(img)
	}
	evs := s.handle.PopEvents()
	s.recordEvents(evs)
	return evs
}

// PollEventsOnly 在两次抓帧之间的 <=4ms 等待切片内零开销弹出 WASAPI 音频线程触发的实时事件。
func (s *SilverCueSensor) PollEventsOnly() []platform.SilverCueEvent {
	if s == nil {
		return nil
	}
	if s.pollInjectFn != nil {
		evs := s.pollInjectFn()
		s.recordEvents(evs)
		return evs
	}
	if s.injectFn != nil || s.handle == nil {
		return nil
	}
	evs := s.handle.PopEvents()
	s.recordEvents(evs)
	return evs
}

// SleepWithCuePoll 以 4ms 切片休眠，一旦后台 48kHz WASAPI 线程弹出预警事件立即提前唤醒战斗循环。
func (s *SilverCueSensor) SleepWithCuePoll(sess *platform.Session, dur time.Duration, sleepFn func(time.Duration) error) ([]platform.SilverCueEvent, error) {
	if dur <= 0 {
		return s.PollEventsOnly(), nil
	}
	if sleepFn != nil {
		err := sleepFn(dur)
		return s.PollEventsOnly(), err
	}
	deadline := time.Now().Add(dur)
	for {
		if evs := s.PollEventsOnly(); len(evs) > 0 {
			return evs, nil
		}
		if sess != nil && sess.Stopping() {
			return nil, sess.SleepInterruptible(time.Millisecond)
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, nil
		}
		step := min(rem, 4*time.Millisecond)
		time.Sleep(step)
	}
}
