#include "spatial_locator.hpp"

#include <algorithm>
#include <array>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <limits>
#include <memory>
#include <mutex>
#include <vector>

namespace sp::spatial {

namespace {

constexpr float kPi = 3.14159265358979323846f;
constexpr float kLcnStdFloor = 6.0f;
constexpr float kLcnClip = 3.0f;
constexpr float kIndoorSaturationMax = 30.0f;
constexpr float kDimmedRestoreCap = 254.0f;
constexpr float kChamferPassMaxDist = 4.5f;

inline float SampleLumaBilinear(
    const uint8_t* rgba,
    int32_t w,
    int32_t h,
    int32_t stride,
    float x,
    float y
) noexcept {
    x = std::clamp(x, 0.0f, static_cast<float>(w - 1));
    y = std::clamp(y, 0.0f, static_cast<float>(h - 1));
    const int32_t x0 = static_cast<int32_t>(std::floor(x));
    const int32_t y0 = static_cast<int32_t>(std::floor(y));
    const int32_t x1 = std::min(x0 + 1, w - 1);
    const int32_t y1 = std::min(y0 + 1, h - 1);
    const float wx = x - static_cast<float>(x0);
    const float wy = y - static_cast<float>(y0);

    auto luma_at = [&](int32_t ix, int32_t iy) -> float {
        const uint8_t* p = rgba + static_cast<size_t>(iy) * static_cast<size_t>(stride) + static_cast<size_t>(ix) * 4;
        return 0.299f * static_cast<float>(p[0]) + 0.587f * static_cast<float>(p[1]) + 0.114f * static_cast<float>(p[2]);
    };

    const float top = (1.0f - wx) * luma_at(x0, y0) + wx * luma_at(x1, y0);
    const float bot = (1.0f - wx) * luma_at(x0, y1) + wx * luma_at(x1, y1);
    return (1.0f - wy) * top + wy * bot;
}

// Separable Gaussian blur (sigma ~= 3.0, radius = 6) for LocalContrastNormalize.
void SeparableGaussianBlur(const std::vector<float>& src, int32_t w, int32_t h, std::vector<float>& dst) {
    static constexpr float k0 = 0.13210f;
    static constexpr float k1 = 0.12751f;
    static constexpr float k2 = 0.11145f;
    static constexpr float k3 = 0.08847f;
    static constexpr float k4 = 0.06382f;
    static constexpr float k5 = 0.04182f;
    static constexpr float k6 = 0.02488f;
    static constexpr std::array<float, 13> kKernel = {k6, k5, k4, k3, k2, k1, k0, k1, k2, k3, k4, k5, k6};

    std::vector<float> tmp(static_cast<size_t>(w * h));
    dst.resize(static_cast<size_t>(w * h));

    const float* __restrict s_ptr = src.data();
    float* __restrict t_ptr = tmp.data();
    float* __restrict d_ptr = dst.data();

    for (int32_t y = 0; y < h; ++y) {
        const float* __restrict sr = s_ptr + static_cast<size_t>(y * w);
        float* __restrict tr = t_ptr + static_cast<size_t>(y * w);
        const int32_t left_end = std::min(6, w);
        for (int32_t x = 0; x < left_end; ++x) {
            float acc = 0.0f;
            for (int32_t k = -6; k <= 6; ++k) {
                acc += sr[std::clamp(x + k, 0, w - 1)] * kKernel[static_cast<size_t>(k + 6)];
            }
            tr[x] = acc;
        }
        for (int32_t x = 6; x < w - 6; ++x) {
            tr[x] = sr[x] * k0 +
                    (sr[x - 1] + sr[x + 1]) * k1 +
                    (sr[x - 2] + sr[x + 2]) * k2 +
                    (sr[x - 3] + sr[x + 3]) * k3 +
                    (sr[x - 4] + sr[x + 4]) * k4 +
                    (sr[x - 5] + sr[x + 5]) * k5 +
                    (sr[x - 6] + sr[x + 6]) * k6;
        }
        for (int32_t x = std::max(6, w - 6); x < w; ++x) {
            float acc = 0.0f;
            for (int32_t k = -6; k <= 6; ++k) {
                acc += sr[std::clamp(x + k, 0, w - 1)] * kKernel[static_cast<size_t>(k + 6)];
            }
            tr[x] = acc;
        }
    }

    for (int32_t y = 0; y < h; ++y) {
        float* __restrict dr = d_ptr + static_cast<size_t>(y * w);
        if (y >= 6 && y < h - 6) {
            const float* __restrict r0 = t_ptr + static_cast<size_t>(y * w);
            const float* __restrict rm1 = r0 - w, * __restrict rp1 = r0 + w;
            const float* __restrict rm2 = r0 - 2 * w, * __restrict rp2 = r0 + 2 * w;
            const float* __restrict rm3 = r0 - 3 * w, * __restrict rp3 = r0 + 3 * w;
            const float* __restrict rm4 = r0 - 4 * w, * __restrict rp4 = r0 + 4 * w;
            const float* __restrict rm5 = r0 - 5 * w, * __restrict rp5 = r0 + 5 * w;
            const float* __restrict rm6 = r0 - 6 * w, * __restrict rp6 = r0 + 6 * w;
            for (int32_t x = 0; x < w; ++x) {
                dr[x] = r0[x] * k0 +
                        (rm1[x] + rp1[x]) * k1 +
                        (rm2[x] + rp2[x]) * k2 +
                        (rm3[x] + rp3[x]) * k3 +
                        (rm4[x] + rp4[x]) * k4 +
                        (rm5[x] + rp5[x]) * k5 +
                        (rm6[x] + rp6[x]) * k6;
            }
        } else {
            for (int32_t x = 0; x < w; ++x) {
                float acc = 0.0f;
                for (int32_t k = -6; k <= 6; ++k) {
                    const int32_t sy = std::clamp(y + k, 0, h - 1);
                    acc += t_ptr[static_cast<size_t>(sy * w + x)] * kKernel[static_cast<size_t>(k + 6)];
                }
                dr[x] = acc;
            }
        }
    }
}

void LocalContrastNormalize(const std::vector<float>& gray, int32_t w, int32_t h, std::vector<float>& out_lcn) {
    std::vector<float> mean_map;
    SeparableGaussianBlur(gray, w, h, mean_map);

    std::vector<float> sq_diff(gray.size(), 0.0f);
    for (size_t i = 0; i < gray.size(); ++i) {
        const float d = gray[i] - mean_map[i];
        sq_diff[i] = d * d;
    }

    std::vector<float> var_map;
    SeparableGaussianBlur(sq_diff, w, h, var_map);

    out_lcn.resize(gray.size());
    for (size_t i = 0; i < gray.size(); ++i) {
        const float denom = std::max(std::sqrt(std::max(var_map[i], 0.0f)), kLcnStdFloor);
        out_lcn[i] = std::clamp((gray[i] - mean_map[i]) / denom, -kLcnClip, kLcnClip);
    }
}

// Fast content fingerprint over 512 deterministic pixels + dimensions so basemap cache hits in < 1 us.
uint64_t ComputeBasemapDigest(const uint8_t* rgba, int32_t w, int32_t h, int32_t stride) noexcept {
    uint64_t hash = 14695981039346656037ULL;
    auto mix = [&](uint64_t v) {
        hash ^= v;
        hash *= 1099511628211ULL;
    };
    mix(static_cast<uint64_t>(w));
    mix(static_cast<uint64_t>(h));
    mix(static_cast<uint64_t>(stride));

    const int32_t step_y = std::max(1, h / 16);
    const int32_t step_x = std::max(1, w / 32);
    for (int32_t y = 0; y < h; y += step_y) {
        const uint8_t* row = rgba + static_cast<size_t>(y) * static_cast<size_t>(stride);
        for (int32_t x = 0; x < w; x += step_x) {
            uint32_t px = 0;
            std::memcpy(&px, row + static_cast<size_t>(x) * 4, sizeof(px));
            mix(px);
        }
    }
    return hash;
}

struct CachedBasemapEntry {
    int32_t w{0};
    int32_t h{0};
    uint64_t digest{0};
    uint64_t last_use{0};
    std::shared_ptr<const std::vector<float>> full_lcn{};
};

std::shared_ptr<const std::vector<float>> GetOrComputeFullBasemapLcn(
    const uint8_t* basemap_rgba,
    int32_t base_w,
    int32_t base_h,
    int32_t base_stride
) {
    static std::mutex cache_mu;
    static std::array<CachedBasemapEntry, 4> cache{};
    static uint64_t tick = 0;

    const uint64_t digest = ComputeBasemapDigest(basemap_rgba, base_w, base_h, base_stride);
    {
        std::lock_guard<std::mutex> lk(cache_mu);
        for (auto& entry : cache) {
            if (entry.full_lcn != nullptr && entry.w == base_w && entry.h == base_h && entry.digest == digest) {
                entry.last_use = ++tick;
                return entry.full_lcn;
            }
        }
    }

    std::vector<float> full_gray(static_cast<size_t>(base_w * base_h), 0.0f);
    for (int32_t y = 0; y < base_h; ++y) {
        const uint8_t* row = basemap_rgba + static_cast<size_t>(y) * static_cast<size_t>(base_stride);
        for (int32_t x = 0; x < base_w; ++x) {
            const uint8_t* p = row + static_cast<size_t>(x) * 4;
            full_gray[static_cast<size_t>(y * base_w + x)] =
                0.299f * static_cast<float>(p[0]) + 0.587f * static_cast<float>(p[1]) + 0.114f * static_cast<float>(p[2]);
        }
    }
    auto computed = std::make_shared<std::vector<float>>();
    LocalContrastNormalize(full_gray, base_w, base_h, *computed);

    {
        std::lock_guard<std::mutex> lk(cache_mu);
        size_t victim = 0;
        for (size_t i = 1; i < cache.size(); ++i) {
            if (cache[i].last_use < cache[victim].last_use) {
                victim = i;
            }
        }
        cache[victim] = CachedBasemapEntry{
            base_w,
            base_h,
            digest,
            ++tick,
            computed,
        };
    }
    return computed;
}


float ParabolicOffset(float left, float center, float right) noexcept {
    const float denom = left - 2.0f * center + right;
    if (std::fabs(denom) < 1e-6f) {
        return 0.0f;
    }
    return std::clamp(0.5f * (left - right) / denom, -0.5f, 0.5f);
}

// Sobel edge + approximate L2 Chamfer distance transform for low-texture verification (MaaEnd fallback).
float ComputeChamferDistance(
    const std::vector<float>& tpl_lcn,
    const std::vector<uint8_t>& tpl_mask,
    int32_t side,
    const std::vector<float>& base_lcn,
    int32_t base_w,
    int32_t base_h,
    int32_t top_x,
    int32_t top_y
) {
    constexpr float kEdgeThreshSq = 0.75f * 0.75f;
    constexpr float kInf = 1e6f;
    std::vector<float> dt(static_cast<size_t>(side * side), kInf);

    auto grad_mag_sq = [](const std::vector<float>& img, int32_t w, int32_t h, int32_t x, int32_t y) noexcept -> float {
        const int32_t xm = std::max(0, x - 1);
        const int32_t xp = std::min(w - 1, x + 1);
        const int32_t ym = std::max(0, y - 1);
        const int32_t yp = std::min(h - 1, y + 1);
        const float gx = img[static_cast<size_t>(y * w + xp)] - img[static_cast<size_t>(y * w + xm)];
        const float gy = img[static_cast<size_t>(yp * w + x)] - img[static_cast<size_t>(ym * w + x)];
        return gx * gx + gy * gy;
    };

    int32_t base_edges = 0;
    for (int32_t y = 0; y < side; ++y) {
        const int32_t by = std::clamp(top_y + y, 0, base_h - 1);
        for (int32_t x = 0; x < side; ++x) {
            const int32_t bx = std::clamp(top_x + x, 0, base_w - 1);
            if (grad_mag_sq(base_lcn, base_w, base_h, bx, by) >= kEdgeThreshSq) {
                dt[static_cast<size_t>(y * side + x)] = 0.0f;
                ++base_edges;
            }
        }
    }
    if (base_edges == 0) {
        return 99.0f;
    }

    // Two-pass 3x3 Chamfer (1.0 orthogonal, 1.4142 diagonal).
    for (int32_t y = 0; y < side; ++y) {
        for (int32_t x = 0; x < side; ++x) {
            float d = dt[static_cast<size_t>(y * side + x)];
            if (x > 0) d = std::min(d, dt[static_cast<size_t>(y * side + x - 1)] + 1.0f);
            if (y > 0) d = std::min(d, dt[static_cast<size_t>((y - 1) * side + x)] + 1.0f);
            if (x > 0 && y > 0) d = std::min(d, dt[static_cast<size_t>((y - 1) * side + x - 1)] + 1.4142f);
            if (x + 1 < side && y > 0) d = std::min(d, dt[static_cast<size_t>((y - 1) * side + x + 1)] + 1.4142f);
            dt[static_cast<size_t>(y * side + x)] = d;
        }
    }
    for (int32_t y = side - 1; y >= 0; --y) {
        for (int32_t x = side - 1; x >= 0; --x) {
            float d = dt[static_cast<size_t>(y * side + x)];
            if (x + 1 < side) d = std::min(d, dt[static_cast<size_t>(y * side + x + 1)] + 1.0f);
            if (y + 1 < side) d = std::min(d, dt[static_cast<size_t>((y + 1) * side + x)] + 1.0f);
            if (x + 1 < side && y + 1 < side) d = std::min(d, dt[static_cast<size_t>((y + 1) * side + x + 1)] + 1.4142f);
            if (x > 0 && y + 1 < side) d = std::min(d, dt[static_cast<size_t>((y + 1) * side + x - 1)] + 1.4142f);
            dt[static_cast<size_t>(y * side + x)] = d;
        }
    }

    float sum_dist = 0.0f;
    int32_t tpl_edges = 0;
    for (int32_t y = 1; y < side - 1; ++y) {
        for (int32_t x = 1; x < side - 1; ++x) {
            const size_t idx = static_cast<size_t>(y * side + x);
            if (tpl_mask[idx] == 0) {
                continue;
            }
            if (grad_mag_sq(tpl_lcn, side, side, x, y) >= kEdgeThreshSq) {
                sum_dist += dt[idx];
                ++tpl_edges;
            }
        }
    }
    return (tpl_edges > 0) ? (sum_dist / static_cast<float>(tpl_edges)) : 99.0f;
}

}  // namespace

bool LocateMinimapLcn(
    const uint8_t* basemap_rgba,
    int32_t base_w,
    int32_t base_h,
    int32_t base_stride,
    const uint8_t* frame_rgba,
    int32_t frame_w,
    int32_t frame_h,
    int32_t frame_stride,
    float mini_cx,
    float mini_cy,
    float mini_radius,
    float base_scale,
    float search_cx,
    float search_cy,
    float search_radius,
    sp_minimap_pose* out_pose
) noexcept {
    if (out_pose == nullptr) {
        return false;
    }
    std::memset(out_pose, 0, sizeof(*out_pose));
    if (basemap_rgba == nullptr || frame_rgba == nullptr || base_w < 16 || base_h < 16 ||
        frame_w < 16 || frame_h < 16 || base_stride < base_w * 4 || frame_stride < frame_w * 4 ||
        mini_radius < 12.0f || base_scale <= 0.1f) {
        return false;
    }

    try {
        // 1. Sample circular minimap patch, detect indoor floorplan saturation, and restore dimmed brightness (capped at 254.0).
        const int32_t patch_r = std::max(12, static_cast<int32_t>(std::lround(mini_radius * 0.84f)));
        const float inner_r_sq = (mini_radius * 0.22f) * (mini_radius * 0.22f);
        const float outer_r_sq = static_cast<float>(patch_r * patch_r);

        std::vector<float> sat_samples;
        sat_samples.reserve(static_cast<size_t>((2 * patch_r + 1) * (2 * patch_r + 1)));
        float peak_luma = 0.0f;

        for (int32_t dy = -patch_r; dy <= patch_r; ++dy) {
            for (int32_t dx = -patch_r; dx <= patch_r; ++dx) {
                const float r2 = static_cast<float>(dx * dx + dy * dy);
                if (r2 < inner_r_sq || r2 > outer_r_sq) {
                    continue;
                }
                const int32_t fx = std::clamp(static_cast<int32_t>(std::lround(mini_cx)) + dx, 0, frame_w - 1);
                const int32_t fy = std::clamp(static_cast<int32_t>(std::lround(mini_cy)) + dy, 0, frame_h - 1);
                const uint8_t* p = frame_rgba + static_cast<size_t>(fy) * static_cast<size_t>(frame_stride) + static_cast<size_t>(fx) * 4;
                const uint8_t max_c = std::max({p[0], p[1], p[2]});
                const uint8_t min_c = std::min({p[0], p[1], p[2]});
                const float sat = (max_c > 0) ? (255.0f * static_cast<float>(max_c - min_c) / static_cast<float>(max_c)) : 0.0f;
                sat_samples.push_back(sat);
                const float luma = 0.299f * static_cast<float>(p[0]) + 0.587f * static_cast<float>(p[1]) + 0.114f * static_cast<float>(p[2]);
                if (luma < 248.0f) {
                    peak_luma = std::max(peak_luma, luma);
                }
            }
        }
        if (sat_samples.size() < 32) {
            return false;
        }
        std::nth_element(sat_samples.begin(), sat_samples.begin() + sat_samples.size() / 2, sat_samples.end());
        const float median_sat = sat_samples[sat_samples.size() / 2];
        out_pose->is_indoor = (median_sat < kIndoorSaturationMax) ? 1 : 0;

        float dim_gain = 1.0f;
        if (peak_luma >= 60.0f && peak_luma < 175.0f) {
            dim_gain = std::min(253.0f / peak_luma, 2.2f);
        }

        // 2. Fetch cached full-basemap LCN features (zero per-frame Gaussian blur on cache hit!) and crop ROI.
        const auto full_base_lcn = GetOrComputeFullBasemapLcn(basemap_rgba, base_w, base_h, base_stride);
        if (full_base_lcn == nullptr || full_base_lcn->empty()) {
            return false;
        }

        const int32_t max_tpl_half = static_cast<int32_t>(std::ceil(static_cast<float>(patch_r) * base_scale * 1.12f)) + 8;
        int32_t roi_x0 = 0;
        int32_t roi_y0 = 0;
        int32_t roi_x1 = base_w;
        int32_t roi_y1 = base_h;
        if (search_radius > 0.0f) {
            const int32_t pad = static_cast<int32_t>(std::ceil(search_radius)) + max_tpl_half;
            roi_x0 = std::clamp(static_cast<int32_t>(std::floor(search_cx)) - pad, 0, base_w - 1);
            roi_y0 = std::clamp(static_cast<int32_t>(std::floor(search_cy)) - pad, 0, base_h - 1);
            roi_x1 = std::clamp(static_cast<int32_t>(std::ceil(search_cx)) + pad, roi_x0 + 1, base_w);
            roi_y1 = std::clamp(static_cast<int32_t>(std::ceil(search_cy)) + pad, roi_y0 + 1, base_h);
        }
        const int32_t roi_w = roi_x1 - roi_x0;
        const int32_t roi_h = roi_y1 - roi_y0;
        if (roi_w < 16 || roi_h < 16) {
            return false;
        }

        std::vector<float> base_lcn(static_cast<size_t>(roi_w * roi_h), 0.0f);
        for (int32_t y = 0; y < roi_h; ++y) {
            const float* src_row = full_base_lcn->data() + static_cast<size_t>((roi_y0 + y) * base_w + roi_x0);
            std::memcpy(base_lcn.data() + static_cast<size_t>(y * roi_w), src_row, static_cast<size_t>(roi_w) * sizeof(float));
        }

        // 3. Build 2-level anti-aliased box-pooled LCN pyramid (1/4 scale d4, 1/8 scale d8) of base_lcn.
        const int32_t d4_w = roi_w / 4;
        const int32_t d4_h = roi_h / 4;
        std::vector<float> base_d4;
        if (d4_w >= 8 && d4_h >= 8) {
            base_d4.resize(static_cast<size_t>(d4_w * d4_h), 0.0f);
            for (int32_t y4 = 0; y4 < d4_h; ++y4) {
                const float* r0 = base_lcn.data() + static_cast<size_t>((y4 * 4 + 0) * roi_w);
                const float* r1 = base_lcn.data() + static_cast<size_t>((y4 * 4 + 1) * roi_w);
                const float* r2 = base_lcn.data() + static_cast<size_t>((y4 * 4 + 2) * roi_w);
                const float* r3 = base_lcn.data() + static_cast<size_t>((y4 * 4 + 3) * roi_w);
                float* dst = base_d4.data() + static_cast<size_t>(y4 * d4_w);
                for (int32_t x4 = 0; x4 < d4_w; ++x4) {
                    const int32_t bx = x4 * 4;
                    dst[x4] = (r0[bx] + r0[bx + 1] + r0[bx + 2] + r0[bx + 3] +
                               r1[bx] + r1[bx + 1] + r1[bx + 2] + r1[bx + 3] +
                               r2[bx] + r2[bx + 1] + r2[bx + 2] + r2[bx + 3] +
                               r3[bx] + r3[bx + 1] + r3[bx + 2] + r3[bx + 3]) * (1.0f / 16.0f);
                }
            }
        }
        const int32_t d8_w = d4_w / 2;
        const int32_t d8_h = d4_h / 2;
        std::vector<float> base_d8;
        if (d8_w >= 8 && d8_h >= 8) {
            base_d8.resize(static_cast<size_t>(d8_w * d8_h), 0.0f);
            for (int32_t y8 = 0; y8 < d8_h; ++y8) {
                const float* r0 = base_d4.data() + static_cast<size_t>((y8 * 2 + 0) * d4_w);
                const float* r1 = base_d4.data() + static_cast<size_t>((y8 * 2 + 1) * d4_w);
                float* dst = base_d8.data() + static_cast<size_t>(y8 * d8_w);
                for (int32_t x8 = 0; x8 < d8_w; ++x8) {
                    dst[x8] = 0.25f * (r0[x8 * 2] + r0[x8 * 2 + 1] + r1[x8 * 2] + r1[x8 * 2 + 1]);
                }
            }
        }

        // Pre-sample compact native minimap patch once so multi-scale template construction stays in L1 cache.
        const int32_t mini_half = patch_r + 3;
        const int32_t mini_side = 2 * mini_half + 1;
        std::vector<float> mini_raw(static_cast<size_t>(mini_side * mini_side), 0.0f);
        std::vector<uint8_t> mini_ok(static_cast<size_t>(mini_side * mini_side), 0);
        const float mini_inner_sq = (mini_radius * 0.22f) * (mini_radius * 0.22f);
        const float mini_outer_sq = static_cast<float>(patch_r * patch_r);
        for (int32_t my = 0; my < mini_side; ++my) {
            const float dy = static_cast<float>(my - mini_half);
            for (int32_t mx = 0; mx < mini_side; ++mx) {
                const float dx = static_cast<float>(mx - mini_half);
                const float r2 = dx * dx + dy * dy;
                if (r2 < mini_inner_sq || r2 > mini_outer_sq) continue;
                float luma = SampleLumaBilinear(frame_rgba, frame_w, frame_h, frame_stride, mini_cx + dx, mini_cy + dy);
                luma = std::min(luma * dim_gain, kDimmedRestoreCap);
                if (luma >= 254.5f) continue;
                const size_t idx = static_cast<size_t>(my * mini_side + mx);
                mini_raw[idx] = luma;
                mini_ok[idx] = 1;
            }
        }

        struct ActiveTap {
            int32_t offset;
            float val;
        };

        auto eval_ncc_ptr = [](const float* __restrict base_buf, int32_t stride,
                               const std::vector<ActiveTap>& tap_set, float t_norm,
                               int32_t gx, int32_t gy) noexcept -> float {
            const float* __restrict ptr = base_buf + static_cast<size_t>(gy * stride + gx);
            float dot0 = 0.0f, dot1 = 0.0f, dot2 = 0.0f, dot3 = 0.0f;
            float sum0 = 0.0f, sum1 = 0.0f, sum2 = 0.0f, sum3 = 0.0f;
            float sq0 = 0.0f, sq1 = 0.0f, sq2 = 0.0f, sq3 = 0.0f;
            const size_t n_taps = tap_set.size();
            const ActiveTap* __restrict taps_ptr = tap_set.data();
            size_t i = 0;
            for (; i + 3 < n_taps; i += 4) {
                const float b0 = ptr[taps_ptr[i + 0].offset];
                const float b1 = ptr[taps_ptr[i + 1].offset];
                const float b2 = ptr[taps_ptr[i + 2].offset];
                const float b3 = ptr[taps_ptr[i + 3].offset];
                dot0 += taps_ptr[i + 0].val * b0;
                dot1 += taps_ptr[i + 1].val * b1;
                dot2 += taps_ptr[i + 2].val * b2;
                dot3 += taps_ptr[i + 3].val * b3;
                sum0 += b0; sum1 += b1; sum2 += b2; sum3 += b3;
                sq0 += b0 * b0; sq1 += b1 * b1; sq2 += b2 * b2; sq3 += b3 * b3;
            }
            float dot = (dot0 + dot1) + (dot2 + dot3);
            float b_sum = (sum0 + sum1) + (sum2 + sum3);
            float b_sq = (sq0 + sq1) + (sq2 + sq3);
            for (; i < n_taps; ++i) {
                const float bv = ptr[taps_ptr[i].offset];
                dot += taps_ptr[i].val * bv;
                b_sum += bv;
                b_sq += bv * bv;
            }
            const float n = static_cast<float>(n_taps);
            const float b_var = std::max(b_sq - (b_sum * b_sum) / n, 0.0f);
            return dot / (t_norm * std::sqrt(b_var) + 1e-6f);
        };

        // Helper to build exact full-resolution LCN template for a given eff_scale.
        auto build_full_tpl_lcn = [&](float eff_scale, int32_t& out_half, int32_t& out_side,
                                      std::vector<float>& tpl_lcn, std::vector<uint8_t>& tpl_mask,
                                      int32_t& valid_cnt, float& tpl_mean) -> bool {
            out_half = std::max(8, static_cast<int32_t>(std::lround(static_cast<float>(patch_r) * eff_scale)));
            out_side = 2 * out_half + 1;
            if (out_side >= roi_w || out_side >= roi_h) return false;

            std::vector<float> tpl_gray(static_cast<size_t>(out_side * out_side), 0.0f);
            tpl_mask.assign(static_cast<size_t>(out_side * out_side), 0);
            float valid_sum = 0.0f;
            valid_cnt = 0;
            const float inv_eff = 1.0f / eff_scale;
            const float in_sq = (mini_radius * 0.22f * eff_scale) * (mini_radius * 0.22f * eff_scale);
            const float out_sq = static_cast<float>(out_half * out_half);

            for (int32_t ty = 0; ty < out_side; ++ty) {
                const float dy_b = static_cast<float>(ty - out_half);
                const float my_f = std::clamp(static_cast<float>(mini_half) + dy_b * inv_eff, 0.0f, static_cast<float>(mini_side - 1));
                const int32_t y0 = static_cast<int32_t>(my_f);
                const int32_t y1 = std::min(y0 + 1, mini_side - 1);
                const float wy = my_f - static_cast<float>(y0);
                for (int32_t tx = 0; tx < out_side; ++tx) {
                    const float dx_b = static_cast<float>(tx - out_half);
                    const float r2 = dx_b * dx_b + dy_b * dy_b;
                    if (r2 < in_sq || r2 > out_sq) continue;
                    const float mx_f = std::clamp(static_cast<float>(mini_half) + dx_b * inv_eff, 0.0f, static_cast<float>(mini_side - 1));
                    const int32_t x0 = static_cast<int32_t>(mx_f);
                    const int32_t x1 = std::min(x0 + 1, mini_side - 1);
                    if ((mini_ok[static_cast<size_t>(y0 * mini_side + x0)] &
                         mini_ok[static_cast<size_t>(y0 * mini_side + x1)] &
                         mini_ok[static_cast<size_t>(y1 * mini_side + x0)] &
                         mini_ok[static_cast<size_t>(y1 * mini_side + x1)]) == 0) {
                        continue;
                    }
                    const float wx = mx_f - static_cast<float>(x0);
                    const float top = (1.0f - wx) * mini_raw[static_cast<size_t>(y0 * mini_side + x0)] + wx * mini_raw[static_cast<size_t>(y0 * mini_side + x1)];
                    const float bot = (1.0f - wx) * mini_raw[static_cast<size_t>(y1 * mini_side + x0)] + wx * mini_raw[static_cast<size_t>(y1 * mini_side + x1)];
                    const float luma = (1.0f - wy) * top + wy * bot;
                    const size_t idx = static_cast<size_t>(ty * out_side + tx);
                    tpl_gray[idx] = luma;
                    tpl_mask[idx] = 1;
                    valid_sum += luma;
                    ++valid_cnt;
                }
            }
            if (valid_cnt < 48) return false;
            const float fill_mean = valid_sum / static_cast<float>(valid_cnt);
            for (size_t i = 0; i < tpl_gray.size(); ++i) {
                if (tpl_mask[i] == 0) tpl_gray[i] = fill_mean;
            }
            LocalContrastNormalize(tpl_gray, out_side, out_side, tpl_lcn);
            tpl_mean = 0.0f;
            for (size_t i = 0; i < tpl_lcn.size(); ++i) {
                if (tpl_mask[i] != 0) tpl_mean += tpl_lcn[i];
            }
            tpl_mean /= static_cast<float>(valid_cnt);
            return true;
        };

        // 4. Multi-scale sprint-zoom sweep {1.00, 1.05, 1.10} using exact same-domain LCN pyramid (d8 -> d4 -> full).
        static constexpr std::array<float, 3> kZoomMultipliers = {1.00f, 1.05f, 1.10f};
        float best_corr = -1.0f;
        float best_excl = 0.0f;
        float best_psr = 0.0f;
        float best_x = 0.0f;
        float best_y = 0.0f;
        float best_scale = base_scale;
        float best_chamfer = 99.0f;
        int32_t win_side = 0, win_gx = 0, win_gy = 0;
        std::vector<float> win_tpl_lcn;
        std::vector<uint8_t> win_tpl_mask;

        struct CandidatePeak {
            int32_t gx{-1};
            int32_t gy{-1};
            float val{-2.0f};
        };

        for (float mult : kZoomMultipliers) {
            const float eff_scale = base_scale * mult;
            int32_t half_side = 0, side = 0, valid_cnt = 0;
            float tpl_mean = 0.0f;
            std::vector<float> tpl_lcn;
            std::vector<uint8_t> tpl_mask;
            if (!build_full_tpl_lcn(eff_scale, half_side, side, tpl_lcn, tpl_mask, valid_cnt, tpl_mean)) {
                continue;
            }

            std::vector<ActiveTap> full_taps, sub3_taps;
            full_taps.reserve(static_cast<size_t>(valid_cnt));
            sub3_taps.reserve(static_cast<size_t>(valid_cnt / 9 + 16));
            float full_energy = 0.0f, sub3_mean = 0.0f;
            std::vector<std::pair<int32_t, float>> raw_sub3;
            raw_sub3.reserve(static_cast<size_t>(valid_cnt / 9 + 16));

            for (int32_t ty = 0; ty < side; ++ty) {
                for (int32_t tx = 0; tx < side; ++tx) {
                    const size_t idx = static_cast<size_t>(ty * side + tx);
                    if (tpl_mask[idx] != 0) {
                        const float v = tpl_lcn[idx] - tpl_mean;
                        const int32_t off = ty * roi_w + tx;
                        full_taps.push_back(ActiveTap{off, v});
                        full_energy += v * v;
                        if ((tx % 3 == 0) && (ty % 3 == 0)) {
                            raw_sub3.emplace_back(off, tpl_lcn[idx]);
                            sub3_mean += tpl_lcn[idx];
                        }
                    }
                }
            }
            if (full_energy < 1e-5f) continue;
            const float full_norm = std::sqrt(full_energy);
            float sub3_norm = full_norm;
            if (raw_sub3.size() >= 32) {
                sub3_mean /= static_cast<float>(raw_sub3.size());
                float e3 = 0.0f;
                for (const auto& kv : raw_sub3) {
                    const float cv = kv.second - sub3_mean;
                    sub3_taps.push_back(ActiveTap{kv.first, cv});
                    e3 += cv * cv;
                }
                sub3_norm = (e3 >= 1e-5f) ? std::sqrt(e3) : full_norm;
            } else {
                sub3_taps = full_taps;
            }

            const int32_t grid_w = roi_w - side + 1;
            const int32_t grid_h = roi_h - side + 1;
            const int32_t ex = std::max(3, side / 10);
            const int32_t s4 = side / 4;
            const bool use_d4 = !base_d4.empty() && s4 >= 10 && (d4_w > s4) && (d4_h > s4);

            int32_t peak_gx = 0, peak_gy = 0;
            float peak_val = -2.0f;
            float second_peak = 0.0f;
            double score_sum = 0.0, score_sq_sum = 0.0;
            int32_t score_cnt = 0;

            if (use_d4) {
                // Pool tpl_lcn into same-domain 4x4 average d4 grid and 8x8 average d8 grid.
                std::vector<float> tpl4_grid(static_cast<size_t>(s4 * s4), 0.0f);
                std::vector<uint8_t> tpl4_mask(static_cast<size_t>(s4 * s4), 0);
                float d4_mean = 0.0f;
                int32_t d4_cnt = 0;
                for (int32_t y4 = 0; y4 < s4; ++y4) {
                    for (int32_t x4 = 0; x4 < s4; ++x4) {
                        int32_t mc = 0;
                        float acc = 0.0f;
                        for (int32_t ky = 0; ky < 4; ++ky) {
                            for (int32_t kx = 0; kx < 4; ++kx) {
                                const size_t idx = static_cast<size_t>((y4 * 4 + ky) * side + (x4 * 4 + kx));
                                if (tpl_mask[idx] != 0) { acc += tpl_lcn[idx]; ++mc; }
                            }
                        }
                        if (mc >= 8) {
                            const float v = acc / static_cast<float>(mc);
                            tpl4_grid[static_cast<size_t>(y4 * s4 + x4)] = v;
                            tpl4_mask[static_cast<size_t>(y4 * s4 + x4)] = 1;
                            d4_mean += v;
                            ++d4_cnt;
                        }
                    }
                }
                d4_mean /= static_cast<float>(std::max(d4_cnt, 1));
                std::vector<ActiveTap> d4_taps;
                d4_taps.reserve(static_cast<size_t>(d4_cnt));
                float d4_energy = 0.0f;
                for (int32_t y4 = 0; y4 < s4; ++y4) {
                    for (int32_t x4 = 0; x4 < s4; ++x4) {
                        const size_t idx = static_cast<size_t>(y4 * s4 + x4);
                        if (tpl4_mask[idx] != 0) {
                            const float cv = tpl4_grid[idx] - d4_mean;
                            d4_taps.push_back(ActiveTap{y4 * d4_w + x4, cv});
                            d4_energy += cv * cv;
                        }
                    }
                }
                const float d4_norm = std::sqrt(std::max(d4_energy, 1e-6f));
                const int32_t g4_w = d4_w - s4 + 1;
                const int32_t g4_h = d4_h - s4 + 1;
                const int32_t ex4 = std::max(2, ex / 4);
                std::vector<float> d4_corr(static_cast<size_t>(g4_w * g4_h), -2.0f);
                std::array<CandidatePeak, 4> top4{};

                const int32_t s8 = s4 / 2;
                const bool use_d8 = !base_d8.empty() && s8 >= 6 && (d8_w > s8) && (d8_h > s8) && (g4_w * g4_h > 400);
                if (use_d8) {
                    std::vector<std::pair<int32_t, float>> raw8;
                    float d8_mean = 0.0f;
                    for (int32_t y8 = 0; y8 < s8; ++y8) {
                        for (int32_t x8 = 0; x8 < s8; ++x8) {
                            int mc = 0;
                            float acc = 0.0f;
                            for (int ky = 0; ky < 2; ++ky) {
                                for (int kx = 0; kx < 2; ++kx) {
                                    const size_t idx = static_cast<size_t>((y8 * 2 + ky) * s4 + (x8 * 2 + kx));
                                    if (tpl4_mask[idx] != 0) { acc += tpl4_grid[idx]; ++mc; }
                                }
                            }
                            if (mc >= 2) {
                                const float v = acc / static_cast<float>(mc);
                                raw8.emplace_back(y8 * d8_w + x8, v);
                                d8_mean += v;
                            }
                        }
                    }
                    d8_mean /= static_cast<float>(std::max<size_t>(raw8.size(), 1));
                    std::vector<ActiveTap> d8_taps;
                    d8_taps.reserve(raw8.size());
                    float e8 = 0.0f;
                    for (const auto& kv : raw8) {
                        const float cv = kv.second - d8_mean;
                        d8_taps.push_back(ActiveTap{kv.first, cv});
                        e8 += cv * cv;
                    }
                    const float d8_norm = std::sqrt(std::max(e8, 1e-6f));
                    const int32_t g8_w = d8_w - s8 + 1;
                    const int32_t g8_h = d8_h - s8 + 1;
                    const int32_t ex8 = std::max(1, ex4 / 2);
                    std::array<CandidatePeak, 6> top8{};
                    for (int32_t y8 = 0; y8 < g8_h; ++y8) {
                        for (int32_t x8 = 0; x8 < g8_w; ++x8) {
                            const float c = eval_ncc_ptr(base_d8.data(), d8_w, d8_taps, d8_norm, x8, y8);
                            score_sum += static_cast<double>(c);
                            score_sq_sum += static_cast<double>(c) * static_cast<double>(c);
                            ++score_cnt;
                            if (c <= top8.back().val) continue;
                            bool merged = false;
                            for (auto& pk : top8) {
                                if (pk.gx >= 0 && std::abs(x8 - pk.gx) <= ex8 && std::abs(y8 - pk.gy) <= ex8) {
                                    if (c > pk.val) pk = CandidatePeak{x8, y8, c};
                                    merged = true;
                                    break;
                                }
                            }
                            if (!merged) top8.back() = CandidatePeak{x8, y8, c};
                            std::sort(top8.begin(), top8.end(), [](const CandidatePeak& a, const CandidatePeak& b) { return a.val > b.val; });
                        }
                    }
                    for (const auto& c8 : top8) {
                        if (c8.gx < 0) continue;
                        for (int32_t dy = -2; dy <= 2; ++dy) {
                            for (int32_t dx = -2; dx <= 2; ++dx) {
                                const int32_t x4 = std::clamp(c8.gx * 2 + dx, 0, g4_w - 1);
                                const int32_t y4 = std::clamp(c8.gy * 2 + dy, 0, g4_h - 1);
                                float& slot = d4_corr[static_cast<size_t>(y4 * g4_w + x4)];
                                if (slot < -1.5f) {
                                    slot = eval_ncc_ptr(base_d4.data(), d4_w, d4_taps, d4_norm, x4, y4);
                                }
                                const float c = slot;
                                if (c <= top4.back().val) continue;
                                bool merged = false;
                                for (auto& pk : top4) {
                                    if (pk.gx >= 0 && std::abs(x4 - pk.gx) <= ex4 && std::abs(y4 - pk.gy) <= ex4) {
                                        if (c > pk.val) pk = CandidatePeak{x4, y4, c};
                                        merged = true;
                                        break;
                                    }
                                }
                                if (!merged) top4.back() = CandidatePeak{x4, y4, c};
                                std::sort(top4.begin(), top4.end(), [](const CandidatePeak& a, const CandidatePeak& b) { return a.val > b.val; });
                            }
                        }
                    }
                    if (top4[1].gx >= 0) {
                        second_peak = std::max(0.0f, top4[1].val);
                    }
                } else {
                    for (int32_t y4 = 0; y4 < g4_h; ++y4) {
                        for (int32_t x4 = 0; x4 < g4_w; ++x4) {
                            const float c = eval_ncc_ptr(base_d4.data(), d4_w, d4_taps, d4_norm, x4, y4);
                            d4_corr[static_cast<size_t>(y4 * g4_w + x4)] = c;
                            score_sum += static_cast<double>(c);
                            score_sq_sum += static_cast<double>(c) * static_cast<double>(c);
                            ++score_cnt;
                            if (c <= top4.back().val) continue;
                            bool merged = false;
                            for (auto& pk : top4) {
                                if (pk.gx >= 0 && std::abs(x4 - pk.gx) <= ex4 && std::abs(y4 - pk.gy) <= ex4) {
                                    if (c > pk.val) pk = CandidatePeak{x4, y4, c};
                                    merged = true;
                                    break;
                                }
                            }
                            if (!merged) top4.back() = CandidatePeak{x4, y4, c};
                            std::sort(top4.begin(), top4.end(), [](const CandidatePeak& a, const CandidatePeak& b) { return a.val > b.val; });
                        }
                    }
                    for (int32_t y4 = 0; y4 < g4_h; ++y4) {
                        for (int32_t x4 = 0; x4 < g4_w; ++x4) {
                            if (top4[0].gx >= 0 && std::abs(x4 - top4[0].gx) <= ex4 && std::abs(y4 - top4[0].gy) <= ex4) continue;
                            second_peak = std::max(second_peak, d4_corr[static_cast<size_t>(y4 * g4_w + x4)]);
                        }
                    }
                }

                for (const auto& cand : top4) {
                    if (cand.gx < 0) continue;
                    const int32_t cx = std::clamp(cand.gx * 4, 0, grid_w - 1);
                    const int32_t cy = std::clamp(cand.gy * 4, 0, grid_h - 1);
                    int32_t local_gx = cx, local_gy = cy;
                    float local_best = -2.0f;
                    for (int32_t dy = -4; dy <= 4; dy += 2) {
                        for (int32_t dx = -4; dx <= 4; dx += 2) {
                            const int32_t gx = std::clamp(cx + dx, 0, grid_w - 1);
                            const int32_t gy = std::clamp(cy + dy, 0, grid_h - 1);
                            const float c = eval_ncc_ptr(base_lcn.data(), roi_w, sub3_taps, sub3_norm, gx, gy);
                            if (c > local_best) { local_best = c; local_gx = gx; local_gy = gy; }
                        }
                    }
                    int32_t fine_gx = local_gx, fine_gy = local_gy;
                    for (int32_t dy = -1; dy <= 1; ++dy) {
                        for (int32_t dx = -1; dx <= 1; ++dx) {
                            if (dx == 0 && dy == 0) continue;
                            const int32_t gx = std::clamp(local_gx + dx, 0, grid_w - 1);
                            const int32_t gy = std::clamp(local_gy + dy, 0, grid_h - 1);
                            const float c = eval_ncc_ptr(base_lcn.data(), roi_w, sub3_taps, sub3_norm, gx, gy);
                            if (c > local_best) { local_best = c; fine_gx = gx; fine_gy = gy; }
                        }
                    }
                    const float exact_c = eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, fine_gx, fine_gy);
                    if (exact_c > peak_val) { peak_val = exact_c; peak_gx = fine_gx; peak_gy = fine_gy; }
                }
            } else {
                const int32_t step = (grid_w * grid_h > 400) ? 2 : 1;
                std::vector<float> corr_map(static_cast<size_t>(grid_w * grid_h), -2.0f);
                int32_t cgx = 0, cgy = 0;
                float cbest = -2.0f;
                for (int32_t gy = 0; gy < grid_h; gy += step) {
                    for (int32_t gx = 0; gx < grid_w; gx += step) {
                        const float c = eval_ncc_ptr(base_lcn.data(), roi_w, sub3_taps, sub3_norm, gx, gy);
                        corr_map[static_cast<size_t>(gy * grid_w + gx)] = c;
                        score_sum += static_cast<double>(c);
                        score_sq_sum += static_cast<double>(c) * static_cast<double>(c);
                        ++score_cnt;
                        if (c > cbest) { cbest = c; cgx = gx; cgy = gy; }
                    }
                }
                for (int32_t dy = -2; dy <= 2; ++dy) {
                    for (int32_t dx = -2; dx <= 2; ++dx) {
                        const int32_t gx = std::clamp(cgx + dx, 0, grid_w - 1);
                        const int32_t gy = std::clamp(cgy + dy, 0, grid_h - 1);
                        const float c = eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, gx, gy);
                        if (c > peak_val) { peak_val = c; peak_gx = gx; peak_gy = gy; }
                    }
                }
                for (int32_t gy = 0; gy < grid_h; gy += step) {
                    for (int32_t gx = 0; gx < grid_w; gx += step) {
                        if (std::abs(gx - peak_gx) <= ex && std::abs(gy - peak_gy) <= ex) continue;
                        second_peak = std::max(second_peak, corr_map[static_cast<size_t>(gy * grid_w + gx)]);
                    }
                }
            }

            const float left_c = (peak_gx > 0) ? eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, peak_gx - 1, peak_gy) : peak_val;
            const float right_c = (peak_gx + 1 < grid_w) ? eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, peak_gx + 1, peak_gy) : peak_val;
            const float up_c = (peak_gy > 0) ? eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, peak_gx, peak_gy - 1) : peak_val;
            const float down_c = (peak_gy + 1 < grid_h) ? eval_ncc_ptr(base_lcn.data(), roi_w, full_taps, full_norm, peak_gx, peak_gy + 1) : peak_val;

            const float sub_x = (peak_gx > 0 && peak_gx + 1 < grid_w) ? ParabolicOffset(left_c, peak_val, right_c) : 0.0f;
            const float sub_y = (peak_gy > 0 && peak_gy + 1 < grid_h) ? ParabolicOffset(up_c, peak_val, down_c) : 0.0f;

            const float exclusivity = (peak_val > 1e-4f) ? std::clamp(1.0f - std::max(second_peak, 0.0f) / peak_val, 0.0f, 1.0f) : 0.0f;
            const double mean_s = (score_cnt > 0) ? (score_sum / static_cast<double>(score_cnt)) : 0.0;
            const double var_s = (score_cnt > 0) ? std::max(score_sq_sum / static_cast<double>(score_cnt) - mean_s * mean_s, 0.0) : 0.0;
            const float psr = static_cast<float>((static_cast<double>(peak_val) - mean_s) / (std::sqrt(var_s) + 1e-6));

            if (peak_val > best_corr) {
                best_corr = peak_val;
                best_excl = exclusivity;
                best_psr = psr;
                best_scale = eff_scale;
                best_x = static_cast<float>(roi_x0 + peak_gx + half_side) + sub_x;
                best_y = static_cast<float>(roi_y0 + peak_gy + half_side) + sub_y;
                win_side = side;
                win_gx = peak_gx;
                win_gy = peak_gy;
                win_tpl_lcn = std::move(tpl_lcn);
                win_tpl_mask = std::move(tpl_mask);
            }
        }

        if (best_corr < 0.0f) {
            return false;
        }

        out_pose->x = best_x;
        out_pose->y = best_y;
        out_pose->scale = best_scale;
        out_pose->correlation = best_corr;
        out_pose->exclusivity = best_excl;
        out_pose->psr = best_psr;
                const bool primary_ok = (best_corr >= 0.47f && best_excl >= 0.12f);
        if (!primary_ok && best_corr >= 0.32f && win_side > 0) {
            best_chamfer = ComputeChamferDistance(win_tpl_lcn, win_tpl_mask, win_side, base_lcn, roi_w, roi_h, win_gx, win_gy);
        } else if (primary_ok) {
            best_chamfer = 0.0f;
        }
        out_pose->chamfer_dist = best_chamfer;
        const bool chamfer_ok = (!primary_ok && best_corr >= 0.32f && best_chamfer < kChamferPassMaxDist);
        out_pose->valid = (primary_ok || chamfer_ok) ? 1 : 0;
        return out_pose->valid != 0;
    } catch (...) {
        return false;
    }
}

