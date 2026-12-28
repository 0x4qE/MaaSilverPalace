#include "silver_cue.hpp"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <filesystem>
#include <fstream>

namespace sp::cue {

namespace {

constexpr float kPairedAudioThreshold = 0.145f;
constexpr float kStandaloneAudioThreshold = 0.17f;
constexpr float kShort5Gate = 0.27f;
constexpr float kShort8Gate = 0.24f;
constexpr float kNeighborWeight = 0.25f;
constexpr float kHistoryWeight = 0.45f;

constexpr int64_t kVisualMemoryMs = 235;
constexpr int64_t kAudioMemoryMs = 65;
constexpr int64_t kOppositeWeakAudioVetoMs = 40;
constexpr int64_t kPerColorRefractoryMs = 210;
constexpr int64_t kStrongVisualHoldMs = 210;

constexpr size_t kMaxQueuedEvents = 512;
constexpr size_t kMaxRecordedSamples = static_cast<size_t>(kSampleRateHz) * 600;

std::filesystem::path PathFromUtf8(const std::string& utf8_path) {
    return std::filesystem::path(
        std::u8string_view(reinterpret_cast<const char8_t*>(utf8_path.data()), utf8_path.size())
    );
}

}  // namespace

bool AudioDetector::LoadBank(const std::string& bank_path) noexcept {
    static_assert(sizeof(bank_) == 74240, "bank.f32 must be 4 x 16 x 290 IEEE float32 (74,240 bytes)");
    try {
        std::ifstream stream(PathFromUtf8(bank_path), std::ios::binary);
        if (!stream.is_open()) {
            return false;
        }
        if (!stream.read(reinterpret_cast<char*>(bank_.data()), static_cast<std::streamsize>(sizeof(bank_)))) {
            return false;
        }
        if (stream.peek() != std::char_traits<char>::eof()) {
            return false;
        }
    } catch (...) {
        return false;
    }

    const double tau = 2.0 * std::acos(-1.0);
    for (int k = 0; k < kFftSize; ++k) {
        roots_[static_cast<size_t>(k)] = std::polar(1.0, -tau * static_cast<double>(k) / static_cast<double>(kFftSize));
        // Symmetric 960-point Hann window (N - 1 = 959), matching np.hanning(960).
        window_[static_cast<size_t>(k)] = 0.5 - 0.5 * std::cos(tau * static_cast<double>(k) / 959.0);
    }

    ResetState();
    loaded_ = true;
    return true;
}

void AudioDetector::ResetState() noexcept {
    signal_.fill(0.0f);
    for (auto& row : previous_) {
        row.fill(0.0f);
    }
    for (auto& row : rows_) {
        row.fill(0.0f);
    }
    step_ = 0;
}

void AudioDetector::ComputeSpectrum(float out_log_mag[kSpectrumBins]) const noexcept {
    // Mixed-radix Cooley-Tukey decomposition: 960 = 15 x 64. Only the first 320 bins are needed.
    Complex sub_dft[15][64];
    for (int j = 0; j < 15; ++j) {
        Complex* v = sub_dft[j];
        for (int i = 0, rev = 0; i < 64; ++i) {
            const int sample_idx = i * 15 + j;
            v[rev] = window_[static_cast<size_t>(sample_idx)] *
                     static_cast<double>(signal_[static_cast<size_t>(sample_idx)]);
            int bit = 32;
            while (bit != 0 && (rev & bit) != 0) {
                rev ^= bit;
                bit >>= 1;
            }
            rev ^= bit;
        }
        for (int len = 2; len <= 64; len *= 2) {
            const int root_stride = kFftSize / len;
            const int half = len / 2;
            for (int base = 0; base < 64; base += len) {
                for (int i = 0; i < half; ++i) {
                    const Complex twiddle = roots_[static_cast<size_t>(i * root_stride)] * v[base + i + half];
                    v[base + i + half] = v[base + i] - twiddle;
                    v[base + i] += twiddle;
                }
            }
        }
    }

    for (int k = 0; k < kSpectrumBins; ++k) {
        Complex accum{};
        const int sub_bin = k % 64;
        for (int j = 0; j < 15; ++j) {
            accum += sub_dft[j][sub_bin] * roots_[static_cast<size_t>((j * k) % kFftSize)];
        }
        out_log_mag[k] = static_cast<float>(std::log(std::abs(accum) + 1e-5));
    }
}

Scores AudioDetector::Hop(const float* mono_240) noexcept {
    if (!loaded_ || mono_240 == nullptr) {
        return {-1.0f, -1.0f};
    }

    std::move(signal_.begin() + kHopSamples, signal_.end(), signal_.begin());
    std::copy_n(mono_240, kHopSamples, signal_.begin() + (kFftSize - kHopSamples));

    float spectrum[kSpectrumBins];
    ComputeSpectrum(spectrum);

    FeatureRow current{};
    float mean_accum = 0.0f;
    for (int i = 0; i < kFeatureBins; ++i) {
        const int k = i + 10;
        const float flank_sum = spectrum[k - 6] + spectrum[k + 6] + spectrum[k - 9] + spectrum[k + 9];
        current[static_cast<size_t>(i)] = spectrum[k] - kNeighborWeight * flank_sum;
        mean_accum += current[static_cast<size_t>(i)];
    }

    FeatureRow& delayed = previous_[static_cast<size_t>(step_ % kHistoryHops)];
    FeatureRow& norm_row = rows_[static_cast<size_t>(step_ % kTemplateHops)];

    const float mean_val = mean_accum / static_cast<float>(kFeatureBins);
    float norm_sq = 0.0f;
    for (int i = 0; i < kFeatureBins; ++i) {
        const size_t idx = static_cast<size_t>(i);
        current[idx] -= mean_val;
        norm_row[idx] = current[idx] - kHistoryWeight * delayed[idx];
        norm_sq += norm_row[idx] * norm_row[idx];
    }
    delayed = current;

    const float inv_norm = 1.0f / (std::sqrt(norm_sq) + 1e-6f);
    for (float& val : norm_row) {
        val *= inv_norm;
    }

    // Increment step before template correlation so (step_ + j) % 16 traverses oldest-to-newest.
    ++step_;

    Scores scores{-1.0f, -1.0f};
    for (int b = 0; b < kBankTemplates; ++b) {
        float full_sum = 0.0f;
        float short5_sum = 0.0f;
        float short8_sum = 0.0f;
        const auto& tpl = bank_[static_cast<size_t>(b)];

        for (int j = 0; j < kTemplateHops; ++j) {
            const FeatureRow& q = rows_[static_cast<size_t>((step_ + static_cast<uint64_t>(j)) % kTemplateHops)];
            const FeatureRow& w = tpl[static_cast<size_t>(j)];
            for (int i = 0; i < kFeatureBins; ++i) {
                const size_t idx = static_cast<size_t>(i);
                full_sum += q[idx] * w[idx];
            }
            if (j < 5) {
                const FeatureRow& p5 = rows_[static_cast<size_t>((step_ + static_cast<uint64_t>(j + 11)) % kTemplateHops)];
                for (int i = 0; i < kFeatureBins; ++i) {
                    const size_t idx = static_cast<size_t>(i);
                    short5_sum += p5[idx] * w[idx];
                }
            }
            if (j < 8) {
                const FeatureRow& p8 = rows_[static_cast<size_t>((step_ + static_cast<uint64_t>(j + 8)) % kTemplateHops)];
                for (int i = 0; i < kFeatureBins; ++i) {
                    const size_t idx = static_cast<size_t>(i);
                    short8_sum += p8[idx] * w[idx];
                }
            }
        }

        const size_t color_idx = static_cast<size_t>(b / 2);
        scores[color_idx] = std::max(scores[color_idx], full_sum / 16.0f);
        if (short5_sum / 5.0f >= kShort5Gate) {
            scores[color_idx] = std::max(scores[color_idx], short5_sum / 5.0f);
        }
        if (short8_sum / 8.0f >= kShort8Gate) {
            scores[color_idx] = std::max(scores[color_idx], short8_sum / 8.0f);
        }
    }
    return scores;
}

void CausalFusion::Reset() noexcept {
    audio_ms_ = {kNeverMs, kNeverMs};
    visual_ms_ = {kNeverMs, kNeverMs};
    last_emit_ms_ = {kNeverMs, kNeverMs};
    strong_visual_ms_ = {kNeverMs, kNeverMs};
    weak_audio_ms_ = {kNeverMs, kNeverMs};
    clock_ms_ = -1;
}

std::array<Reason, 2> CausalFusion::Push(
    int64_t ms,
    bool has_audio,
    const Scores& scores,
    bool has_visual,
    const Levels& visual
) noexcept {
    if (ms < clock_ms_) {
        Reset();
    }
    clock_ms_ = ms;

    const Scores eff_scores = has_audio ? scores : Scores{0.0f, 0.0f};
    const Levels eff_visual = has_visual ? visual : Levels{0, 0};

    // First pass: register weak-audio timestamps for both colors before cross-color veto evaluation.
    if (has_audio) {
        for (size_t c = 0; c < 2; ++c) {
            if (eff_scores[c] >= kPairedAudioThreshold && eff_scores[c] < kStandaloneAudioThreshold) {
                weak_audio_ms_[c] = ms;
            }
        }
    }

    std::array<Reason, 2> result{Reason::None, Reason::None};
    for (size_t c = 0; c < 2; ++c) {
        const float s = eff_scores[c];
        const int32_t l = eff_visual[c];

        if (s >= kPairedAudioThreshold) {
            audio_ms_[c] = ms;
        }
        if (l != 0) {
            visual_ms_[c] = ms;
        }

        bool joint = (ms - visual_ms_[c] <= kVisualMemoryMs) &&
                     (ms - audio_ms_[c] <= kAudioMemoryMs) &&
                     (l != 0 || s >= kPairedAudioThreshold);

        if (l < 2 && s < kStandaloneAudioThreshold && (ms - weak_audio_ms_[1 - c] <= kOppositeWeakAudioVetoMs)) {
            if (audio_ms_[c] == weak_audio_ms_[c]) {
                audio_ms_[c] = kNeverMs;
            }
            joint = false;
        }

        const Reason why = joint                            ? Reason::AudioVisual
                         : (l == 2)                         ? Reason::Visual
                         : (s >= kStandaloneAudioThreshold) ? Reason::Audio
                                                            : Reason::None;

        const bool blocked = (ms - last_emit_ms_[c] < kPerColorRefractoryMs) ||
                             (ms - strong_visual_ms_[c] < kStrongVisualHoldMs);
        if (l == 2) {
            strong_visual_ms_[c] = ms;
        }
        if (why != Reason::None && !blocked) {
            last_emit_ms_[c] = ms;
            result[c] = why;
        }
    }
    return result;
}

void ResizeRgbaToRgb320x180(
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes,
    uint8_t* out_rgb320x180
) noexcept {
    if (rgba == nullptr || out_rgb320x180 == nullptr || width <= 0 || height <= 0 || stride_bytes < width * 4) {
        if (out_rgb320x180 != nullptr) {
            std::memset(out_rgb320x180, 0, kVisionStride * kVisionHeight);
        }
        return;
    }

    const float scale_x = static_cast<float>(width) / static_cast<float>(kVisionWidth);
    const float scale_y = static_cast<float>(height) / static_cast<float>(kVisionHeight);

    int32_t x0_tab[kVisionWidth];
    int32_t x1_tab[kVisionWidth];
    float wx_tab[kVisionWidth];
    for (int tx = 0; tx < kVisionWidth; ++tx) {
        float sx = (static_cast<float>(tx) + 0.5f) * scale_x - 0.5f;
        sx = std::clamp(sx, 0.0f, static_cast<float>(width - 1));
        const int32_t x0 = static_cast<int32_t>(std::floor(sx));
        x0_tab[tx] = x0;
        x1_tab[tx] = std::min(x0 + 1, width - 1);
        wx_tab[tx] = sx - static_cast<float>(x0);
    }

    for (int ty = 0; ty < kVisionHeight; ++ty) {
        float sy = (static_cast<float>(ty) + 0.5f) * scale_y - 0.5f;
        sy = std::clamp(sy, 0.0f, static_cast<float>(height - 1));
        const int32_t y0 = static_cast<int32_t>(std::floor(sy));
        const int32_t y1 = std::min(y0 + 1, height - 1);
        const float wy = sy - static_cast<float>(y0);
        const float wy0 = 1.0f - wy;

        const uint8_t* row0 = rgba + static_cast<size_t>(y0) * static_cast<size_t>(stride_bytes);
        const uint8_t* row1 = rgba + static_cast<size_t>(y1) * static_cast<size_t>(stride_bytes);
        uint8_t* dst = out_rgb320x180 + static_cast<size_t>(ty) * kVisionStride;

        for (int tx = 0; tx < kVisionWidth; ++tx) {
            const uint8_t* p00 = row0 + static_cast<size_t>(x0_tab[tx]) * 4;
            const uint8_t* p01 = row0 + static_cast<size_t>(x1_tab[tx]) * 4;
            const uint8_t* p10 = row1 + static_cast<size_t>(x0_tab[tx]) * 4;
            const uint8_t* p11 = row1 + static_cast<size_t>(x1_tab[tx]) * 4;
            const float wx = wx_tab[tx];
            const float wx0 = 1.0f - wx;

            for (int ch = 0; ch < 3; ++ch) {
                const float top = wx0 * static_cast<float>(p00[ch]) + wx * static_cast<float>(p01[ch]);
                const float bot = wx0 * static_cast<float>(p10[ch]) + wx * static_cast<float>(p11[ch]);
                const int32_t val = static_cast<int32_t>(wy0 * top + wy * bot + 0.5f);
                dst[tx * 3 + ch] = static_cast<uint8_t>(std::clamp(val, 0, 255));
            }
        }
    }
}

Lines ExtractLinesRgb320x180(const uint8_t* rgb, int32_t stride_bytes) noexcept {
    Lines out{};
    if (rgb == nullptr || stride_bytes < kVisionStride) {
        return out;
    }

    int32_t counts[2][4][kVisionWidth]{};
    for (int y = 5; y < 175; ++y) {
        for (int x = 5; x < 315; ++x) {
            const uint8_t* p = rgb + y * stride_bytes + 3 * x;
            const int r = p[0];
            const int g = p[1];
            const int b = p[2];
            if (r < 209) {
                continue;
            }
            const bool white = (r >= 236 && g >= 221 && b >= 172);
            const bool color[2] = {
                (r - g > 52 && b > g + 7 && b > 66),
                (r >= 223 && g >= 175 && g > b + 24 && r >= g - 8),
            };
            for (int c = 0; c < 2; ++c) {
                if (!white && !color[c]) {
                    continue;
                }
                for (int d = 0; d < 2; ++d) {
                    const int offset = (d != 0) ? (5 * stride_bytes) : 15;
                    if (static_cast<int>(p[c]) - static_cast<int>(std::max(p[c - offset], p[c + offset])) <= 32) {
                        continue;
                    }
                    const int coord = (d != 0) ? y : x;
                    counts[c][d][coord] += color[c] ? 1 : 0;
                    counts[c][d + 2][coord] += 1;
                }
            }
        }
    }

    for (int c = 0; c < 2; ++c) {
        for (int d = 0; d < 2; ++d) {
            int32_t best_score = -1;
            const int limit = (d != 0) ? 174 : 314;
            for (int i = 6; i < limit; ++i) {
                const int32_t col = counts[c][d][i - 1] + counts[c][d][i] + counts[c][d][i + 1];
                const int32_t all = counts[c][d + 2][i - 1] + counts[c][d + 2][i] + counts[c][d + 2][i + 1];
                const int32_t weighted = 2 * col + all;
                if (weighted > best_score) {
                    best_score = weighted;
                    out[static_cast<size_t>(c * 6 + d)] = col;
                    out[static_cast<size_t>(c * 6 + d + 2)] = all;
                    out[static_cast<size_t>(c * 6 + d + 4)] = i;
                }
            }
        }
    }
    return out;
}

Levels ClassifyLevels(const Lines& z) noexcept {
    const auto [r, h, rv, rh, rx, ry, g, j, v, w, gx, gy] = z;

    bool red = (r >= 40 && h >= 35 && rv + rh >= 120) ||
               (r >= 15 && h >= 85 && rh >= 120) ||
               (r >= 42 && rv >= 65 && v >= 130) ||
               (r >= 24 && rv >= 160 && rh >= 300);
    bool yellow = (v >= 94 && w >= 105 && v + w - g - j >= 60 && r + h < 20 && (g + j >= 2 || v + w >= 600));

    red = red && ((rv >= 30 && rh >= 145 && rv + rh - r - h >= 16) || (v >= 180 && rv >= 55 && r >= 40));

    const bool aligned = (std::abs(rx - gx) <= 3 && std::abs(ry - gy) <= 3 &&
                          rv >= 60 && rh >= 85 && v + w - g - j >= 105 && (g + j >= 20 || w >= 270));
    yellow = yellow && ((v >= 100 && w >= 180 && v + w - g - j >= 160) ||
                        (v >= 145 && w >= 145 && g >= 15 && j >= 14) ||
                        aligned);

    const int32_t red_lvl = red ? 2 : static_cast<int32_t>(r >= 12 && (h >= 12 || rv >= 55));
    const int32_t yellow_lvl = yellow ? 2 : static_cast<int32_t>(g >= 14 && j >= 24 && r + h < 20);
    return {red_lvl, yellow_lvl};
}

RealtimeEngine::RealtimeEngine() : zero_tp_(std::chrono::steady_clock::now()) {}

RealtimeEngine::~RealtimeEngine() {
    StopProcessAudio();
}

bool RealtimeEngine::Init(const std::string& bank_path) noexcept {
    std::scoped_lock lk(audio_mu_, fusion_mu_);
    pcm_Carry_.clear();
    pcm_Carry_.reserve(kHopSamples * 4);
    fusion_.Reset();
    events_.clear();
    zero_tp_ = std::chrono::steady_clock::now();
    return audio_.LoadBank(bank_path);
}

void RealtimeEngine::Reset() noexcept {
    std::scoped_lock lk(audio_mu_, fusion_mu_);
    pcm_Carry_.clear();
    audio_.ResetState();
    fusion_.Reset();
    events_.clear();
    zero_tp_ = std::chrono::steady_clock::now();
}

void RealtimeEngine::OnStreamDiscontinuity() noexcept {
    std::scoped_lock lk(audio_mu_, fusion_mu_);
    pcm_Carry_.clear();
    audio_.ResetState();
    fusion_.Reset();
}

int64_t RealtimeEngine::NowMsLocked() const noexcept {
    return std::chrono::duration_cast<std::chrono::milliseconds>(
               std::chrono::steady_clock::now() - zero_tp_
           )
        .count();
}

int32_t RealtimeEngine::PostFeatures(
    bool has_audio,
    const Scores& scores,
    bool has_visual,
    const Levels& levels
) noexcept {
    std::lock_guard<std::mutex> lk(fusion_mu_);
    const int64_t ms = NowMsLocked();
    const auto reasons = fusion_.Push(ms, has_audio, scores, has_visual, levels);
    int32_t emitted = 0;
    for (int32_t c = 0; c < 2; ++c) {
        if (reasons[static_cast<size_t>(c)] != Reason::None) {
            if (events_.size() >= kMaxQueuedEvents) {
                events_.pop_front();
            }
            events_.push_back(sp_cue_event{
                ms,
                c,
                static_cast<int32_t>(reasons[static_cast<size_t>(c)]),
            });
            ++emitted;
        }
    }
    return emitted;
}

int32_t RealtimeEngine::PushPcm(const float* samples, int32_t count) noexcept {
    if (samples == nullptr || count <= 0) {
        return 0;
    }

    {
        std::lock_guard<std::mutex> rec_lk(rec_mu_);
        if (recording_ && recorded_pcm16_.size() < kMaxRecordedSamples) {
            const size_t remain = kMaxRecordedSamples - recorded_pcm16_.size();
            const size_t take = std::min(remain, static_cast<size_t>(count));
            for (size_t i = 0; i < take; ++i) {
                const float clamped = std::clamp(samples[i], -1.0f, 1.0f);
                recorded_pcm16_.push_back(static_cast<int16_t>(std::lrintf(clamped * 32767.0f)));
            }
        }
    }

    {
        std::lock_guard<std::mutex> lk(audio_mu_);
        pcm_Carry_.insert(pcm_Carry_.end(), samples, samples + count);
    }

    // Evaluate and commit each 240-sample (5ms) hop immediately outside audio_mu_
    // so visual frame pushes never block and multi-hop WASAPI packets never batch-flatten.
    int32_t completed_hops = 0;
    for (;;) {
        Scores s{-1.0f, -1.0f};
        bool has_hop = false;
        {
            std::lock_guard<std::mutex> lk(audio_mu_);
            if (pcm_Carry_.size() >= static_cast<size_t>(kHopSamples)) {
                s = audio_.Hop(pcm_Carry_.data());
                pcm_Carry_.erase(pcm_Carry_.begin(), pcm_Carry_.begin() + kHopSamples);
                has_hop = true;
            }
        }
        if (!has_hop) {
            break;
        }
        ++completed_hops;
        if (std::max(s[0], s[1]) >= kPairedAudioThreshold) {
            PostFeatures(true, s, false, Levels{0, 0});
        }
    }
    return completed_hops;
}

Scores RealtimeEngine::EvaluateHopOffline(const float* hop240) noexcept {
    std::lock_guard<std::mutex> lk(audio_mu_);
    return audio_.Hop(hop240);
}

int32_t RealtimeEngine::PushRgba(const uint8_t* rgba, int32_t width, int32_t height, int32_t stride_bytes) noexcept {
    if (rgba == nullptr || width <= 0 || height <= 0) {
        return 0;
    }
    // Single bilinear resize + cross-line extraction execute completely outside fusion_mu_.
    std::array<uint8_t, kVisionStride * kVisionHeight> rgb320{};
    ResizeRgbaToRgb320x180(rgba, width, height, stride_bytes, rgb320.data());
    const Lines z = ExtractLinesRgb320x180(rgb320.data(), kVisionStride);
    const Levels lvl = ClassifyLevels(z);
    if (std::max(lvl[0], lvl[1]) > 0) {
        return PostFeatures(false, Scores{0.0f, 0.0f}, true, lvl);
    }
    return 0;
}

int32_t RealtimeEngine::StepFusionOffline(
    int64_t ms,
    bool has_audio,
    const Scores& scores,
    bool has_visual,
    const Levels& levels,
    sp_cue_event out_events[2]
) noexcept {
    std::lock_guard<std::mutex> lk(fusion_mu_);
    const auto reasons = fusion_.Push(ms, has_audio, scores, has_visual, levels);
    int32_t count = 0;
    for (int32_t c = 0; c < 2; ++c) {
        const Reason r = reasons[static_cast<size_t>(c)];
        if (r != Reason::None) {
            if (out_events != nullptr) {
                out_events[count] = sp_cue_event{ms, c, static_cast<int32_t>(r)};
            }
            ++count;
        }
    }
    return count;
}

int32_t RealtimeEngine::PopEvents(sp_cue_event* out_events, int32_t max_events) noexcept {
    if (out_events == nullptr || max_events <= 0) {
        return 0;
    }
    std::lock_guard<std::mutex> lk(fusion_mu_);
    int32_t popped = 0;
    while (popped < max_events && !events_.empty()) {
        out_events[popped++] = events_.front();
        events_.pop_front();
    }
    return popped;
}

bool RealtimeEngine::StartProcessAudio(uint32_t target_pid) noexcept {
    StopProcessAudio();
    if (target_pid == 0) {
        return false;
    }
    std::shared_ptr<CaptureSync> sync;
    try {
        sync = std::make_shared<CaptureSync>();
        std::lock_guard<std::mutex> lk(capture_mu_);
        if (capture_thread_.joinable() || capture_sync_ != nullptr) {
            return false;
        }
        capture_sync_ = sync;
        capture_thread_ = std::thread([this, target_pid, sync]() {
            capture_running_.store(true, std::memory_order_release);
            RunWindowsProcessLoopback(target_pid, sync->stop, sync->started_ok, this);
            sync->exited.store(true, std::memory_order_release);
            capture_running_.store(false, std::memory_order_release);
        });
    } catch (...) {
        std::lock_guard<std::mutex> lk(capture_mu_);
        if (capture_sync_ == sync) {
            capture_sync_.reset();
        }
        return false;
    }

    // Wait up to 1.5s for WASAPI activation handshake or immediate platform refusal.
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
    while (!sync->started_ok.load(std::memory_order_acquire) &&
           !sync->exited.load(std::memory_order_acquire) &&
           std::chrono::steady_clock::now() < deadline) {
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
    }
    if (!sync->started_ok.load(std::memory_order_acquire)) {
        StopProcessAudio();
        return false;
    }
    return true;
}

void RealtimeEngine::StopProcessAudio() noexcept {
    std::thread to_join;
    std::shared_ptr<CaptureSync> sync;
    {
        std::lock_guard<std::mutex> lk(capture_mu_);
        sync = std::move(capture_sync_);
        if (sync != nullptr) {
            sync->stop.store(true, std::memory_order_release);
        }
        to_join = std::move(capture_thread_);
    }
    if (to_join.joinable()) {
        to_join.join();
    }
    capture_running_.store(false, std::memory_order_release);
}

void RealtimeEngine::BeginRecording() noexcept {
    std::lock_guard<std::mutex> lk(rec_mu_);
    recorded_pcm16_.clear();
    recording_ = true;
}

int64_t RealtimeEngine::RecordedSamples() const noexcept {
    std::lock_guard<std::mutex> lk(rec_mu_);
    return static_cast<int64_t>(recorded_pcm16_.size());
}

bool RealtimeEngine::WriteWav(const std::string& wav_path) const noexcept {
    std::vector<int16_t> copy;
    {
        std::lock_guard<std::mutex> lk(rec_mu_);
        copy = recorded_pcm16_;
    }
    try {
        std::ofstream out(PathFromUtf8(wav_path), std::ios::binary);
        if (!out.is_open()) {
            return false;
        }
        const uint32_t data_bytes = static_cast<uint32_t>(copy.size() * sizeof(int16_t));
        const uint32_t riff_size = 36u + data_bytes;
        const uint16_t audio_fmt = 1;
        const uint16_t channels = 1;
        const uint32_t sample_rate = kSampleRateHz;
        const uint16_t bits_per_sample = 16;
        const uint16_t block_align = channels * (bits_per_sample / 8);
        const uint32_t byte_rate = sample_rate * block_align;

        out.write("RIFF", 4);
        out.write(reinterpret_cast<const char*>(&riff_size), 4);
        out.write("WAVE", 4);
        out.write("fmt ", 4);
        const uint32_t fmt_chunk_size = 16;
        out.write(reinterpret_cast<const char*>(&fmt_chunk_size), 4);
        out.write(reinterpret_cast<const char*>(&audio_fmt), 2);
        out.write(reinterpret_cast<const char*>(&channels), 2);
        out.write(reinterpret_cast<const char*>(&sample_rate), 4);
        out.write(reinterpret_cast<const char*>(&byte_rate), 4);
        out.write(reinterpret_cast<const char*>(&block_align), 2);
        out.write(reinterpret_cast<const char*>(&bits_per_sample), 2);
        out.write("data", 4);
        out.write(reinterpret_cast<const char*>(&data_bytes), 4);
        if (!copy.empty()) {
            out.write(reinterpret_cast<const char*>(copy.data()), static_cast<std::streamsize>(data_bytes));
        }
        return out.good();
    } catch (...) {
        return false;
    }
}

}  // namespace sp::cue
