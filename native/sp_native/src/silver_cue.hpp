#pragma once

#include <array>
#include <atomic>
#include <chrono>
#include <complex>
#include <cstdint>
#include <deque>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "sp_native.h"

namespace sp::cue {

inline constexpr int kSampleRateHz = 48000;
inline constexpr int kHopSamples = 240;
inline constexpr int kFftSize = 960;
inline constexpr int kSpectrumBins = 320;
inline constexpr int kFeatureBins = 290;
inline constexpr int kHistoryHops = 10;
inline constexpr int kTemplateHops = 16;
inline constexpr int kBankTemplates = 4;
inline constexpr int kVisionWidth = 320;
inline constexpr int kVisionHeight = 180;
inline constexpr int kVisionStride = kVisionWidth * 3;

using Scores = std::array<float, 2>;
using Levels = std::array<int32_t, 2>;
using Lines = std::array<int32_t, 12>;
using FeatureRow = std::array<float, kFeatureBins>;
using Complex = std::complex<double>;

enum class Reason : int32_t {
    None = SP_REASON_NONE,
    Audio = SP_REASON_AUDIO,
    Visual = SP_REASON_VISUAL,
    AudioVisual = SP_REASON_AUDIO_VISUAL,
};

struct CaptureSync {
    std::atomic<bool> stop{false};
    std::atomic<bool> started_ok{false};
    std::atomic<bool> exited{false};
};

class AudioDetector {
public:
    AudioDetector() = default;
    bool LoadBank(const std::string& bank_path) noexcept;
    void ResetState() noexcept;
    Scores Hop(const float* mono_240) noexcept;

private:
    void ComputeSpectrum(float out_log_mag[kSpectrumBins]) const noexcept;

    std::array<std::array<FeatureRow, kTemplateHops>, kBankTemplates> bank_{};
    std::array<double, kFftSize> window_{};
    std::array<Complex, kFftSize> roots_{};
    std::array<float, kFftSize> signal_{};
    std::array<FeatureRow, kHistoryHops> previous_{};
    std::array<FeatureRow, kTemplateHops> rows_{};
    uint64_t step_{0};
    bool loaded_{false};
};

class CausalFusion {
public:
    void Reset() noexcept;
    std::array<Reason, 2> Push(
        int64_t ms,
        bool has_audio,
        const Scores& scores,
        bool has_visual,
        const Levels& visual
    ) noexcept;

private:
    using PairTimes = std::array<int64_t, 2>;
    static constexpr int64_t kNeverMs = -9999;

    PairTimes audio_ms_{kNeverMs, kNeverMs};
    PairTimes visual_ms_{kNeverMs, kNeverMs};
    PairTimes last_emit_ms_{kNeverMs, kNeverMs};
    PairTimes strong_visual_ms_{kNeverMs, kNeverMs};
    PairTimes weak_audio_ms_{kNeverMs, kNeverMs};
    int64_t clock_ms_{-1};
};

void ResizeRgbaToRgb320x180(
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes,
    uint8_t* out_rgb320x180
) noexcept;

Lines ExtractLinesRgb320x180(const uint8_t* rgb, int32_t stride_bytes = kVisionStride) noexcept;
Levels ClassifyLevels(const Lines& lines) noexcept;

class RealtimeEngine {
public:
    RealtimeEngine();
    ~RealtimeEngine();

    bool Init(const std::string& bank_path) noexcept;
    void Reset() noexcept;

    int32_t PushPcm(const float* samples, int32_t count) noexcept;
    Scores EvaluateHopOffline(const float* hop240) noexcept;
    int32_t PushRgba(const uint8_t* rgba, int32_t width, int32_t height, int32_t stride_bytes) noexcept;

    int32_t StepFusionOffline(
        int64_t ms,
        bool has_audio,
        const Scores& scores,
        bool has_visual,
        const Levels& levels,
        sp_cue_event out_events[2]
    ) noexcept;

    int32_t PopEvents(sp_cue_event* out_events, int32_t max_events) noexcept;

    bool StartProcessAudio(uint32_t target_pid) noexcept;
    void StopProcessAudio() noexcept;

    void BeginRecording() noexcept;
    int64_t RecordedSamples() const noexcept;
    bool WriteWav(const std::string& wav_path) const noexcept;
    void OnStreamDiscontinuity() noexcept;

private:
    int64_t NowMsLocked() const noexcept;
    int32_t PostFeatures(bool has_audio, const Scores& scores, bool has_visual, const Levels& levels) noexcept;

    AudioDetector audio_{};
    std::mutex audio_mu_{};
    std::vector<float> pcm_Carry_{};

    mutable std::mutex fusion_mu_{};
    CausalFusion fusion_{};
    std::deque<sp_cue_event> events_{};
    std::chrono::steady_clock::time_point zero_tp_{};

    mutable std::mutex rec_mu_{};
    bool recording_{false};
    std::vector<int16_t> recorded_pcm16_{};

    std::mutex capture_mu_{};
    std::atomic<bool> capture_running_{false};
    std::shared_ptr<CaptureSync> capture_sync_{};
    std::thread capture_thread_{};
};

bool RunWindowsProcessLoopback(
    uint32_t target_pid,
    std::atomic<bool>& stop_flag,
    std::atomic<bool>& started_ok,
    RealtimeEngine* engine
) noexcept;

}  // namespace sp::cue