bool ExtractBezelCompassPhase(
    const uint8_t* frame_rgba,
    int32_t frame_w,
    int32_t frame_h,
    int32_t frame_stride,
    float mini_cx,
    float mini_cy,
    float bezel_radius,
    float* out_phase_deg,
    float* out_psr
) noexcept {
    if (frame_rgba == nullptr || out_phase_deg == nullptr || out_psr == nullptr ||
        frame_w < 16 || frame_h < 16 || frame_stride < frame_w * 4 || bezel_radius < 16.0f) {
        return false;
    }

    std::array<float, 360> ring{};
    const float r0 = bezel_radius * 0.86f;
    const float r1 = bezel_radius * 0.95f;
    constexpr int kRadialTaps = 4;

    for (int deg = 0; deg < 360; ++deg) {
        const float rad = static_cast<float>(deg) * (kPi / 180.0f);
        const float sin_a = std::sin(rad);
        const float cos_a = std::cos(rad);
        float acc = 0.0f;
        for (int t = 0; t < kRadialTaps; ++t) {
            const float frac = (static_cast<float>(t) + 0.5f) / static_cast<float>(kRadialTaps);
            const float r = r0 + frac * (r1 - r0);
            const float sx = mini_cx + r * sin_a;
            const float sy = mini_cy - r * cos_a;
            acc += SampleLumaBilinear(frame_rgba, frame_w, frame_h, frame_stride, sx, sy);
        }
        ring[static_cast<size_t>(deg)] = acc / static_cast<float>(kRadialTaps);
    }

    std::array<float, 360> hp{};
    for (int deg = 0; deg < 360; ++deg) {
        float local_mean = 0.0f;
        for (int k = -7; k <= 7; ++k) {
            local_mean += ring[static_cast<size_t>((deg + k + 360) % 360)];
        }
        hp[static_cast<size_t>(deg)] = ring[static_cast<size_t>(deg)] - local_mean / 15.0f;
    }

    std::array<float, 90> quad{};
    float sum = 0.0f;
    float sq_sum = 0.0f;
    int best_idx = 0;
    float best_val = -std::numeric_limits<float>::infinity();

    for (int phi = 0; phi < 90; ++phi) {
        float q = 0.0f;
        for (int arm = 0; arm < 4; ++arm) {
            const int center = phi + arm * 90;
            q += 0.5f * hp[static_cast<size_t>((center - 1 + 360) % 360)] +
                 1.0f * hp[static_cast<size_t>(center % 360)] +
                 0.5f * hp[static_cast<size_t>((center + 1) % 360)];
        }
        quad[static_cast<size_t>(phi)] = q;
        sum += q;
        sq_sum += q * q;
        if (q > best_val) {
            best_val = q;
            best_idx = phi;
        }
    }

    const float left = quad[static_cast<size_t>((best_idx + 89) % 90)];
    const float right = quad[static_cast<size_t>((best_idx + 1) % 90)];
    float phase = static_cast<float>(best_idx) + ParabolicOffset(left, best_val, right);
    if (phase < 0.0f) {
        phase += 90.0f;
    } else if (phase >= 90.0f) {
        phase -= 90.0f;
    }
    if (phase >= 45.0f) {
        phase -= 90.0f;
    }

    const float mean_q = sum / 90.0f;
    const float std_q = std::sqrt(std::max(sq_sum / 90.0f - mean_q * mean_q, 0.0f));
    *out_phase_deg = phase;
    *out_psr = (best_val - mean_q) / (std_q + 1e-6f);
    return *out_psr >= 2.2f;
}

}  // namespace sp::spatial
