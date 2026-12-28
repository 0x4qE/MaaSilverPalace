#include "sp_native.h"

#include <new>
#include <string>

#include "silver_cue.hpp"
#include "spatial_locator.hpp"

struct sp_cue_handle {
    sp::cue::RealtimeEngine engine;
};

extern "C" {

SP_API int32_t sp_native_abi_version(void) {
    return 110;
}

SP_API sp_cue_handle* sp_cue_create(const char* bank_path) {
    if (bank_path == nullptr) {
        return nullptr;
    }
    auto* h = new (std::nothrow) sp_cue_handle();
    if (h == nullptr) {
        return nullptr;
    }
    if (!h->engine.Init(std::string(bank_path))) {
        delete h;
        return nullptr;
    }
    return h;
}

SP_API void sp_cue_destroy(sp_cue_handle* handle) {
    delete handle;
}

SP_API void sp_cue_reset(sp_cue_handle* handle) {
    if (handle != nullptr) {
        handle->engine.Reset();
    }
}

SP_API int32_t sp_cue_push_pcm(sp_cue_handle* handle, const float* mono_samples, int32_t sample_count) {
    if (handle == nullptr) {
        return 0;
    }
    return handle->engine.PushPcm(mono_samples, sample_count);
}

SP_API int32_t sp_cue_hop_scores(sp_cue_handle* handle, const float* hop240, float out_scores[2]) {
    if (handle == nullptr || hop240 == nullptr || out_scores == nullptr) {
        return 0;
    }
    const auto s = handle->engine.EvaluateHopOffline(hop240);
    out_scores[0] = s[0];
    out_scores[1] = s[1];
    return 1;
}

SP_API int32_t sp_cue_push_rgba(
    sp_cue_handle* handle,
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes
) {
    if (handle == nullptr) {
        return 0;
    }
    return handle->engine.PushRgba(rgba, width, height, stride_bytes);
}

SP_API void sp_cue_resize_rgba_to_rgb320x180(
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes,
    uint8_t* out_rgb320x180
) {
    sp::cue::ResizeRgbaToRgb320x180(rgba, width, height, stride_bytes, out_rgb320x180);
}

SP_API void sp_cue_extract_lines_rgb320x180(
    const uint8_t* rgb320x180,
    int32_t stride_bytes,
    int32_t out_lines12[12]
) {
    if (out_lines12 == nullptr) {
        return;
    }
    const auto lines = sp::cue::ExtractLinesRgb320x180(rgb320x180, stride_bytes);
    for (size_t i = 0; i < 12; ++i) {
        out_lines12[i] = lines[i];
    }
}

SP_API void sp_cue_classify_levels(const int32_t lines12[12], int32_t out_levels2[2]) {
    if (lines12 == nullptr || out_levels2 == nullptr) {
        return;
    }
    sp::cue::Lines z{};
    for (size_t i = 0; i < 12; ++i) {
        z[i] = lines12[i];
    }
    const auto lvl = sp::cue::ClassifyLevels(z);
    out_levels2[0] = lvl[0];
    out_levels2[1] = lvl[1];
}

SP_API int32_t sp_cue_fusion_step(
    sp_cue_handle* handle,
    int64_t timestamp_ms,
    int32_t has_audio,
    const float audio_scores2[2],
    int32_t has_visual,
    const int32_t visual_levels2[2],
    sp_cue_event out_events2[2]
) {
    if (handle == nullptr) {
        return 0;
    }
    sp::cue::Scores s{0.0f, 0.0f};
    if (has_audio != 0 && audio_scores2 != nullptr) {
        s = {audio_scores2[0], audio_scores2[1]};
    }
    sp::cue::Levels l{0, 0};
    if (has_visual != 0 && visual_levels2 != nullptr) {
        l = {visual_levels2[0], visual_levels2[1]};
    }
    return handle->engine.StepFusionOffline(timestamp_ms, has_audio != 0, s, has_visual != 0, l, out_events2);
}

SP_API int32_t sp_cue_pop_events(sp_cue_handle* handle, sp_cue_event* out_events, int32_t max_events) {
    if (handle == nullptr) {
        return 0;
    }
    return handle->engine.PopEvents(out_events, max_events);
}

SP_API int32_t sp_cue_start_process_audio(sp_cue_handle* handle, uint32_t target_pid) {
    if (handle == nullptr) {
        return 0;
    }
    return handle->engine.StartProcessAudio(target_pid) ? 1 : 0;
}

SP_API void sp_cue_stop_process_audio(sp_cue_handle* handle) {
    if (handle != nullptr) {
        handle->engine.StopProcessAudio();
    }
}

SP_API void sp_cue_begin_recording(sp_cue_handle* handle) {
    if (handle != nullptr) {
        handle->engine.BeginRecording();
    }
}

SP_API int64_t sp_cue_recorded_samples(sp_cue_handle* handle) {
    if (handle == nullptr) {
        return 0;
    }
    return handle->engine.RecordedSamples();
}

SP_API int32_t sp_cue_write_wav(sp_cue_handle* handle, const char* wav_path) {
    if (handle == nullptr || wav_path == nullptr) {
        return 0;
    }
    return handle->engine.WriteWav(std::string(wav_path)) ? 1 : 0;
}

SP_API int32_t sp_locate_minimap_lcn(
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
) {
    return sp::spatial::LocateMinimapLcn(
               basemap_rgba,
               base_w,
               base_h,
               base_stride,
               frame_rgba,
               frame_w,
               frame_h,
               frame_stride,
               mini_cx,
               mini_cy,
               mini_radius,
               base_scale,
               search_cx,
               search_cy,
               search_radius,
               out_pose
           )
             ? 1
             : 0;
}

SP_API int32_t sp_extract_bezel_compass_phase(
    const uint8_t* frame_rgba,
    int32_t frame_w,
    int32_t frame_h,
    int32_t frame_stride,
    float mini_cx,
    float mini_cy,
    float bezel_radius,
    float* out_phase_deg,
    float* out_psr
) {
    return sp::spatial::ExtractBezelCompassPhase(
               frame_rgba,
               frame_w,
               frame_h,
               frame_stride,
               mini_cx,
               mini_cy,
               bezel_radius,
               out_phase_deg,
               out_psr
           )
             ? 1
             : 0;
}

}  // extern "C"
