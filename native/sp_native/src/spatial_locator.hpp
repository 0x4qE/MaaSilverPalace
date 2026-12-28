#pragma once

#include <cstdint>

#include "sp_native.h"

namespace sp::spatial {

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
) noexcept;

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
) noexcept;

}  // namespace sp::spatial
